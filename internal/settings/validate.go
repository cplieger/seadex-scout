package settings

import (
	"cmp"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/access"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/go/urlform"
	"github.com/cplieger/seadex-scout/internal/credname"
	"github.com/cplieger/seadex-scout/internal/displaylink"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/cplieger/seadex-scout/internal/trackerlink"
)

// The bounds a part's values are validated against.
const (
	minQuickIntervalMinutes = 15
	maxQuickIntervalMinutes = 30 * 24 * 60

	maxExcludeTags = 32
	maxIgnoreIDs   = 512

	// The session timeouts' defaults and bounds, in minutes: 1 hour idle and
	// 24 hours absolute by default, access's own; idle 5 minutes to 30 days,
	// and at most 1 hour while the second factor is off; absolute at least
	// the idle timeout and at most 30 days.
	defaultSessionIdleMinutes     = 60
	defaultSessionAbsoluteMinutes = 24 * 60
	minSessionIdleMinutes         = 5
	maxSessionIdleMinutes         = 30 * 24 * 60
	maxSessionIdleNoSecondFactor  = 60
	maxSessionAbsoluteMinutes     = 30 * 24 * 60

	// maxOIDCLabelRunes is the bound oidc.Config.Name's validation refuses
	// past (access oidc/config.go maxNameRunes), so a saved label always builds.
	maxOIDCLabelRunes = 64
)

// displayColumns are the Library columns the owner may show.
var displayColumns = []string{"action", "arr", "group", "monitored", "scope", "since", "size", "title", "verdict"}

// The arrs and trackers a part names.
var (
	arrNames     = []string{"radarr", "sonarr"}
	callerRoutes = []string{RouteDirect, RouteProwlarr}
)

// Validate checks p and returns its normalized copy: tags in canonical
// form, every set sorted. A refusal is an *InvalidError. A save validates
// with ValidateOver.
func Validate(p Part) (Part, error) {
	c := clonePart(p)
	var errs fieldErrors
	c.normalize(&errs)
	if len(errs.list) > 0 {
		return nil, &InvalidError{Part: p.PartName(), Fields: errs.list}
	}
	return c, nil
}

// ValidateOver is Validate for a save of p over prev, the part as stored,
// as Apply checks it: a Security save that turns the second factor off
// lowers its idle limit to the 1 hour allowed while it is off.
func ValidateOver(prev, p Part) (Part, error) {
	next, ok := p.(*Security)
	stored, storedOK := prev.(*Security)
	if ok && storedOK && !stored.SecondFactorOff && next.SecondFactorOff && next.SessionIdleMinutes > maxSessionIdleNoSecondFactor {
		lowered := *next
		lowered.SessionIdleMinutes = maxSessionIdleNoSecondFactor
		p = &lowered
	}
	return Validate(p)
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
	case *Security:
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
		errs.add(name+".url", CodeRequired, "an enabled arr needs its URL")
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
// browser and every secret belongs in its own write-only field. Its message never
// echoes the URL.
func checkURL(errs *fieldErrors, path, raw string, noQuery bool) bool {
	before := len(errs.list)
	f := urlform.Classify(raw)
	u, err := url.Parse(raw)
	switch {
	case f.HasBackslash || f.HasTabOrNewline:
		errs.add(path, CodeInvalidURL, "must not contain a backslash, tab or newline")
	case err != nil:
		errs.add(path, CodeInvalidURL, "not a valid URL")
	case !displaylink.VouchSanitizingForm(&f), u.Hostname() == "":
		errs.add(path, CodeInvalidURL, "must be an absolute http or https URL with a host")
	case strings.Contains(raw, "#"):
		errs.add(path, CodeInvalidURL, "must not contain a URL fragment")
	case hasDotSegment(u.EscapedPath()):
		errs.add(path, CodeInvalidURL, `must not contain a "." or ".." path segment`)
	case !validPort(u.Port()):
		errs.add(path, CodeInvalidURL, "has an invalid port")
	case u.User != nil, queryNamesCredential(u.RawQuery):
		errs.add(path, CodeInvalidURL, "must not carry a credential; enter it in its own secret field")
	case noQuery && (u.RawQuery != "" || u.ForceQuery):
		errs.add(path, CodeInvalidURL, "must not contain a query")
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

// feedNames is each Torznab scope's tracker, as the public URL's field error
// names it.
var feedNames = map[string]string{feedscope.Nyaa: "Nyaa", feedscope.AB: "AnimeBytes"}

// checkPublicHost refuses a public URL whose host the product port sends to
// the Torznab tree, where the web UI could never answer.
func checkPublicHost(errs *fieldErrors, raw string) {
	u, err := url.Parse(raw)
	if err != nil {
		return
	}
	if scope := feedscope.FromHost(u.Host); scope != "" {
		errs.add("public_url", CodeInvalid,
			"This host name is the Torznab feed's: `"+scope+".` names the "+feedNames[scope]+" feed")
	}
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
		errs.add("quick_interval_minutes", CodeOutOfRange, "must be between 15 minutes and 30 days")
	}
}

func (f *Filters) normalize(errs *fieldErrors) {
	f.ExcludeTags = normalizeTags(f.ExcludeTags, errs)
	f.ArrTagsInclude = normalizeArrTags("arr_tags_include", f.ArrTagsInclude, errs)
	f.ArrTagsExclude = normalizeArrTags("arr_tags_exclude", f.ArrTagsExclude, errs)
	switch {
	case len(f.Ignore) > maxIgnoreIDs:
		errs.add("ignore", CodeTooMany, "lists more than 512 AniList ids")
	case len(f.Ignore) == 0:
		f.Ignore = nil
	default:
		for i, id := range f.Ignore {
			if id <= 0 {
				errs.add("ignore["+strconv.Itoa(i)+"]", CodeOutOfRange, "AniList ids start at 1")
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
		errs.add("exclude_tags", CodeTooMany, "lists more than 32 tags")
		return raw
	}
	out := make(map[string][]string, len(raw))
	for _, tag := range slices.Sorted(maps.Keys(raw)) {
		key := tagfilter.Canonical(tag)
		path := "exclude_tags." + key
		switch _, dup := out[key]; {
		case key == "":
			errs.add("exclude_tags", CodeRequired, "a tag is blank")
			continue
		case len(key) > tagfilter.MaxTagLen:
			errs.add(path, CodeTooLong, "a tag is longer than 64 bytes")
			continue
		case dup:
			errs.add(path, CodeDuplicate, "two spellings of one tag")
			continue
		case len(raw[tag]) == 0:
			errs.add(path, CodeRequired, "lists no surface: "+strings.Join(tagfilter.SurfaceNames(), ", "))
			continue
		}
		surfaces := make([]string, 0, len(raw[tag]))
		for _, name := range raw[tag] {
			if _, ok := tagfilter.ParseSurface(name); !ok {
				errs.add(path, CodeUnknown, "the surfaces are "+strings.Join(tagfilter.SurfaceNames(), ", "))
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
			errs.add(field+"["+strconv.Itoa(i)+"]", CodeRequired, "an arr tag is blank")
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
			errs.add("columns["+strconv.Itoa(i)+"]", CodeUnknown, "the columns are "+strings.Join(displayColumns, ", "))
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
	if len(x.ExpectedCallers) == 0 {
		x.ExpectedCallers = nil
		return
	}
	seen := map[string]bool{}
	for i, c := range x.ExpectedCallers {
		path := "expected_callers[" + strconv.Itoa(i) + "]"
		switch {
		case !slices.Contains(arrNames, c.Arr):
			errs.add(path+".arr", CodeUnknown, "the arrs are radarr and sonarr")
		case seen[c.Arr]:
			errs.add(path+".arr", CodeDuplicate, "one expected caller per arr")
		}
		seen[c.Arr] = true
		if !slices.Contains(callerRoutes, c.Route) {
			errs.add(path+".route", CodeUnknown, "the routes are direct and prowlarr")
		}
		switch {
		case c.KeyID == 0 && !c.EnvKey:
			errs.add(path+".key_id", CodeRequired, "name a feed key or the environment key")
		case c.KeyID != 0 && c.EnvKey:
			errs.add(path+".key_id", CodeInvalid, "name one key: a feed key or the environment key")
		}
	}
	x.ExpectedCallers = slices.SortedFunc(slices.Values(x.ExpectedCallers), compareCallers)
}

// compareCallers is a total order, so a canonical row has one encoding
// whatever order its callers arrived in.
func compareCallers(a, b ExpectedCaller) int {
	return cmp.Or(
		cmp.Compare(a.Arr, b.Arr), cmp.Compare(a.Route, b.Route), cmp.Compare(a.KeyID, b.KeyID),
		compareBool(a.EnvKey, b.EnvKey), cmp.Compare(a.RecordedAt, b.RecordedAt),
	)
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func (s *Security) normalize(errs *fieldErrors) {
	publicURLUsable := s.normalizePublicURL(errs)
	s.OIDC.Issuer = strings.TrimSpace(s.OIDC.Issuer)
	s.OIDC.ClientID = strings.TrimSpace(s.OIDC.ClientID)
	if s.OIDC.Issuer != "" {
		// OpenID Connect Discovery 1.0 section 3: an issuer has no query or fragment.
		checkURL(errs, "oidc.issuer", s.OIDC.Issuer, true)
	}
	if s.OIDC.Enabled {
		if s.OIDC.Issuer == "" {
			errs.add("oidc.issuer", CodeRequired, "OIDC needs its issuer")
		}
		if s.OIDC.ClientID == "" {
			errs.add("oidc.client_id", CodeRequired, "OIDC needs its client id")
		}
	}
	s.OIDC.normalizeLabel(errs)
	s.OIDC.normalizeMultiFactor()
	if s.SessionIdleMinutes == 0 {
		s.SessionIdleMinutes = defaultSessionIdleMinutes
	}
	if s.SessionAbsoluteMinutes == 0 {
		s.SessionAbsoluteMinutes = defaultSessionAbsoluteMinutes
	}
	switch {
	case s.SessionIdleMinutes < minSessionIdleMinutes || s.SessionIdleMinutes > maxSessionIdleMinutes:
		errs.add("session_idle_minutes", CodeOutOfRange, "must be between 5 minutes and 30 days")
	case s.SecondFactorOff && s.SessionIdleMinutes > maxSessionIdleNoSecondFactor:
		errs.add("session_idle_minutes", CodeOutOfRange, "must be at most 1 hour while the second factor is off")
	}
	if s.SessionAbsoluteMinutes < s.SessionIdleMinutes || s.SessionAbsoluteMinutes > maxSessionAbsoluteMinutes {
		errs.add("session_absolute_minutes", CodeOutOfRange, "must be at least the idle timeout and at most 30 days")
	}
	s.checkSignIn(errs, publicURLUsable)
}

// normalizeMultiFactor: access compares the claim and values exactly, so
// the stored form is trimmed, sorted and without repeats.
func (o *OIDC) normalizeMultiFactor() {
	o.MultiFactorClaim = strings.TrimSpace(o.MultiFactorClaim)
	var values []string
	for _, v := range o.MultiFactorValues {
		if v = strings.TrimSpace(v); v != "" {
			values = append(values, v)
		}
	}
	o.MultiFactorValues = sortedSet(values)
}

// normalizeLabel stores the button label in its enforced form, the words
// the sign-in button and access's oidc_provider show. OIDC on needs one.
func (o *OIDC) normalizeLabel(errs *fieldErrors) {
	label, err := "", access.ErrDisplayNameEmpty
	if trimmed := strings.TrimSpace(o.Label); trimmed != "" {
		label, err = access.NormalizeDisplayName(trimmed, maxOIDCLabelRunes)
	}
	switch {
	case errors.Is(err, access.ErrDisplayNameEmpty):
		o.Label = ""
		if o.Enabled {
			errs.add("oidc.label", CodeRequired, "Single sign-on needs a button label")
		}
	case errors.Is(err, access.ErrDisplayNameTooLong):
		errs.add("oidc.label", CodeInvalid, "This label cannot be shown on the sign-in button: it is longer than 64 characters")
	case err != nil:
		errs.add("oidc.label", CodeInvalid, "This label cannot be shown on the sign-in button: it holds a control, invisible or unassigned character")
	default:
		o.Label = label
	}
}

// normalizePublicURL stores the public URL as its origin and reports whether
// it is usable: empty, or passed by both checkURL and canonicalOrigin. An
// unusable one already carries its field error.
func (s *Security) normalizePublicURL(errs *fieldErrors) bool {
	s.PublicURL = strings.TrimSpace(s.PublicURL)
	if s.PublicURL == "" {
		return true
	}
	if !checkURL(errs, "public_url", s.PublicURL, true) || !s.canonicalOrigin(errs) {
		return false
	}
	checkPublicHost(errs, s.PublicURL)
	return true
}

// canonicalOrigin stores the public URL as the one web origin it names, so
// the relying party, the host check, the bootstrap's public origin and the
// OIDC redirect all read one value.
func (s *Security) canonicalOrigin(errs *fieldErrors) bool {
	o, err := access.ParseOrigin(s.PublicURL)
	if err != nil {
		errs.add("public_url", CodeInvalidURL, "This address is not a valid web origin ("+originWords(err)+")")
		return false
	}
	s.PublicURL = o.String()
	return true
}

// originWords is the remedy for a ParseOrigin refusal; the error's own text
// is diagnostic and names the refused value.
func originWords(err error) string {
	if oe, ok := errors.AsType[*access.OriginError](err); ok {
		switch oe.Reason {
		case access.OriginRejectTrailingDot:
			return "remove the dot at the end of the host name"
		case access.OriginRejectEmptyLabel:
			return "the host name has an empty part between two dots"
		case access.OriginRejectNonASCII:
			return "write the host name in its ASCII form, such as xn--sadex-bsa.example"
		default:
		}
	}
	return "use https://host or https://host:port"
}

// checkSignIn refuses the sign-in combinations that leave no way in
// whatever the account holds. Whether the owner keeps a working method is
// decided inside the save's transaction, not here. publicURLUsable is
// normalizePublicURL's answer, so a refused URL gets no second error.
func (s *Security) checkSignIn(errs *fieldErrors, publicURLUsable bool) {
	if s.OIDC.Enabled && publicURLUsable && HTTPSOrigin(s.PublicURL) == "" {
		errs.add("public_url", CodeInvalid, "OIDC needs an https public URL")
	}
}

// HTTPSOrigin is publicURL's canonical origin when it is https, "" for any
// other value.
func HTTPSOrigin(publicURL string) string {
	o, err := access.ParseOrigin(publicURL)
	if err != nil {
		return ""
	}
	if s := o.String(); strings.HasPrefix(s, "https://") {
		return s
	}
	return ""
}
