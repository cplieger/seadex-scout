package settings_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

const (
	sonarrKey = "sonarr-key-0123456789abcdef"
	radarrKey = "radarr-key-fedcba9876543210"
)

// save makes s, over the part never saved where s names no state.
func (f *fixture) save(t *testing.T, s *settings.Save) (settings.Saved, error) {
	t.Helper()
	if s.Against.Tag == "" {
		s.Against.Tag = store.Unsaved
	}
	var saved settings.Saved
	err := f.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		var err error
		saved, err = f.set.ApplySave(tx, s, t0)
		return err
	})
	return saved, err
}

func (f *fixture) mustSave(t *testing.T, s *settings.Save) settings.Saved {
	t.Helper()
	saved, err := f.save(t, s)
	if err != nil {
		t.Fatalf("ApplySave(%s): %v", s.Part.PartName(), err)
	}
	return saved
}

func (f *fixture) secrets(t *testing.T) map[settings.SecretName]settings.Secret {
	t.Helper()
	return read(t, f, (*settings.Tables).Secrets)
}

func set(pairs ...string) map[string]masked.Secret {
	out := map[string]masked.Secret{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i]] = masked.NewSecret(pairs[i+1])
	}
	return out
}

func conn(sonarrURL, radarrURL string) *settings.Connections {
	return &settings.Connections{
		Sonarr: settings.Arr{URL: sonarrURL, Enabled: sonarrURL != ""},
		Radarr: settings.Arr{URL: radarrURL, Enabled: radarrURL != ""},
	}
}

// over is a save over the state saved left.
func over(saved *settings.Saved) store.Against { return store.Against{Tag: saved.Stamp.Tag} }

func outcomes(saved settings.Saved) map[string]settings.SecretChange {
	out := map[string]settings.SecretChange{}
	for _, o := range saved.Secrets {
		out[o.Path] = o.Change
	}
	return out
}

func fieldPaths(err error) map[string]errcode.Code {
	ie, ok := errors.AsType[*settings.InvalidError](err)
	if !ok {
		return nil
	}
	out := map[string]errcode.Code{}
	for _, f := range ie.Fields {
		out[f.Path] = f.Code
	}
	return out
}

func TestSecretSaves(t *testing.T) {
	t.Run("a save writes each secret and a read opens it, with no byte of it in the answer's part", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustSave(t, &settings.Save{
			Part:    conn("http://sonarr:8989", "http://radarr:7878"),
			Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey, "radarr.api_key", radarrKey)},
		})
		if got := outcomes(saved); !maps.Equal(got, map[string]settings.SecretChange{"sonarr.api_key": "replaced", "radarr.api_key": "replaced"}) {
			t.Errorf("outcomes = %v, want both replaced", got)
		}
		got := f.secrets(t)
		if s := got[settings.SecretSonarrAPIKey]; s.State != settings.SecretSet || s.Value.Reveal() != sonarrKey {
			t.Errorf("sonarr = %v, want set to its key", s.State)
		}
		if s := got[settings.SecretRadarrAPIKey]; s.State != settings.SecretSet || s.Value.Reveal() != radarrKey {
			t.Errorf("radarr = %v, want set to its key", s.State)
		}
		if s := got[settings.SecretProwlarrKey]; s.State != settings.SecretNotSet {
			t.Errorf("prowlarr = %v, want not_set", s.State)
		}
	})

	t.Run("the indexer secrets are rows of their part", func(t *testing.T) {
		f := openSettings(t)
		f.mustSave(t, &settings.Save{
			Part:    &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"},
			Secrets: settings.SecretEdit{Set: set("prowlarr_key", "pk", "ab_passkey", "0123456789abcdef0123456789abcdef")},
		})
		got := f.secrets(t)
		if got[settings.SecretProwlarrKey].Value.Reveal() != "pk" || got[settings.SecretABPasskey].State != settings.SecretSet {
			t.Errorf("indexer secrets = %v, %v", got[settings.SecretProwlarrKey].State, got[settings.SecretABPasskey].State)
		}
	})

	t.Run("a save that omits a secret keeps it", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		saved := f.mustSave(t, &settings.Save{Part: &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, Against: over(&first)})
		if got := outcomes(saved); got["sonarr.api_key"] != settings.SecretKept || got["radarr.api_key"] != settings.SecretKept {
			t.Errorf("outcomes = %v, want both kept", got)
		}
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.Value.Reveal() != sonarrKey {
			t.Errorf("sonarr = %v after a save that omitted it, want kept", s.State)
		}
	})

	t.Run("a cleared secret reads not set", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		saved := f.mustSave(t, &settings.Save{
			Part: conn("http://sonarr:8989", ""), Against: over(&first),
			Secrets: settings.SecretEdit{Clear: []string{"sonarr.api_key"}},
		})
		if got := outcomes(saved); got["sonarr.api_key"] != settings.SecretCleared {
			t.Errorf("outcomes = %v, want sonarr cleared", got)
		}
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretNotSet || !s.Value.IsZero() {
			t.Errorf("sonarr = %v, want not_set", s.State)
		}
	})

	t.Run("a secret a restored backup holds no value of reads not set", func(t *testing.T) {
		f := openSettings(t)
		f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		if !read(t, f, (*settings.Tables).HasSealed) {
			t.Error("HasSealed = false with a stored secret")
		}
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			_, err := tx.Exec("update settings_secrets set sealed = null")
			return err
		})
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretNotSet {
			t.Errorf("sonarr = %v, want not_set", s.State)
		}
		if read(t, f, (*settings.Tables).HasSealed) {
			t.Error("HasSealed = true with no value left")
		}
	})

	t.Run("a save refuses what rule 7.2 refuses, naming each path, and writes nothing", func(t *testing.T) {
		f := openSettings(t)
		_, err := f.save(t, &settings.Save{Part: conn("ftp://sonarr", ""), Secrets: settings.SecretEdit{
			Set:   set("sonarr.api_key", "", "radarr.api_key", radarrKey, "prowlarr_key", "pk"),
			Clear: []string{"radarr.api_key", "prowlarr_key", "sonarr.url"},
		}})
		want := map[string]errcode.Code{
			"sonarr.url":     errcode.FieldMalformed,
			"sonarr.api_key": errcode.FieldRequired,
			"radarr.api_key": errcode.FieldDuplicate,
			"prowlarr_key":   errcode.FieldUnknown,
			"clear[1]":       errcode.FieldEnum,
			"clear[2]":       errcode.FieldEnum,
		}
		if got := fieldPaths(err); !maps.Equal(got, want) {
			t.Errorf("field errors = %v, want %v", got, want)
		}
		if strings.Contains(err.Error(), radarrKey) {
			t.Error("the refusal names a secret")
		}
		if s := f.secrets(t)[settings.SecretRadarrAPIKey]; s.State != settings.SecretNotSet {
			t.Errorf("a refused save wrote radarr's key: %v", s.State)
		}
	})

	t.Run("a value that would not be sent as entered is refused on its path and writes nothing", func(t *testing.T) {
		f := openSettings(t)
		for name, c := range map[string]struct {
			value string
			code  errcode.Code
		}{
			"a line ending":            {sonarrKey + "\n", errcode.FieldMalformed},
			"a space at the end":       {sonarrKey + " ", errcode.FieldMalformed},
			"a space at the start":     {" " + sonarrKey, errcode.FieldMalformed},
			"a control character":      {"key\x00" + sonarrKey, errcode.FieldMalformed},
			"bytes that are not UTF-8": {"key\xff", errcode.FieldMalformed},
			"over 4096 bytes":          {strings.Repeat("k", 4097), errcode.FieldRange},
		} {
			_, err := f.save(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", c.value)}})
			if got := fieldPaths(err); !maps.Equal(got, map[string]errcode.Code{"sonarr.api_key": c.code}) {
				t.Errorf("%s: field errors = %v, want sonarr.api_key %s", name, got, c.code)
			}
			if err != nil && strings.Contains(err.Error(), sonarrKey) {
				t.Errorf("%s: the refusal names the value", name)
			}
		}
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretNotSet {
			t.Errorf("a refused value was written: %v", s.State)
		}
		long := strings.Repeat("k", 4096)
		f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", long)}})
		if got := f.secrets(t); got[settings.SecretSonarrAPIKey].Value.Reveal() != long {
			t.Error("a key of 4096 bytes was not stored as entered")
		}
	})

	t.Run("an outbound key takes exactly the bytes arrapi takes", func(t *testing.T) {
		f := openSettings(t)
		var loaded store.Against
		for b := byte(0x20); b < 0x7f; b++ {
			key := "key" + string(b) + "key"
			_, apiErr := sonarr.New("http://sonarr:8989", masked.NewSecret(key))
			saved, err := f.save(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Against: loaded, Secrets: settings.SecretEdit{Set: set("sonarr.api_key", key)}})
			switch {
			case apiErr == nil && err != nil:
				t.Errorf("a key holding %q, which arrapi takes: Settings refuses it: %v", b, err)
			case apiErr == nil:
				loaded = over(&saved)
			case fieldPaths(err)["sonarr.api_key"] == "":
				t.Errorf("a key holding %q, which arrapi refuses: Settings answers %v, want a field refusal", b, err)
			}
		}
	})

	t.Run("a retarget seals the kept secret for its new URL", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		saved := f.mustSave(t, &settings.Save{Part: conn("http://elsewhere:8989", ""), Against: over(&first)})
		if got := outcomes(saved); got["sonarr.api_key"] != settings.SecretKept {
			t.Errorf("outcomes = %v, want sonarr kept", got)
		}
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretSet || s.Value.Reveal() != sonarrKey {
			t.Errorf("sonarr = %v after its URL moved, want set to its key", s.State)
		}
	})

	t.Run("a value under another key file reads unreadable, and its retarget is refused", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		f.keys = sealed.NewEphemeral()
		f.bind()
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretUnreadable || !s.Value.IsZero() {
			t.Fatalf("sonarr under another key file = %v, want unreadable", s.State)
		}
		_, err := f.save(t, &settings.Save{Part: conn("http://elsewhere:8989", ""), Against: over(&first)})
		if got := fieldPaths(err); !maps.Equal(got, map[string]errcode.Code{"sonarr.api_key": errcode.FieldRequired}) {
			t.Errorf("field errors = %v, want sonarr.api_key required", got)
		}
		saved := f.mustSave(t, &settings.Save{
			Part: conn("http://elsewhere:8989", ""), Against: over(&first),
			Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)},
		})
		if got := outcomes(saved); got["sonarr.api_key"] != settings.SecretReplaced {
			t.Errorf("outcomes = %v, want sonarr replaced", got)
		}
	})

	t.Run("the saved line names a secret's change and never its value", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		rec := capture.Default(t)
		f.mustSave(t, &settings.Save{
			Part: conn("http://sonarr:8989", ""), Against: over(&first),
			Secrets: settings.SecretEdit{Set: set("radarr.api_key", radarrKey), Clear: []string{"sonarr.api_key"}},
		})
		wantSaved(t, rec, map[string]string{
			"part": "connections", "version": "2", "changed.radarr.api_key": "replaced", "changed.sonarr.api_key": "cleared",
		})
	})

	t.Run("the saved line leaves out a URL rendering that holds a value the same save sets", func(t *testing.T) {
		f := openSettings(t)
		rec := capture.Default(t)
		f.mustSave(t, &settings.Save{
			Part:    conn("http://0123456789abcdef.lan:8989", ""),
			Secrets: settings.SecretEdit{Set: set("sonarr.api_key", "0123456789abcdef")},
		})
		wantSaved(t, rec, map[string]string{
			"part": "connections", "version": "1", "changed.sonarr.url": logattr.NotShown, "changed.sonarr.enabled": "true",
			"changed.sonarr.api_key": "replaced",
		})
	})

	t.Run("the saved line leaves out a URL rendering that holds a held secret", func(t *testing.T) {
		f := openSettings(t)
		f.holds = func(s string) bool { return strings.Contains(s, "0123456789abcdef") }
		rec := capture.Default(t)
		f.mustApply(t, conn("http://0123456789abcdef.lan:8989", ""), 0, t0)
		wantSaved(t, rec, map[string]string{
			"part": "connections", "version": "1", "changed.sonarr.url": logattr.NotShown, "changed.sonarr.enabled": "true",
		})
	})

	t.Run("the saved line leaves out a text that holds a held secret", func(t *testing.T) {
		const held = `sentinel-<0123456789"abcdef`
		f := openSettings(t)
		f.holds = func(s string) bool { return strings.Contains(s, held) }
		rec := capture.Default(t)
		f.mustApply(t, &settings.Filters{ArrTagsInclude: []string{strings.Repeat("a", 500), held}, ArrTagsExclude: []string{"kids"}}, 0, t0)
		wantSaved(t, rec, map[string]string{
			"part": "filters", "version": "1", "changed.arr_tags_include": logattr.NotShown, "changed.arr_tags_exclude": `["kids"]`,
		})
	})
}

// TestSecretsBesideAnUnreadablePart: a part whose row cannot be read costs
// its own secrets, and the error names it; the others open.
func TestSecretsBesideAnUnreadablePart(t *testing.T) {
	f := openSettings(t)
	f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
	f.mustSave(t, &settings.Save{Part: &settings.Indexer{}, Secrets: settings.SecretEdit{Set: set("ab_passkey", "made-up-passkey")}})
	if err := f.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		_, err := tx.Exec("update settings set body = '{' where part = 'indexer'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var got map[settings.SecretName]settings.Secret
	err := f.st.View(t.Context(), func(r *store.ReadTx) (err error) {
		got, err = f.set.Secrets(r)
		return err
	})
	if err == nil {
		t.Error("the read answers no error for the unreadable part")
	}
	if s := got[settings.SecretSonarrAPIKey]; s.State != settings.SecretSet || s.Value.Reveal() != sonarrKey {
		t.Errorf("the Sonarr key = %q, want set to its key", s.State)
	}
	if s := got[settings.SecretABPasskey]; s.State != settings.SecretUnreadable || !s.Value.IsZero() {
		t.Errorf("the passkey = %q, want unreadable", s.State)
	}
}
