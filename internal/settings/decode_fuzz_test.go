package settings_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/settings"
)

// fuzzPart checks DecodePart over untrusted bodies of one part: it never
// panics, refuses only with *InvalidError, and an accepted value is already
// normalized, so encoding and decoding it again gives the same value.
func fuzzPart(f *testing.F, name settings.PartName, seeds ...string) {
	f.Helper()
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := settings.DecodePart(name, data)
		if err != nil {
			if !errors.Is(err, settings.ErrInvalid) {
				t.Fatalf("DecodePart refused with %v, want ErrInvalid", err)
			}
			return
		}
		if p.PartName() != name {
			t.Fatalf("DecodePart(%s) answered the %s part", name, p.PartName())
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		again, err := settings.DecodePart(name, b)
		if err != nil {
			t.Fatalf("re-decoding %s: %v", b, err)
		}
		if !reflect.DeepEqual(p, again) {
			t.Fatalf("round trip changed the part:\n%#v\n%#v", p, again)
		}
	})
}

func FuzzDecodeConnections(f *testing.F) {
	fuzzPart(f, settings.PartConnections,
		`{"sonarr":{"enabled":true,"url":"http://sonarr:8989"}}`,
		`{"radarr":{"url":"http://radarr:7878/#"}}`, `{"sonarr":{"api_key":"x"}}`, `null`, `{}{}`)
}

func FuzzDecodeChecks(f *testing.F) {
	fuzzPart(f, settings.PartChecks, `{"quick_interval_minutes":15}`, `{"trigger_only":true}`, `{"quick_interval_minutes":1.5}`)
}

func FuzzDecodeFilters(f *testing.F) {
	fuzzPart(f, settings.PartFilters,
		`{"exclude_tags":{"Deband Required":["feed","FINDINGS"]},"ignore":[3,1,3]}`,
		`{"exclude_tags":{"x":[]}}`, `{"ignore":[0.5]}`, `{"arr_tags_include":["anime","anime"]}`)
}

func FuzzDecodeDisplay(f *testing.F) {
	fuzzPart(f, settings.PartDisplay, `{"columns":["title","arr","title"],"shortcuts_off":true}`, `{"columns":["x"]}`)
}

func FuzzDecodeIndexer(f *testing.F) {
	fuzzPart(f, settings.PartIndexer,
		`{"nyaa_torznab_url":"http://prowlarr:9696/1/api","expected_callers":[{"arr":"sonarr","route":"direct","key_id":2}]}`,
		`{"expected_callers":[{"arr":"radarr","route":"prowlarr","env_key":true,"recorded_at":5}]}`)
}

func FuzzDecodeSecurity(f *testing.F) {
	fuzzPart(f, settings.PartSecurity,
		`{"public_url":"https://seadex.example.com","session_idle_minutes":60,"session_absolute_minutes":1440}`,
		`{"oidc":{"enabled":true,"issuer":"https://id.example.com","client_id":"seadex"}}`)
}

func TestDecodePart(t *testing.T) {
	t.Run("an unknown field is refused", func(t *testing.T) {
		if _, err := settings.DecodePart(settings.PartConnections, []byte(`{"sonarr":{"api_key":"x"}}`)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("DecodePart = %v, want ErrInvalid", err)
		}
	})

	t.Run("a Security part turning password sign-in off is refused", func(t *testing.T) {
		if _, err := settings.DecodePart(settings.PartSecurity, []byte(`{"password_sign_in_off":true}`)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("DecodePart = %v, want ErrInvalid", err)
		}
	})

	t.Run("a second JSON value is refused", func(t *testing.T) {
		if _, err := settings.DecodePart(settings.PartChecks, []byte(`{"trigger_only":true} {}`)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("DecodePart = %v, want ErrInvalid", err)
		}
	})

	t.Run("an oversized body is refused", func(t *testing.T) {
		body := `{"columns":["` + strings.Repeat("a", 70<<10) + `"]}`
		if _, err := settings.DecodePart(settings.PartDisplay, []byte(body)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("DecodePart = %v, want ErrInvalid", err)
		}
	})

	t.Run("a valid body decodes to the normalized part", func(t *testing.T) {
		p, err := settings.DecodePart(settings.PartFilters, []byte(`{"ignore":[9,2,9]}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := p.(*settings.Filters).Ignore; !reflect.DeepEqual(got, []int{2, 9}) {
			t.Errorf("Ignore = %v, want [2 9]", got)
		}
	})

	t.Run("an unknown part is refused", func(t *testing.T) {
		if _, err := settings.DecodePart("alerting", []byte(`{}`)); !errors.Is(err, settings.ErrInvalid) {
			t.Errorf("DecodePart(alerting) = %v, want ErrInvalid", err)
		}
	})
}
