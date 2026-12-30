package settings_test

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// fieldCodes answers path=code for each field error of p's validation, in
// order.
func fieldCodes(t *testing.T, p settings.Part) []string {
	t.Helper()
	_, err := settings.Validate(p)
	if err == nil {
		return nil
	}
	var inv *settings.InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("Validate = %v, want an *InvalidError", err)
	}
	if inv.Part != p.PartName() {
		t.Errorf("InvalidError.Part = %s, want %s", inv.Part, p.PartName())
	}
	out := make([]string, 0, len(inv.Fields))
	for _, f := range inv.Fields {
		if !f.Valid() {
			t.Errorf("field %+v is not one the wire takes", f)
		}
		out = append(out, f.Path+"="+string(f.Code))
	}
	return out
}

func manyTags(n int) map[string][]string {
	out := map[string][]string{}
	for i := range n {
		out["tag"+strconv.Itoa(i)] = []string{"feed"}
	}
	return out
}

func TestValidate(t *testing.T) {
	cases := map[string]struct {
		part settings.Part
		want []string
	}{
		"an enabled arr with a URL is valid": {
			part: &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989", PublicURL: "https://sonarr.example.com"}},
		},
		"a disabled arr may keep its URL": {
			part: &settings.Connections{Radarr: settings.Arr{URL: "http://radarr:7878"}},
		},
		"an arr URL with a fragment, a bad port or no host is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr:8989/#x"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr:0", PublicURL: "https://"},
			},
			want: []string{"sonarr.url=malformed", "radarr.url=malformed", "radarr.public_url=malformed"},
		},
		"a quick interval under 15 minutes is refused": {
			part: &settings.Checks{QuickIntervalMinutes: 10},
			want: []string{"quick_interval_minutes=range"},
		},
		"a quick interval over 30 days is refused": {
			part: &settings.Checks{QuickIntervalMinutes: 30*24*60 + 1},
			want: []string{"quick_interval_minutes=range"},
		},
		"trigger-only needs no interval": {
			part: &settings.Checks{TriggerOnly: true},
		},
		"an exclude tag with no surface or an unknown one is refused": {
			part: &settings.Filters{ExcludeTags: map[string][]string{"broken": nil, "vfr": {"inbox"}}},
			want: []string{"exclude_tags[broken]=required", "exclude_tags[vfr]=enum"},
		},
		"a blank or over-long tag is refused": {
			part: &settings.Filters{ExcludeTags: map[string][]string{" ": {"feed"}, strings.Repeat("x", 65): {"feed"}}},
			want: []string{"exclude_tags=required", "exclude_tags[" + strings.Repeat("x", 65) + "]=range"},
		},
		"two spellings of one tag are refused": {
			part: &settings.Filters{ExcludeTags: map[string][]string{"VFR": {"feed"}, "vfr ": {"report"}}},
			want: []string{"exclude_tags[vfr]=duplicate"},
		},
		"more than 32 exclude tags are refused": {
			part: &settings.Filters{ExcludeTags: manyTags(33)},
			want: []string{"exclude_tags=range"},
		},
		"a non-positive ignore id is refused": {
			part: &settings.Filters{Ignore: []int{5, 0}},
			want: []string{"ignore[1]=range"},
		},
		"more than 512 ignore ids are refused": {
			part: &settings.Filters{Ignore: make([]int, 513)},
			want: []string{"ignore=range"},
		},
		"a blank arr tag is refused": {
			part: &settings.Filters{ArrTagsExclude: []string{"4k", " "}},
			want: []string{"arr_tags_exclude[1]=required"},
		},
		"an unknown column is refused": {
			part: &settings.Display{Columns: []string{"title", "rating"}},
			want: []string{"columns[1]=enum"},
		},
		"a Torznab URL must be http or https": {
			part: &settings.Indexer{NyaaTorznabURL: "prowlarr:9696"},
			want: []string{"nyaa_torznab_url=malformed"},
		},
		"a URL carrying a credential is refused": {
			part: &settings.Indexer{
				NyaaTorznabURL: "http://prowlarr:9696/1/api?t=search&APIKEY=x",
				ABTorznabURL:   "http://prowlarr:9696/2/api?limit=5;passkey=x",
			},
			want: []string{"nyaa_torznab_url=malformed", "ab_torznab_url=malformed"},
		},
		"a URL with user info is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://admin:hunter2@sonarr:8989"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr:7878", PublicURL: "https://me@radarr.example.com"},
			},
			want: []string{"sonarr.url=malformed", "radarr.public_url=malformed"},
		},
		"a URL with a dot segment, encoded or not, is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://h/%2e%2e/x", PublicURL: "https://sonarr.example.com/./web"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com/radarr/..", PublicURL: "https://radarr.example.com/%2E%2e/web"},
			},
			want: []string{"sonarr.url=malformed", "sonarr.public_url=malformed", "radarr.url=malformed", "radarr.public_url=malformed"},
		},
		"a Torznab URL with a dot segment is refused": {
			part: &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com/1/../2/api", ABTorznabURL: "http://prowlarr.example.com/%2e/2/api"},
			want: []string{"nyaa_torznab_url=malformed", "ab_torznab_url=malformed"},
		},
		"a dotted name that is not a dot segment is kept": {
			part: &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com/.sonarr/..x/a.b"}},
		},
		"a percent-encoded credential name is refused": {
			part: &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com/1/api?%61pikey=x"},
			want: []string{"nyaa_torznab_url=malformed"},
		},
		"an arr URL with a backslash or an embedded tab or newline is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: `http://sonarr.example.com/api\v3`, PublicURL: "https://sonarr.example.com/\tweb"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com:7878", PublicURL: "https://radarr\n.example.com"},
			},
			want: []string{"sonarr.url=malformed", "sonarr.public_url=malformed", "radarr.public_url=malformed"},
		},
		"a Torznab URL with a backslash or a tab is refused": {
			part: &settings.Indexer{NyaaTorznabURL: `http://prowlarr.example.com/1\api`, ABTorznabURL: "http://prowlarr.example.com/2/\tapi"},
			want: []string{"nyaa_torznab_url=malformed", "ab_torznab_url=malformed"},
		},
		"a public URL with a query is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com", PublicURL: "https://sonarr.example.com/?x=1"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com", PublicURL: "https://radarr.example.com?"},
			},
			want: []string{"sonarr.public_url=malformed", "radarr.public_url=malformed"},
		},
		"a Torznab URL query with no credential name is kept": {
			part: &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api?t=search&cat=5070"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := fieldCodes(t, tc.part)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("field errors = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestValidateStoresWireSafeTags pins each tag's stored form as the one the
// wire answers: an unsafe rune reads as a space in a SeaDex tag key and in
// an arr tag label.
func TestValidateStoresWireSafeTags(t *testing.T) {
	p, err := settings.Validate(&settings.Filters{
		ExcludeTags:    map[string][]string{"Deband\u202eRecommended": {"feed"}},
		ArrTagsInclude: []string{" Keep\u202eMe "},
	})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	f := p.(*settings.Filters)
	if _, ok := f.ExcludeTags["deband recommended"]; !ok || len(f.ExcludeTags) != 1 {
		t.Errorf("exclude_tags = %q, want the key deband recommended", f.ExcludeTags)
	}
	if !slices.Equal(f.ArrTagsInclude, []string{"Keep Me"}) {
		t.Errorf("arr_tags_include = %q, want [Keep Me]", f.ArrTagsInclude)
	}
}

func TestArrURLRefusesWhatASaveRefuses(t *testing.T) {
	if got, err := settings.ArrURL("  http://sonarr:8989/base/ "); err != nil || got != "http://sonarr:8989/base" {
		t.Errorf("ArrURL of a saved form = %q, %v; want the form a save keeps", got, err)
	}
	for _, raw := range []string{"", "sonarr:8989", "http://user:pw@sonarr:8989", "http://sonarr:8989/?apikey=x", "http://sonarr:8989/a/../b", "http://sonarr:8989/#x"} {
		_, err := settings.ArrURL(raw)
		ie, ok := errors.AsType[*settings.InvalidError](err)
		if !ok || ie.Part != settings.PartConnections || len(ie.Fields) != 1 || ie.Fields[0].Path != "url" || ie.Fields[0].Code != errcode.FieldMalformed {
			t.Errorf("ArrURL(%q) = %v, want one malformed field at url", raw, err)
		}
		saved := fieldCodes(t, &settings.Connections{Sonarr: settings.Arr{URL: raw, Enabled: true}})
		if len(saved) == 0 {
			t.Errorf("a save of %q is accepted while ArrURL refuses it", raw)
		}
	}
}

// addressPart is a part with address in one of its fields, by the field's path.
var addressPart = map[string]func(address string) settings.Part{
	"sonarr.url": func(a string) settings.Part {
		return &settings.Connections{Sonarr: settings.Arr{URL: a, Enabled: true}}
	},
	"radarr.url": func(a string) settings.Part {
		return &settings.Connections{Radarr: settings.Arr{URL: a, Enabled: true}}
	},
	"sonarr.public_url": func(a string) settings.Part { return &settings.Connections{Sonarr: settings.Arr{PublicURL: a}} },
	"nyaa_torznab_url":  func(a string) settings.Part { return &settings.Indexer{NyaaTorznabURL: a} },
	"ab_torznab_url":    func(a string) settings.Part { return &settings.Indexer{ABTorznabURL: a} },
}

// TestASaveTakesTheAddressesTheClientTakes: an address the client refuses, once saved,
// leaves an arr unread with nothing but a line in the log.
func TestASaveTakesTheAddressesTheClientTakes(t *testing.T) {
	for _, address := range []string{
		" http://sonarr:8989 ", "http://sönarr", "http://sonarr:08989", "http://sonarr:", "http://sonarr.:8989",
		"http://[2001:db8::10]:8989", "http://my_sonarr:8989", "HTTP://Sonarr:80/", "http://nas/tv shows/sonarr",
		"http://nas/fernsehen für mich", "http://nas/%40home/sonarr", "http://nas/a|b", "http://nas/a//sonarr",
	} {
		if _, err := httpclient.ParseBaseURL(strings.TrimSpace(address), httpclient.AllowPlaintext(true)); err != nil {
			t.Fatalf("the client refuses %q: %v", address, err)
		}
		for path, part := range addressPart {
			if _, err := settings.Validate(part(address)); err != nil {
				t.Errorf("%s %q: %v, want it saved", path, address, err)
			}
		}
	}
	for _, address := range []string{
		"http://kim:made-up@sonarr:8989", "http://kim@nas/@home", "http://sonarr:0", "ftp://sonarr",
		"http://nas/a%2Fb", "http://nas/a/../sonarr", `http://nas/a\b`, "http://",
	} {
		_, err := httpclient.ParseBaseURL(address, httpclient.AllowPlaintext(true))
		refused, ok := errors.AsType[*httpclient.BaseURLError](err)
		if !ok {
			t.Fatalf("the client takes %q", address)
		}
		for path, part := range addressPart {
			_, err := settings.Validate(part(address))
			ie, ok := errors.AsType[*settings.InvalidError](err)
			if want := path + ": " + refused.Advice(); !ok || ie.Advice != want {
				t.Errorf("%s %q: %#v, want the refusal %q", path, address, err, want)
			}
		}
	}
}

// TestAnAtSignInThePathIsKeptEscaped: a NAS names its folders so. Each call would
// take the sign for the end of a user name, so the address is saved with it
// escaped. A user name before the host stays refused.
func TestAnAtSignInThePathIsKeptEscaped(t *testing.T) {
	saved, err := settings.Validate(&settings.Connections{
		Sonarr: settings.Arr{Enabled: true, URL: "http://nas/@appdata/sonarr", PublicURL: "https://nas.example.com/@web"},
	})
	if err != nil {
		t.Fatalf("Validate = %v", err)
	}
	if got := saved.(*settings.Connections).Sonarr; got.URL != "http://nas/%40appdata/sonarr" || got.PublicURL != "https://nas.example.com/%40web" {
		t.Errorf("saved %+v, want each @ of the path as %%40", got)
	}
	feed, err := settings.Validate(&settings.Indexer{NyaaTorznabURL: "http://nas/@appdata/1/api?limit=5"})
	if err != nil {
		t.Fatalf("Validate = %v", err)
	}
	if got := feed.(*settings.Indexer).NyaaTorznabURL; got != "http://nas/%40appdata/1/api?limit=5" {
		t.Errorf("saved %q, want the @ of the path as %%40", got)
	}
	if _, err := settings.ArrURL("http://user@nas/@appdata"); !errors.Is(err, settings.ErrInvalid) {
		t.Errorf("a user name before the host = %v, want it refused", err)
	}
}

// TestASpaceInAQueryIsRefused: such an address was saved and then broke every
// request to Prowlarr.
func TestASpaceInAQueryIsRefused(t *testing.T) {
	for _, address := range []string{"http://prowlarr:9696/1/api?cat=5070 &limit=5", "http://prowlarr:9696/1/api?cat=5070&\u00a0limit=5"} {
		_, err := settings.Validate(&settings.Indexer{NyaaTorznabURL: address})
		ie, ok := errors.AsType[*settings.InvalidError](err)
		if !ok || len(ie.Fields) != 1 || ie.Fields[0].Path != "nyaa_torznab_url" || ie.Advice == "" {
			t.Errorf("%q = %v, want it refused at its field with what to change", address, err)
		}
	}
}
