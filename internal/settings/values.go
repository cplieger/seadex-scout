package settings

import (
	"bytes"
	"errors"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/credname"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// Address is where another program answers, in the form the HTTP client sends to, which
// a gate compares each call with. A text that is no address stays as it was typed: the
// check of its section says what is wrong with it.
type Address string

// UnmarshalText reads what a person typed.
func (a *Address) UnmarshalText(b []byte) error {
	text, _ := addressOf(string(b))
	*a = Address(text)
	return nil
}

// TorznabAddress is an Address that may end in a query, to which each call adds its own.
type TorznabAddress string

// UnmarshalText reads what a person typed.
func (a *TorznabAddress) UnmarshalText(b []byte) error {
	text, _ := torznabOf(string(b))
	*a = TorznabAddress(text)
	return nil
}

// addressOf is raw as an Address, and why it is none.
func addressOf(raw string) (string, httpclient.BaseURLReason) {
	raw = strings.TrimSpace(raw)
	text := raw
	// The client takes every @ for the end of a user name, so one in the path goes escaped.
	if u, err := url.Parse(raw); err == nil && u.User == nil {
		text = strings.ReplaceAll(raw, "@", "%40")
	}
	base, err := httpclient.ParseBaseURL(text, httpclient.AllowPlaintext(true))
	if refused, is := errors.AsType[*httpclient.BaseURLError](err); is {
		return raw, refused.Reason
	}
	return base.String(), ""
}

// addressQuery is why the query of a TorznabAddress is refused: a stored setting goes to
// the browser, so no key stands in one.
const addressQuery httpclient.BaseURLReason = "torznab_query"

func torznabOf(raw string) (string, httpclient.BaseURLReason) {
	raw = strings.TrimSpace(raw)
	before, query, _ := strings.Cut(raw, "?")
	address, wrong := addressOf(before)
	switch {
	case wrong != "":
		return raw, wrong
	case query == "":
		return address, ""
	}
	whole := address + "?" + query
	if _, err := url.Parse(whole); err != nil || strings.Contains(query, "#") || strings.ContainsFunc(query, unicode.IsSpace) || namesCredential(query) {
		return raw, addressQuery
	}
	return whole, ""
}

func namesCredential(rawQuery string) bool {
	for name := range urlform.RawQueryNames(rawQuery) {
		if credname.IsName(name) {
			return true
		}
	}
	return false
}

// addressCode is the code of an address that is refused for reason.
func addressCode(reason httpclient.BaseURLReason) errcode.Code {
	return errcode.Code("address_" + string(reason))
}

// AddressCodes are why an address is refused, each with what to do.
func AddressCodes() map[errcode.Code]string {
	all := map[errcode.Code]string{addressCode(addressQuery): "Behind the ? it must not hold a key, a passkey, a space or a #."}
	for _, r := range []httpclient.BaseURLReason{
		httpclient.BaseURLMalformed, httpclient.BaseURLScheme, httpclient.BaseURLUserInfo, httpclient.BaseURLHost,
		httpclient.BaseURLPort, httpclient.BaseURLQuery, httpclient.BaseURLPath,
	} {
		all[addressCode(r)] = "Write the address differently: " + (&httpclient.BaseURLError{Reason: r}).Advice() + "."
	}
	return all
}

// checkAddress refuses text, which stands at at, when read finds no address in it.
func checkAddress(f settings.Findings, at, text string, read func(string) (string, httpclient.BaseURLReason)) {
	if _, wrong := read(text); text != "" && wrong != "" {
		f.Refuse(at, addressCode(wrong), at)
	}
}

func checkArr(f settings.Findings, a ArrConnection) {
	if a.Enabled && a.URL == "" {
		f.Refuse("url", errcode.FieldRequired, "url", "enabled")
	}
	checkAddress(f, "url", string(a.URL), addressOf)
	checkAddress(f, "public_url", string(a.PublicURL), addressOf)
}

// checkChecks holds the two numbers to their ranges: the library reads a stored one as it
// is, and with none every finished check would be too old and every quick check due.
func checkChecks(f settings.Findings, c Checks) {
	checkRange(f, "quick_interval_minutes", c.QuickIntervalMinutes)
	checkRange(f, "keep_days", c.KeepDays)
}

func checkRange[N interface {
	~int
	Range() (lo, hi int64)
}](f settings.Findings, at string, n N) {
	if lo, hi := n.Range(); int64(n) < lo || int64(n) > hi {
		f.RefuseRange(at, errcode.Range{Min: &lo, Max: &hi}, at)
	}
}

func checkIndexer(f settings.Findings, ix Indexer) {
	checkAddress(f, "nyaa_torznab_url", string(ix.NyaaTorznabURL), torznabOf)
	checkAddress(f, "ab_torznab_url", string(ix.ABTorznabURL), torznabOf)
}

func checkFilters(f settings.Findings, v Filters) { //nolint:gocritic // hugeParam: the library's signature
	for _, tag := range slices.Sorted(maps.Keys(v.ExcludeTags)) {
		if len(v.ExcludeTags[tag]) == 0 {
			at := "exclude_tags[" + string(tag) + "]"
			f.Refuse(at, errcode.FieldRequired, at)
		}
	}
	checkCount(f, "exclude_tags", len(v.ExcludeTags), maxExcludeTags)
	checkCount(f, "ignore", len(v.Ignore), maxIgnored)
	checkArrTags(f, "arr_tags_include", v.ArrTagsInclude)
	checkArrTags(f, "arr_tags_exclude", v.ArrTagsExclude)
}

func checkCount(f settings.Findings, at string, n int, most int64) {
	if int64(n) > most {
		f.RefuseRange(at, errcode.Range{Min: new(int64), Max: &most, Of: errcode.RangeItems}, at)
	}
}

func checkArrTags(f settings.Findings, field string, tags []ArrTag) {
	if i := slices.Index(tags, ""); i >= 0 {
		at := field + "[" + strconv.Itoa(i) + "]"
		f.Refuse(at, errcode.FieldRequired, at)
	}
}

// Minutes is the time between two quick checks.
type Minutes int

// Range bounds Minutes: SeaDex asks for no less, and 30 days are the most.
func (Minutes) Range() (lo, hi int64) { return 15, 30 * 24 * 60 }

// Days is how long something stays.
type Days int

// Range bounds Days: up to three years.
func (Days) Range() (lo, hi int64) { return 7, 1096 }

// AniListID names an entry.
type AniListID int

// Range bounds AniListID.
func (AniListID) Range() (lo, hi int64) { return 1, math.MaxInt32 }

// Ignored are entries.
type Ignored []AniListID

// The most entries that are ignored, and tags with a rule of their own.
const (
	maxIgnored     = 512
	maxExcludeTags = 32
)

// Tag is a tag of SeaDex as every comparison reads it (tagfilter.Canonical).
type Tag string

// UnmarshalText reads any spelling of it.
func (t *Tag) UnmarshalText(b []byte) error {
	*t = Tag(tagfilter.Canonical(string(b)))
	return nil
}

// Bytes bounds a Tag.
func (Tag) Bytes() (lo, hi int) { return 1, tagfilter.MaxTagLen }

// Surface is a place a release can be left out of.
type Surface string

// Values lists the places.
func (Surface) Values() []string { return tagfilter.SurfaceNames() }

// ArrTag is a label in Sonarr or Radarr as the tag picker answers it, which the match
// reads theirs as.
type ArrTag string

// UnmarshalText reads what a person typed.
func (t *ArrTag) UnmarshalText(b []byte) error {
	*t = ArrTag(strings.TrimSpace(textsafe.SanitizeSingleLine(string(b))))
	return nil
}

// Column is a column of the Library.
type Column string

// Values lists the columns.
func (Column) Values() []string {
	return []string{"action", "arr", "group", "monitored", "scope", "since", "size", "title", "verdict"}
}

// LogLevel is how much the log says.
type LogLevel string

// Values lists the levels.
func (LogLevel) Values() []string { return []string{"debug", "info", "warn", "error"} }

// LogFormat is the form of each line of the log.
type LogFormat string

// Values lists the forms.
func (LogFormat) Values() []string { return []string{"json", "text"} }

// keyAlphabet is every byte a key may hold: arrapi refuses an arr key with any other, and
// the Prowlarr key and the passkey take the same rule.
const keyAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-"

// Key is a key or a passkey that a person types.
type Key struct{ httpwire.Secret }

// UnmarshalText refuses a text that is none, such as one copied with a space.
func (k *Key) UnmarshalText(b []byte) error {
	if len(bytes.Trim(b, keyAlphabet)) > 0 {
		return errors.New("a key has only letters, digits, dots, dashes and underscores")
	}
	return k.Secret.UnmarshalText(b)
}

// ArrSecrets are the secrets of Sonarr's or Radarr's section, as a save sends them.
type ArrSecrets struct {
	APIKey Key `json:"api_key,omitzero"`
}

// IndexerSecrets are those of the indexer's.
type IndexerSecrets struct {
	ProwlarrKey Key `json:"prowlarr_key,omitzero"`
	ABPasskey   Key `json:"ab_passkey,omitzero"`
}
