package settings

import (
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/seadex-scout/internal/credname"
	"github.com/cplieger/seadex-scout/internal/displaylink"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/cplieger/seadex-scout/internal/trackerlink"
)

// The bounds a part's values are validated against.
const (
	minQuickIntervalMinutes = 15
	maxQuickIntervalMinutes = 30 * 24 * 60

	maxExcludeTags = 32
	maxIgnoreIDs   = 512
)

// displayColumns are the Library columns the owner may show.
var displayColumns = []string{"action", "arr", "group", "monitored", "scope", "since", "size", "title", "verdict"}

// Validate checks p and returns its normalized copy: tags in canonical
// form, every set sorted. A refusal is an *InvalidError.
func Validate(p Part) (Part, error) {
	c := clonePart(p)
	var errs fieldErrors
	c.normalize(&errs)
	if len(errs.list) > 0 {
		return nil, &InvalidError{Part: p.PartName(), Fields: errs.list}
	}
	return c, nil
}

func clonePart(p Part) Part {
	switch v := p.(type) {
	case *Connections:
		c := *v
		return &c
	case *Checks:
		c := *v
		return &c
	case *Filters:
		c := *v
		return &c
	case *Display:
		c := *v
		return &c
	case *Indexer:
		c := *v
		return &c
	}
	return p
}

func (c *Connections) normalize(errs *fieldErrors) {
	c.Sonarr.normalize("sonarr", errs)
	c.Radarr.normalize("radarr", errs)
}

func (a *Arr) normalize(name string, errs *fieldErrors) {
	a.URL = strings.TrimSpace(a.URL)
	a.PublicURL = strings.TrimSpace(a.PublicURL)
	switch {
	case a.URL == "" && a.Enabled:
		errs.add(name+".url", errcode.FieldRequired)
	case a.URL != "":
		checkURL(errs, name+".url", a.URL, true)
	}
	if a.PublicURL != "" {
		checkURL(errs, name+".public_url", a.PublicURL, true)
	}
}

// ArrURL is raw as an arr's saved URL would hold it, trimmed, or an
// *InvalidError of the Connections part naming the field url, the refusal a
// save of raw would give.
func ArrURL(raw string) (string, error) {
	var errs fieldErrors
	raw = strings.TrimSpace(raw)
	if !checkURL(&errs, "url", raw, true) {
		return "", &InvalidError{Part: PartConnections, Fields: errs.list}
	}
	return raw, nil
}

// checkURL adds a field error at path, and reports whether it added none,
// when raw is a URL the HTTP clients or a browser cannot use: one a browser
// reads differently from net/url (a backslash, an embedded tab or newline),
// not absolute http or https with a host, a fragment (never sent), a port
// outside 1 to 65535, or, when noQuery, a query. It also refuses user info or
// a credential-named query parameter, because a stored setting is sent to the
// browser and every secret belongs in its own write-only field.
func checkURL(errs *fieldErrors, path, raw string, noQuery bool) bool {
	before := len(errs.list)
	f := urlform.Classify(raw)
	u, err := url.Parse(raw)
	switch {
	case f.HasBackslash, f.HasTabOrNewline, err != nil,
		!displaylink.VouchSanitizingForm(&f), u.Hostname() == "",
		strings.Contains(raw, "#"), hasDotSegment(u.EscapedPath()), !validPort(u.Port()),
		u.User != nil, queryNamesCredential(u.RawQuery),
		noQuery && (u.RawQuery != "" || u.ForceQuery):
		errs.add(path, errcode.FieldMalformed)
	}
	return len(errs.list) == before
}

// hasDotSegment reports whether an escaped path holds a "." or ".."
// segment, encoded or not.
func hasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if trackerlink.IsDotSegment(seg) {
			return true
		}
	}
	return false
}

func queryNamesCredential(rawQuery string) bool {
	for name := range urlform.RawQueryNames(rawQuery) {
		if credname.IsName(name) {
			return true
		}
	}
	return false
}

func validPort(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

func (c *Checks) normalize(errs *fieldErrors) {
	switch m := c.QuickIntervalMinutes; {
	case m == 0:
		c.QuickIntervalMinutes = int(DefaultQuickInterval.Minutes())
	case m < minQuickIntervalMinutes || m > maxQuickIntervalMinutes:
		errs.addRange("quick_interval_minutes", errcode.RangeValue, minQuickIntervalMinutes, maxQuickIntervalMinutes)
	}
}

func (f *Filters) normalize(errs *fieldErrors) {
	f.ExcludeTags = normalizeTags(f.ExcludeTags, errs)
	f.ArrTagsInclude = normalizeArrTags("arr_tags_include", f.ArrTagsInclude, errs)
	f.ArrTagsExclude = normalizeArrTags("arr_tags_exclude", f.ArrTagsExclude, errs)
	switch {
	case len(f.Ignore) > maxIgnoreIDs:
		errs.addRange("ignore", errcode.RangeItems, 0, maxIgnoreIDs)
	case len(f.Ignore) == 0:
		f.Ignore = nil
	default:
		for i, id := range f.Ignore {
			if id <= 0 {
				errs.addRange("ignore["+strconv.Itoa(i)+"]", errcode.RangeValue, 1, math.MaxInt32)
			}
		}
		f.Ignore = slices.Compact(slices.Sorted(slices.Values(f.Ignore)))
	}
}

// normalizeTags keys each tag by tagfilter.Canonical and its surfaces by
// their canonical names, sorted; two spellings of one tag are refused.
func normalizeTags(raw map[string][]string, errs *fieldErrors) map[string][]string {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) > maxExcludeTags {
		errs.addRange("exclude_tags", errcode.RangeItems, 0, maxExcludeTags)
		return raw
	}
	out := make(map[string][]string, len(raw))
	for _, tag := range slices.Sorted(maps.Keys(raw)) {
		key := tagfilter.Canonical(tag)
		path := "exclude_tags[" + key + "]"
		switch _, dup := out[key]; {
		case key == "":
			errs.add("exclude_tags", errcode.FieldRequired)
			continue
		case len(key) > tagfilter.MaxTagLen:
			errs.addRange(path, errcode.RangeBytes, 1, tagfilter.MaxTagLen)
			continue
		case dup:
			errs.add(path, errcode.FieldDuplicate)
			continue
		case len(raw[tag]) == 0:
			errs.add(path, errcode.FieldRequired)
			continue
		}
		surfaces := make([]string, 0, len(raw[tag]))
		for _, name := range raw[tag] {
			if _, ok := tagfilter.ParseSurface(name); !ok {
				errs.add(path, errcode.FieldEnum)
				break
			}
			surfaces = append(surfaces, tagfilter.Canonical(name))
		}
		out[key] = slices.Compact(slices.Sorted(slices.Values(surfaces)))
	}
	return out
}

func normalizeArrTags(field string, tags []string, errs *fieldErrors) []string {
	if len(tags) == 0 {
		return nil
	}
	out := make([]string, 0, len(tags))
	for i, tag := range tags {
		// Stored as the tag picker answers an arr's label, which the walk's
		// match reads the arr's labels as.
		tag = strings.TrimSpace(textsafe.SanitizeSingleLine(tag))
		if tag == "" {
			errs.add(field+"["+strconv.Itoa(i)+"]", errcode.FieldRequired)
			continue
		}
		out = append(out, tag)
	}
	return slices.Compact(slices.Sorted(slices.Values(out)))
}

func (d *Display) normalize(errs *fieldErrors) {
	if len(d.Columns) == 0 {
		d.Columns = nil
		return
	}
	for i, col := range d.Columns {
		if !slices.Contains(displayColumns, col) {
			errs.add("columns["+strconv.Itoa(i)+"]", errcode.FieldEnum)
		}
	}
	d.Columns = slices.Compact(slices.Sorted(slices.Values(d.Columns)))
}

func (x *Indexer) normalize(errs *fieldErrors) {
	x.NyaaTorznabURL = strings.TrimSpace(x.NyaaTorznabURL)
	x.ABTorznabURL = strings.TrimSpace(x.ABTorznabURL)
	if x.NyaaTorznabURL != "" {
		checkURL(errs, "nyaa_torznab_url", x.NyaaTorznabURL, false)
	}
	if x.ABTorznabURL != "" {
		checkURL(errs, "ab_torznab_url", x.ABTorznabURL, false)
	}
}
