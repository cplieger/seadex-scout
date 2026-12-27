// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package seedv2

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// planParts plans every part: each v2 configured, settled as a save would
// validate it, and each other part at its default.
func (p *plan) planParts(cfg *v2Config, lookup func(string) (string, bool)) {
	v2 := map[settings.PartName]settings.Part{settings.PartConnections: p.connections(cfg, lookup)}
	if cfg != nil {
		v2[settings.PartChecks] = p.checks(cfg.file.PollInterval)
		v2[settings.PartFilters] = filtersOf(&cfg.file)
		v2[settings.PartIndexer] = indexerOf(&cfg.file.Indexer)
	}
	for _, name := range settings.Parts() {
		part, ok := v2[name]
		if !ok {
			p.parts = append(p.parts, settings.Default(name))
			continue
		}
		settled, refused := settle(part)
		p.refused = append(p.refused, refused...)
		p.parts = append(p.parts, settled)
	}
}

// The arrs, as config.yaml's sections and the Connections part name them.
const (
	arrSonarr = "sonarr"
	arrRadarr = "radarr"
)

// connections is v2's arr sections, an arr whose section sets no URL taking
// it from SONARR_URL or RADARR_URL.
func (p *plan) connections(cfg *v2Config, lookup func(string) (string, bool)) *settings.Connections {
	conn := &settings.Connections{}
	for _, a := range []struct{ name, env string }{{arrSonarr, EnvSonarrURL}, {arrRadarr, EnvRadarrURL}} {
		var af arrFile
		urlFrom := ""
		if cfg != nil {
			af, urlFrom = *arrOf(&cfg.file, a.name), cfg.urlFrom[a.name]
		}
		url, env := "", ""
		switch v, ok := lookup(a.env); {
		case strings.TrimSpace(af.URL) != "":
			url, env = af.URL, urlFrom
		case ok && strings.TrimSpace(v) != "":
			url, env = v, a.env
		}
		if env != "" {
			p.envURLs = append(p.envURLs, env)
		}
		seedArr(arrIn(conn, a.name), &af, url)
	}
	return conn
}

// seedArr sets dst from v2's section af and the URL chosen for it. The arr
// is on as its section's enabled says, else exactly when it has a URL, as
// in v2.
func seedArr(dst *settings.Arr, af *arrFile, url string) {
	dst.URL, dst.PublicURL, dst.Enabled = url, af.PublicURL, url != ""
	if af.Enabled != nil {
		dst.Enabled = *af.Enabled
	}
}

func arrIn(c *settings.Connections, name string) *settings.Arr {
	if name == arrRadarr {
		return &c.Radarr
	}
	return &c.Sonarr
}

func arrOf(fc *fileConfig, name string) *arrFile {
	if name == arrRadarr {
		return &fc.Radarr
	}
	return &fc.Sonarr
}

// checks is v2's poll_interval: off, disabled or a zero duration is the
// trigger-only cadence, a positive duration of whole minutes the quick
// check's interval. Anything else is refused here, since the part holds
// minutes, and leaves the part at its default.
func (p *plan) checks(raw string) settings.Part {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return settings.Default(settings.PartChecks)
	}
	if s := strings.ToLower(trimmed); s == "off" || s == "disabled" {
		return &settings.Checks{TriggerOnly: true}
	}
	d, err := time.ParseDuration(trimmed)
	switch {
	case err != nil, d < 0, d%time.Minute != 0:
		p.refused = append(p.refused, refusal{field: "checks.quick_interval_minutes", code: settings.CodeInvalid})
		return settings.Default(settings.PartChecks)
	case d == 0:
		return &settings.Checks{TriggerOnly: true}
	}
	return &settings.Checks{QuickIntervalMinutes: int(d / time.Minute)}
}

// pathExcludeTags is the Filters part's tag map, as its field errors name it.
const pathExcludeTags = "exclude_tags"

func filtersOf(fc *fileConfig) *settings.Filters {
	return &settings.Filters{
		ExcludeTags:      fc.Filters.ExcludeTags,
		ArrTagsInclude:   fc.ArrTags.Include,
		ArrTagsExclude:   fc.ArrTags.Exclude,
		Ignore:           fc.Filters.Ignore,
		ExcludeRemux:     fc.Filters.ExcludeRemux,
		RequireDualAudio: fc.Filters.RequireDualAudio,
		ExcludeSpecials:  fc.Filters.ExcludeSpecials,
		AnimeBytes:       fc.AnimeBytes,
	}
}

func indexerOf(ix *indexerFile) *settings.Indexer {
	return &settings.Indexer{NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL}
}

// maxSettleRounds bounds settle: clearing a refused field never makes
// another field invalid, so one round clears every refusal and the next
// validates.
const maxSettleRounds = 4

// settle validates part as a save would, clearing each refused field to
// its default (an arr's refused URL also turns that arr off) until the
// part validates, and names each refused field once with the validator's
// code. A refusal it cannot clear leaves the whole part at its default.
func settle(part settings.Part) (settings.Part, []refusal) {
	name := part.PartName()
	var refused []refusal
	for range maxSettleRounds {
		v, err := settings.Validate(part)
		if err == nil {
			return v, refused
		}
		ie, ok := errors.AsType[*settings.InvalidError](err)
		if !ok {
			break
		}
		for _, fe := range ie.Fields {
			path := string(name) + "." + fe.Path
			if !slices.ContainsFunc(refused, func(r refusal) bool { return r.field == path }) {
				refused = append(refused, refusal{field: path, code: fe.Code})
			}
		}
		if !clearRefused(part, ie.Fields) {
			break
		}
	}
	return settings.Default(name), refused
}

// clearRefused sets each refused field of part to its default, reporting
// whether it cleared any.
func clearRefused(part settings.Part, refused []settings.FieldError) bool {
	switch v := part.(type) {
	case *settings.Connections:
		return clearConnections(v, refused)
	case *settings.Checks:
		cleared := false
		for _, fe := range refused {
			if fe.Path == "quick_interval_minutes" {
				v.QuickIntervalMinutes, cleared = 0, true
			}
		}
		return cleared
	case *settings.Filters:
		return clearFilters(v, refused)
	case *settings.Indexer:
		cleared := false
		for _, fe := range refused {
			switch fe.Path {
			case "nyaa_torznab_url":
				v.NyaaTorznabURL, cleared = "", true
			case "ab_torznab_url":
				v.ABTorznabURL, cleared = "", true
			}
		}
		return cleared
	}
	return false
}

func clearConnections(c *settings.Connections, refused []settings.FieldError) bool {
	cleared := false
	for _, fe := range refused {
		name, sub, _ := strings.Cut(fe.Path, ".")
		arr := arrIn(c, name)
		switch sub {
		case "url":
			arr.URL, arr.Enabled, cleared = "", false, true
		case "public_url":
			arr.PublicURL, cleared = "", true
		}
	}
	return cleared
}

func clearFilters(f *settings.Filters, refused []settings.FieldError) bool {
	cleared := false
	drop := map[string][]int{}
	for _, fe := range refused {
		name, i, indexed := cutIndex(fe.Path)
		switch {
		case indexed:
			drop[name] = append(drop[name], i)
		case fe.Path == "ignore":
			f.Ignore = nil
		case fe.Path == pathExcludeTags && fe.Code == settings.CodeTooMany:
			f.ExcludeTags = nil
		case fe.Path == pathExcludeTags:
			f.ExcludeTags = withoutTag(f.ExcludeTags, "")
		case strings.HasPrefix(fe.Path, pathExcludeTags+"."):
			f.ExcludeTags = withoutTag(f.ExcludeTags, strings.TrimPrefix(fe.Path, pathExcludeTags+"."))
		default:
			continue
		}
		cleared = true
	}
	f.Ignore = without(f.Ignore, drop["ignore"])
	f.ArrTagsInclude = without(f.ArrTagsInclude, drop["arr_tags_include"])
	f.ArrTagsExclude = without(f.ArrTagsExclude, drop["arr_tags_exclude"])
	return cleared
}

// withoutTag drops every spelling of the tag whose canonical form is key.
func withoutTag(tags map[string][]string, key string) map[string][]string {
	out := maps.Clone(tags)
	maps.DeleteFunc(out, func(tag string, _ []string) bool { return tagfilter.Canonical(tag) == key })
	return out
}

// cutIndex splits "name[i]".
func cutIndex(path string) (name string, i int, ok bool) {
	name, rest, found := strings.Cut(path, "[")
	digits, closed := strings.CutSuffix(rest, "]")
	if !found || !closed {
		return "", 0, false
	}
	i, err := strconv.Atoi(digits)
	return name, i, err == nil
}

func without[T any](xs []T, drop []int) []T {
	if len(drop) == 0 {
		return xs
	}
	var out []T
	for i, x := range xs {
		if !slices.Contains(drop, i) {
			out = append(out, x)
		}
	}
	return out
}
