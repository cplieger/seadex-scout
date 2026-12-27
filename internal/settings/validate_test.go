package settings_test

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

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
		if f.Message == "" {
			t.Errorf("field %s has no message", f.Path)
		}
		out = append(out, f.Path+"="+f.Code)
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

// withOIDC is a Security part with OIDC on behind publicURL.
func withOIDC(publicURL string) *settings.Security {
	return &settings.Security{
		SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: publicURL,
		OIDC: settings.OIDC{Enabled: true, Issuer: "https://id.example.com", ClientID: "seadex-scout", Label: "IdP"},
	}
}

// withLabel is withOIDC behind an https public URL with label as the
// button label.
func withLabel(label string) *settings.Security {
	s := withOIDC("https://seadex.example.com")
	s.OIDC.Label = label
	return s
}

func TestPublicURLStoredAsItsOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"HTTPS://Seadex.Example.COM:443/": "https://seadex.example.com",
		"https://seadex.example.com/":     "https://seadex.example.com",
		"https://seadex.example.com:8443": "https://seadex.example.com:8443",
		"http://LOCALHOST:80":             "http://localhost",
		"https://[2001:DB8::1]:8443/":     "https://[2001:db8::1]:8443",
		"":                                "",
	} {
		got, err := settings.Validate(&settings.Security{PublicURL: in})
		if err != nil {
			t.Errorf("Validate(%q): %v", in, err)
			continue
		}
		if url := got.(*settings.Security).PublicURL; url != want {
			t.Errorf("Validate(%q) stores %q, want %q", in, url, want)
		}
	}
}

func TestPublicURLOriginRefusalWords(t *testing.T) {
	const origin = "This address is not a valid web origin ("
	for in, words := range map[string]string{
		"https://seadex.example.com.":      origin + "remove the dot at the end of the host name",
		"https://seadex..example.com":      origin + "the host name has an empty part between two dots",
		"https://séadex.example.com":       origin + "write the host name in its ASCII form",
		"https://seadex.example.com/scout": origin + "use https://host or https://host:port",
		"https://seadex.example.com:08443": origin + "use https://host or https://host:port",
		"https://seadex.example.com/?a=b":  "must not contain a query",
	} {
		for name, part := range map[string]*settings.Security{
			"OIDC off": {PublicURL: in},
			"OIDC on":  withOIDC(in),
		} {
			_, err := settings.Validate(part)
			inv, ok := errors.AsType[*settings.InvalidError](err)
			if !ok || len(inv.Fields) != 1 || inv.Fields[0].Path != "public_url" {
				t.Errorf("%s: Validate(%q) = %v, want one public_url field error", name, in, err)
				continue
			}
			msg := inv.Fields[0].Message
			if !strings.HasPrefix(msg, words) {
				t.Errorf("%s: Validate(%q) message %q, want %q", name, in, msg, words)
			}
			if strings.Contains(msg, "seadex") {
				t.Errorf("%s: Validate(%q) message %q echoes the URL", name, in, msg)
			}
		}
	}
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
			want: []string{"sonarr.url=invalid_url", "radarr.url=invalid_url", "radarr.public_url=invalid_url"},
		},
		"a quick interval under 15 minutes is refused": {
			part: &settings.Checks{QuickIntervalMinutes: 10},
			want: []string{"quick_interval_minutes=out_of_range"},
		},
		"a quick interval over 30 days is refused": {
			part: &settings.Checks{QuickIntervalMinutes: 30*24*60 + 1},
			want: []string{"quick_interval_minutes=out_of_range"},
		},
		"trigger-only needs no interval": {
			part: &settings.Checks{TriggerOnly: true},
		},
		"an exclude tag with no surface or an unknown one is refused": {
			part: &settings.Filters{ExcludeTags: map[string][]string{"broken": nil, "vfr": {"inbox"}}},
			want: []string{"exclude_tags.broken=required", "exclude_tags.vfr=unknown_value"},
		},
		"a blank or over-long tag is refused": {
			part: &settings.Filters{ExcludeTags: map[string][]string{" ": {"feed"}, strings.Repeat("x", 65): {"feed"}}},
			want: []string{"exclude_tags=required", "exclude_tags." + strings.Repeat("x", 65) + "=too_long"},
		},
		"two spellings of one tag are refused": {
			part: &settings.Filters{ExcludeTags: map[string][]string{"VFR": {"feed"}, "vfr ": {"report"}}},
			want: []string{"exclude_tags.vfr=duplicate"},
		},
		"more than 32 exclude tags are refused": {
			part: &settings.Filters{ExcludeTags: manyTags(33)},
			want: []string{"exclude_tags=too_many"},
		},
		"a non-positive ignore id is refused": {
			part: &settings.Filters{Ignore: []int{5, 0}},
			want: []string{"ignore[1]=out_of_range"},
		},
		"more than 512 ignore ids are refused": {
			part: &settings.Filters{Ignore: make([]int, 513)},
			want: []string{"ignore=too_many"},
		},
		"a blank arr tag is refused": {
			part: &settings.Filters{ArrTagsExclude: []string{"4k", " "}},
			want: []string{"arr_tags_exclude[1]=required"},
		},
		"an unknown column is refused": {
			part: &settings.Display{Columns: []string{"title", "rating"}},
			want: []string{"columns[1]=unknown_value"},
		},
		"a Torznab URL must be http or https": {
			part: &settings.Indexer{NyaaTorznabURL: "prowlarr:9696"},
			want: []string{"nyaa_torznab_url=invalid_url"},
		},
		"a URL carrying a credential is refused": {
			part: &settings.Indexer{
				NyaaTorznabURL: "http://prowlarr:9696/1/api?t=search&APIKEY=x",
				ABTorznabURL:   "http://prowlarr:9696/2/api?limit=5;passkey=x",
			},
			want: []string{"nyaa_torznab_url=invalid_url", "ab_torznab_url=invalid_url"},
		},
		"a URL with user info is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://admin:hunter2@sonarr:8989"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr:7878", PublicURL: "https://me@radarr.example.com"},
			},
			want: []string{"sonarr.url=invalid_url", "radarr.public_url=invalid_url"},
		},
		"a URL with a dot segment, encoded or not, is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://h/%2e%2e/x", PublicURL: "https://sonarr.example.com/./web"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com/radarr/..", PublicURL: "https://radarr.example.com/%2E%2e/web"},
			},
			want: []string{"sonarr.url=invalid_url", "sonarr.public_url=invalid_url", "radarr.url=invalid_url", "radarr.public_url=invalid_url"},
		},
		"a Torznab URL with a dot segment is refused": {
			part: &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com/1/../2/api", ABTorznabURL: "http://prowlarr.example.com/%2e/2/api"},
			want: []string{"nyaa_torznab_url=invalid_url", "ab_torznab_url=invalid_url"},
		},
		"a dotted name that is not a dot segment is kept": {
			part: &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com/.sonarr/..x/a.b"}},
		},
		"a percent-encoded credential name is refused": {
			part: &settings.Indexer{NyaaTorznabURL: "http://prowlarr.example.com/1/api?%61pikey=x"},
			want: []string{"nyaa_torznab_url=invalid_url"},
		},
		"an arr URL with a backslash or an embedded tab or newline is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: `http://sonarr.example.com/api\v3`, PublicURL: "https://sonarr.example.com/\tweb"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com:7878", PublicURL: "https://radarr\n.example.com"},
			},
			want: []string{"sonarr.url=invalid_url", "sonarr.public_url=invalid_url", "radarr.public_url=invalid_url"},
		},
		"a Torznab URL with a backslash or a tab is refused": {
			part: &settings.Indexer{NyaaTorznabURL: `http://prowlarr.example.com/1\api`, ABTorznabURL: "http://prowlarr.example.com/2/\tapi"},
			want: []string{"nyaa_torznab_url=invalid_url", "ab_torznab_url=invalid_url"},
		},
		"the security URLs with a backslash or a newline are refused": {
			part: &settings.Security{
				SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440,
				PublicURL: `https://seadex.example.com/app\`, OIDC: settings.OIDC{Issuer: "https://id.example.com/\nrealm"},
			},
			want: []string{"public_url=invalid_url", "oidc.issuer=invalid_url"},
		},
		"an issuer with a query is refused": {
			part: &settings.Security{
				SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440,
				OIDC: settings.OIDC{Issuer: "https://id.example.com/realms/x?x=0123456789abcdef0123456789abcdef"},
			},
			want: []string{"oidc.issuer=invalid_url"},
		},
		"a public URL with a query is refused": {
			part: &settings.Connections{
				Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com", PublicURL: "https://sonarr.example.com/?x=1"},
				Radarr: settings.Arr{Enabled: true, URL: "http://radarr.example.com", PublicURL: "https://radarr.example.com?"},
			},
			want: []string{"sonarr.public_url=invalid_url", "radarr.public_url=invalid_url"},
		},
		"the app's public URL with a query is refused": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "https://seadex.example.com/?a=b"},
			want: []string{"public_url=invalid_url"},
		},
		"a Torznab URL query with no credential name is kept": {
			part: &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api?t=search&cat=5070"},
		},
		"an expected caller names a known arr, a route and one key": {
			part: &settings.Indexer{ExpectedCallers: []settings.ExpectedCaller{
				{Arr: "lidarr", Route: settings.RouteDirect, KeyID: 1},
				{Arr: "sonarr", Route: "carrier pigeon", KeyID: 1, EnvKey: true},
				{Arr: "radarr", Route: settings.RouteDirect},
			}},
			want: []string{
				"expected_callers[0].arr=unknown_value",
				"expected_callers[1].route=unknown_value", "expected_callers[1].key_id=invalid",
				"expected_callers[2].key_id=required",
			},
		},
		"two expected callers for one arr are refused": {
			part: &settings.Indexer{ExpectedCallers: []settings.ExpectedCaller{
				{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 1},
				{Arr: "sonarr", Route: settings.RouteProwlarr, KeyID: 2},
			}},
			want: []string{"expected_callers[1].arr=duplicate"},
		},
		"a 30-day absolute limit is kept": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 43200},
		},
		"an absolute limit over 30 days is refused": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 43201},
			want: []string{"session_absolute_minutes=out_of_range"},
		},
		"a 30-day idle limit with the second factor on is kept": {
			part: &settings.Security{SessionIdleMinutes: 43200, SessionAbsoluteMinutes: 43200},
		},
		"an idle limit over 1 hour with the second factor off is refused": {
			part: &settings.Security{SessionIdleMinutes: 61, SessionAbsoluteMinutes: 1440, SecondFactorOff: true},
			want: []string{"session_idle_minutes=out_of_range"},
		},
		"a 1-hour idle limit with the second factor off is kept": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, SecondFactorOff: true},
		},
		"session timeouts are bounded and the absolute is not under the idle": {
			part: &settings.Security{SessionIdleMinutes: 2, SessionAbsoluteMinutes: 1},
			want: []string{"session_idle_minutes=out_of_range", "session_absolute_minutes=out_of_range"},
		},
		"OIDC on needs an issuer and a client id": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, OIDC: settings.OIDC{Enabled: true}},
			want: []string{"oidc.issuer=required", "oidc.client_id=required", "oidc.label=required", "public_url=invalid"},
		},
		"a public URL on a Torznab feed's host name is refused": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "https://AB.example.com:8443/"},
			want: []string{"public_url=invalid"},
		},
		"a public URL whose first label only starts like a feed's is kept": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "https://abtags.example.com"},
		},
		"a public URL must be an http or https URL": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "seadex.example.com"},
			want: []string{"public_url=invalid_url"},
		},
		"a public URL with a path is no origin": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "https://seadex.example.com/scout"},
			want: []string{"public_url=invalid_url"},
		},
		"a public URL with a trailing dot is no origin": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "https://seadex.example.com."},
			want: []string{"public_url=invalid_url"},
		},
		"OIDC on behind an http public URL on a domain is refused": {
			part: withOIDC("http://seadex.example.com"),
			want: []string{"public_url=invalid"},
		},
		"OIDC on with no public URL is refused": {
			part: withOIDC(""),
			want: []string{"public_url=invalid"},
		},
		"OIDC on behind https is kept":         {part: withOIDC("https://seadex.example.com")},
		"OIDC on needs a button label":         {part: withLabel(""), want: []string{"oidc.label=required"}},
		"OIDC on refuses a blank button label": {part: withLabel(" \u00a0 "), want: []string{"oidc.label=required"}},
		"a button label holding a bidi override is refused": {
			part: withLabel("Id\u202eP"),
			want: []string{"oidc.label=invalid"},
		},
		"a button label over 64 characters is refused": {
			part: withLabel(strings.Repeat("a", 65)),
			want: []string{"oidc.label=invalid"},
		},
		"OIDC off refuses a button label the sign-in button cannot show": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, OIDC: settings.OIDC{Label: "Id\u202eP"}},
			want: []string{"oidc.label=invalid"},
		},
		"OIDC off needs no button label": {
			part: &settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, OIDC: settings.OIDC{Issuer: "https://id.example.com"}},
		},
		"OIDC on behind https on localhost is kept": {part: withOIDC("https://localhost:9118")},
		"OIDC on behind http on localhost is refused": {
			part: withOIDC("http://localhost:9118"),
			want: []string{"public_url=invalid"},
		},
		"OIDC on behind http on a loopback IP is refused": {
			part: withOIDC("http://127.0.0.1:9118"),
			want: []string{"public_url=invalid"},
		},
		"OIDC on behind http on the IPv6 loopback is refused": {
			part: withOIDC("http://[::1]:9118"),
			want: []string{"public_url=invalid"},
		},
		"OIDC on behind http on a LAN address is refused": {
			part: withOIDC("http://192.168.1.10:9118"),
			want: []string{"public_url=invalid"},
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

// TestOIDCLabelStoredEnforced pins that the parser stores the button label
// in the form the sign-in button and oidc.Config.Name show (RFC 8266 §2.3).
func TestOIDCLabelStoredEnforced(t *testing.T) {
	for in, want := range map[string]string{
		"  My\u00a0IdP  ":       "My IdP",
		"Ｋａｎｉ":                  "Kani",
		"Pocket  ID":            "Pocket ID",
		strings.Repeat("a", 64): strings.Repeat("a", 64),
	} {
		got, err := settings.Validate(withLabel(in))
		if err != nil {
			t.Errorf("Validate(label %q): %v", in, err)
			continue
		}
		if label := got.(*settings.Security).OIDC.Label; label != want {
			t.Errorf("Validate(label %q) stores %q, want %q", in, label, want)
		}
	}
}

// TestOIDCMultiFactorValuesStoredAsASet: access compares the values
// exactly, so the stored form is trimmed, sorted and without repeats, and a
// list of blanks stores none.
func TestOIDCMultiFactorValuesStoredAsASet(t *testing.T) {
	for _, c := range []struct {
		name     string
		in, want []string
	}{
		{name: "repeated and out of order", in: []string{"otp", " mfa", "mfa "}, want: []string{"mfa", "otp"}},
		{name: "blanks only", in: []string{" ", ""}, want: nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := settings.Validate(&settings.Security{
				SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440,
				OIDC: settings.OIDC{MultiFactorClaim: " amr ", MultiFactorValues: c.in},
			})
			if err != nil {
				t.Fatalf("Validate: %v", err)
			}
			o := got.(*settings.Security).OIDC
			if o.MultiFactorClaim != "amr" || !slices.Equal(o.MultiFactorValues, c.want) || (c.want == nil) != (o.MultiFactorValues == nil) {
				t.Errorf("stored claim %q values %#v, want amr %#v", o.MultiFactorClaim, o.MultiFactorValues, c.want)
			}
		})
	}
}

// TestDisplayHasNoDensity pins that Display holds no density: the key is
// refused like any other field the part does not have.
func TestDisplayHasNoDensity(t *testing.T) {
	for _, body := range []string{`{"density":"compact"}`, `{"density":"comfortable","columns":["title"]}`} {
		_, err := settings.DecodePart(settings.PartDisplay, []byte(body))
		inv, ok := errors.AsType[*settings.InvalidError](err)
		if !ok || len(inv.Fields) != 1 || inv.Fields[0].Code != settings.CodeMalformed {
			t.Errorf("DecodePart(display, %s) = %v, want one malformed field error", body, err)
		}
	}
}

func TestPublicURLOnAFeedHostNamesTheFeed(t *testing.T) {
	for host, feed := range map[string]string{"nyaa.example.com": "nyaa.", "ab.example.com": "ab."} {
		_, err := settings.Validate(&settings.Security{SessionIdleMinutes: 60, SessionAbsoluteMinutes: 1440, PublicURL: "https://" + host})
		inv, ok := errors.AsType[*settings.InvalidError](err)
		if !ok || len(inv.Fields) != 1 {
			t.Fatalf("Validate(%s) = %v, want one field error", host, err)
		}
		if msg := inv.Fields[0].Message; !strings.Contains(msg, "Torznab feed") || !strings.Contains(msg, "`"+feed+"`") {
			t.Errorf("%s: message %q does not name the %s Torznab feed", host, msg, feed)
		}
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
	if got, err := settings.ArrURL("  http://sonarr:8989/base/ "); err != nil || got != "http://sonarr:8989/base/" {
		t.Errorf("ArrURL of a saved form = %q, %v; want it trimmed", got, err)
	}
	for _, raw := range []string{"", "sonarr:8989", "http://user:pw@sonarr:8989", "http://sonarr:8989/?apikey=x", "http://sonarr:8989/a/../b", "http://sonarr:8989/#x"} {
		_, err := settings.ArrURL(raw)
		ie, ok := errors.AsType[*settings.InvalidError](err)
		if !ok || ie.Part != settings.PartConnections || len(ie.Fields) != 1 || ie.Fields[0].Path != "url" || ie.Fields[0].Code != settings.CodeInvalidURL {
			t.Errorf("ArrURL(%q) = %v, want one invalid_url field at url", raw, err)
		}
		saved := fieldCodes(t, &settings.Connections{Sonarr: settings.Arr{URL: raw, Enabled: true}})
		if len(saved) == 0 {
			t.Errorf("a save of %q is accepted while ArrURL refuses it", raw)
		}
	}
}
