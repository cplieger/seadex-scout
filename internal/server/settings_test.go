package server

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// keySentinel stands for an API key's value; the read never has one to
// answer, so its absence from every part proves only states cross.
const keySentinel = "test-key-sentinel"

func (f *readsFixture) part(t *testing.T, name string) (wire.Settings, *http.Header) {
	t.Helper()
	var s wire.Settings
	w := f.get(t, "/api/settings/"+name, &s)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/settings/%s = %d %s", name, w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), keySentinel) {
		t.Errorf("part %s carries a secret's value: %s", name, w.Body)
	}
	h := w.Header()
	return s, &h
}

// heldOf answers secrets as the app holds them, each value set in the
// Redactor too.
func heldOf(secrets map[settings.SecretName]settings.Secret) func() Held {
	var values []string
	for _, s := range secrets {
		if !s.Value.IsZero() {
			values = append(values, s.Value.Reveal())
		}
	}
	return func() Held { return Held{Secrets: secrets, Redactor: arrtext.New(values...)} }
}

// saveKey saves p with name's secret set, and leaves what the app holds of it
// behind, as a read between the save and its commit's hooks finds it.
func (f *readsFixture) saveKey(t *testing.T, p settings.Part, name settings.SecretName) {
	t.Helper()
	_, path, _ := settings.SecretField(name)
	f.write(t, func(tx *store.Tx) error {
		m, err := f.rd.Settings.Meta(tx.Read(), p.PartName())
		if err != nil {
			return err
		}
		_, err = f.rd.Settings.ApplySave(tx, &settings.Save{Part: p, Against: store.Against{Tag: m.Stamp.Tag}, Secrets: settings.SecretEdit{Set: map[string]masked.Secret{path: masked.NewSecret(keySentinel)}}}, readsT0)
		return err
	})
}

func TestSettingsRead(t *testing.T) {
	f := newReadsFixture(t)
	f.saveKey(t, &settings.Indexer{}, settings.SecretABPasskey)
	f.rd.Settings.BindKeys(sealed.NewEphemeral())
	f.saveKey(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, settings.SecretSonarrAPIKey)
	f.write(t, func(tx *store.Tx) error {
		filters := &settings.Filters{ExcludeTags: map[string][]string{"dub": {"feed"}}, Ignore: []int{9}}
		_, err := f.rd.Settings.Apply(tx, filters, 0, readsT0)
		return err
	})
	t.Run("every part answers with no-store", func(t *testing.T) {
		for _, name := range settings.Parts() {
			s, h := f.part(t, string(name))
			if cc := h.Get("Cache-Control"); cc != "no-store" {
				t.Errorf("%s: Cache-Control = %q, want no-store", name, cc)
			}
			if s.Part != string(name) {
				t.Errorf("part = %q, want %q", s.Part, name)
			}
		}
	})
	t.Run("a saved part's version and time, its secrets as states by path", func(t *testing.T) {
		s, _ := f.part(t, "connections")
		if s.Version != 1 || s.SavedAt == nil || !s.SavedAt.Equal(readsT0) || s.Connections == nil {
			t.Fatalf("connections = %+v", s)
		}
		if got := s.Connections.Sonarr; got.URL != "http://sonarr:8989" || !got.Enabled {
			t.Errorf("sonarr = %+v", got)
		}
		want := map[string]wire.SecretEntry{"sonarr.api_key": {State: wire.SecretSet}, "radarr.api_key": {State: wire.SecretNotSet}}
		if !maps.Equal(s.Secrets, want) {
			t.Errorf("secrets = %v, want %v", s.Secrets, want)
		}
	})
	t.Run("a part at its defaults has version 0 and no saved time", func(t *testing.T) {
		if s, _ := f.part(t, "checks"); s.Version != 0 || s.SavedAt != nil || s.Checks == nil {
			t.Fatalf("checks = %+v", s)
		}
	})
	t.Run("a secret another key file sealed reads unreadable", func(t *testing.T) {
		s, _ := f.part(t, "indexer")
		want := map[string]wire.SecretEntry{"prowlarr_key": {State: wire.SecretNotSet}, "ab_passkey": {State: wire.SecretUnreadable}}
		if !maps.Equal(s.Secrets, want) {
			t.Errorf("secrets = %v, want %v", s.Secrets, want)
		}
	})
	t.Run("the filters part, with no secrets object", func(t *testing.T) {
		s, _ := f.part(t, "filters")
		if s.Filters == nil || !slices.Equal(s.Filters.ExcludeTags["dub"], []string{"feed"}) || !slices.Equal(s.Filters.Ignore, []wire.SafeInt{9}) {
			t.Errorf("filters = %+v", s.Filters)
		}
		if s.Secrets != nil {
			t.Errorf("filters secrets = %v, want none", s.Secrets)
		}
	})
	t.Run("a key its gate turned off still reads set: the verdict is health's", func(t *testing.T) {
		g := newReadsFixture(t)
		g.saveKey(t, &settings.Connections{}, settings.SecretSonarrAPIKey)
		g.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			string(settings.SecretSonarrAPIKey): {Code: callgate.StateCredentialDisabled, At: readsT0, Upstream: "arr:sonarr"},
		}})
		s, _ := g.part(t, "connections")
		if got := s.Secrets["sonarr.api_key"]; got != (wire.SecretEntry{State: wire.SecretSet}) {
			t.Errorf("sonarr key = %+v, want set", got)
		}
	})
	t.Run("no part by that name", func(t *testing.T) {
		w := f.get(t, "/api/settings/accounts", nil)
		if w.Code != http.StatusNotFound || decodeEnvelope(t, w.Body).Code != wire.CodeNotFound {
			t.Errorf("= %d %s, want 404 not_found", w.Code, w.Body)
		}
	})
}
