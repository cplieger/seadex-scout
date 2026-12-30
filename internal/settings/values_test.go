package settings_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpclient/v2"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// found takes what a check has against a value, as path and code.
type found []string

func (f *found) Refuse(path string, code errcode.Code, _ ...string) {
	*f = append(*f, path+" "+string(code))
}

func (f *found) RefuseRange(path string, limits errcode.Range, _ ...string) {
	*f = append(*f, path+" at most "+strconv.FormatInt(*limits.Max, 10))
}

// typed is v as a page sends it, read into T, with what the section's check has
// against it.
func typed[T any](t *testing.T, s *libsettings.Section[T], v map[string]any) (is T, bad found) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if s.Default != nil {
		is = s.Default()
	}
	if err := json.Unmarshal(b, &is); err != nil {
		t.Fatal(err)
	}
	if s.Check != nil {
		s.Check(&bad, is)
	}
	return is, bad
}

var sections = settings.New(nil)

// TestAnAddressIsKeptAsTheClientSendsIt: an address the client refuses, once saved,
// leaves an arr unread with nothing but a line in the log. What it takes is saved in the
// form its calls go out in, and saving that again changes nothing.
func TestAnAddressIsKeptAsTheClientSendsIt(t *testing.T) {
	for typed, want := range map[string]string{
		" http://sonarr:8989 ": "http://sonarr:8989", "http://sonarr:8989/base/": "http://sonarr:8989/base", "HTTP://Sonarr:80/": "http://sonarr",
		"http://nas/tv shows/sonarr": "http://nas/tv%20shows/sonarr", "http://nas/.sonarr/..x/a.b": "http://nas/.sonarr/..x/a.b",
		// A NAS names its folders so. Each call would take the sign for the end of a user name.
		"http://nas/@appdata/sonarr": "http://nas/%40appdata/sonarr", "http://nas/%40home/sonarr": "http://nas/%40home/sonarr",
		"": "",
	} {
		var a, again settings.Address
		if err := errors.Join(a.UnmarshalText([]byte(typed)), again.UnmarshalText([]byte(a))); err != nil {
			t.Fatal(err)
		}
		if string(a) != want || again != a {
			t.Errorf("%q is kept as %q and then as %q, want %q both times", typed, a, again, want)
		}
	}
}

func TestAddressesTheClientRefuses(t *testing.T) {
	for _, address := range []string{
		"sonarr:8989", "ftp://sonarr", "http://ann:made-up@sonarr:8989", "http://ann@nas/@home", "http://", "http://sonarr:0",
		"http://sonarr:8989/?x=1", "http://sonarr:8989/#x", "http://nas/a%2Fb", "http://nas/a/../sonarr", "http://nas/%2E%2e/x", `http://nas/a\b`, "http://nas/\tapi",
	} {
		_, err := httpclient.ParseBaseURL(address, httpclient.AllowPlaintext(true))
		refused, ok := errors.AsType[*httpclient.BaseURLError](err)
		if !ok {
			t.Fatalf("the client takes %q", address)
		}
		code := errcode.Code("address_" + string(refused.Reason))
		if advice := settings.AddressCodes()[code]; !strings.Contains(advice, refused.Advice()) {
			t.Errorf("%s says %q, want the client's words %q", code, advice, refused.Advice())
		}
		is, bad := typed(t, sections.Sonarr, map[string]any{"url": address, "public_url": address})
		if want := []string{"url " + string(code), "public_url " + string(code)}; !slices.Equal(bad, want) || string(is.URL) != address {
			t.Errorf("%q is kept as %q with %q, want it as typed with %q", address, is.URL, []string(bad), want)
		}
		if strings.Contains(address, "?") {
			continue // the address of an indexer may have a query
		}
		if _, bad := typed(t, sections.Indexer, map[string]any{"ab_torznab_url": address}); address != "http://sonarr:8989/#x" && !slices.Equal(bad, []string{"ab_torznab_url " + string(code)}) {
			t.Errorf("a tracker at %q has %q against it, want %s", address, []string(bad), code)
		}
	}
}

func TestTheQueryOfATorznabAddress(t *testing.T) {
	for address, want := range map[string]string{
		"http://prowlarr:9696/1/api?t=search&cat=5070": "http://prowlarr:9696/1/api?t=search&cat=5070",
		"http://nas/@appdata/1/api?limit=5":            "http://nas/%40appdata/1/api?limit=5",
		"http://prowlarr:9696/1/api?":                  "http://prowlarr:9696/1/api",
	} {
		if is, bad := typed(t, sections.Indexer, map[string]any{"nyaa_torznab_url": address}); string(is.NyaaTorznabURL) != want || len(bad) != 0 {
			t.Errorf("%q is kept as %q with %q, want %q", address, is.NyaaTorznabURL, []string(bad), want)
		}
	}
	for _, address := range []string{
		"http://prowlarr:9696/1/api?t=search&APIKEY=x", "http://prowlarr:9696/2/api?limit=5;passkey=x", "http://prowlarr:9696/1/api?%61pikey=x",
		"http://prowlarr:9696/1/api?cat=5070 &limit=5", "http://prowlarr:9696/1/api?cat=5070&\u00a0limit=5", "http://prowlarr:9696/1/api?cat=5070#x",
	} {
		if _, bad := typed(t, sections.Indexer, map[string]any{"nyaa_torznab_url": address}); !slices.Equal(bad, []string{"nyaa_torznab_url address_torznab_query"}) {
			t.Errorf("%q has %q against it, want its query refused", address, []string(bad))
		}
	}
}

// TestLimitsOfTheFilters: what a click on "Ignore" adds meets the same limit as a save.
func TestLimitsOfTheFilters(t *testing.T) {
	v := sections.Filters.Default()
	for i := range 32 {
		v.ExcludeTags[settings.Tag("tag"+strconv.Itoa(i))] = []settings.Surface{"feed"}
	}
	for i := range 512 {
		v.SetIgnored(i+1, true)
	}
	v.SetIgnored(1, true)
	var bad found
	if sections.Filters.Check(&bad, v); len(bad) != 0 || len(v.Ignore) != 512 {
		t.Fatalf("%d ignored and %d tags have %q against them", len(v.Ignore), len(v.ExcludeTags), []string(bad))
	}
	v.ExcludeTags["one more"] = []settings.Surface{"feed"}
	v.SetIgnored(1000, true)
	if sections.Filters.Check(&bad, v); !slices.Equal(bad, []string{"exclude_tags at most 32", "ignore at most 512"}) {
		t.Errorf("one more of each has %q against it", []string(bad))
	}
	if v.SetIgnored(1000, false); len(v.Ignore) != 512 {
		t.Errorf("%d ignored after one was taken out, want 512", len(v.Ignore))
	}
}

// TestTagsAreKeptAsTheyAreMatched: an unsafe rune reads as a space in a SeaDex tag and in
// an arr's label, as in what the pickers answer.
func TestTagsAreKeptAsTheyAreMatched(t *testing.T) {
	is, bad := typed(t, sections.Filters, map[string]any{
		"exclude_tags": map[string][]string{"Deband\u202eRecommended": {"feed"}}, "arr_tags_include": []string{" Keep\u202eMe "},
	})
	if _, ok := is.ExcludeTags["deband recommended"]; !ok || !slices.Equal(is.ArrTagsInclude, []settings.ArrTag{"Keep Me"}) || len(bad) != 0 {
		t.Errorf("kept as %q and %q with %q", is.ExcludeTags, is.ArrTagsInclude, []string(bad))
	}
	f := is.TagFilter()
	if !f.Excludes([]string{"Deband Recommended"}, tagfilter.SurfaceFeed) || f.Excludes([]string{"Deband Recommended"}, tagfilter.SurfaceReport) {
		t.Error("the tag is not left out of the feed alone")
	}
}

func TestAKeyHasNoStrangeCharacter(t *testing.T) {
	for text, ok := range map[string]bool{"sentinel-Key_1.2": true, "": true, "sentinel key": false, " sentinel": false, "sentinel\n": false, "s\u00e9ntinel": false} {
		var k settings.Key
		if err := k.UnmarshalText([]byte(text)); (err == nil) != ok {
			t.Errorf("%q = %v, want taken %t", text, err, ok)
		}
	}
}
