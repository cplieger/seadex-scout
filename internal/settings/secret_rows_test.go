package settings_test

import (
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

const (
	sonarrKey = "sonarr-key-0123456789abcdef"
	radarrKey = "radarr-key-fedcba9876543210"
)

func (f *fixture) save(t *testing.T, s *settings.Save) (settings.Saved, error) {
	t.Helper()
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

func outcomes(saved settings.Saved) map[string]settings.SecretChange {
	out := map[string]settings.SecretChange{}
	for _, o := range saved.Secrets {
		out[o.Path] = o.Change
	}
	return out
}

func fieldPaths(err error) map[string]string {
	ie, ok := errors.AsType[*settings.InvalidError](err)
	if !ok {
		return nil
	}
	out := map[string]string{}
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

	t.Run("the indexer and security secrets are rows of their parts", func(t *testing.T) {
		f := openSettings(t)
		f.mustSave(t, &settings.Save{
			Part:    &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"},
			Secrets: settings.SecretEdit{Set: set("prowlarr_key", "pk", "ab_passkey", "0123456789abcdef0123456789abcdef")},
		})
		got := f.secrets(t)
		if got[settings.SecretProwlarrKey].Value.Reveal() != "pk" || got[settings.SecretABPasskey].State != settings.SecretSet {
			t.Errorf("indexer secrets = %v, %v", got[settings.SecretProwlarrKey].State, got[settings.SecretABPasskey].State)
		}
		if _, ok := got[settings.SecretFeedKey]; ok {
			t.Error("the feed key reads as a stored secret; it is read from the environment alone")
		}
	})

	t.Run("a save that omits a secret keeps it", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		saved := f.mustSave(t, &settings.Save{Part: &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, Loaded: first.Version})
		if got := outcomes(saved); got["sonarr.api_key"] != settings.SecretKept || got["radarr.api_key"] != settings.SecretKept {
			t.Errorf("outcomes = %v, want both kept", got)
		}
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.Value.Reveal() != sonarrKey {
			t.Errorf("sonarr = %v after a save that omitted it, want kept", s.State)
		}
	})

	t.Run("a cleared secret reads not set and its path stays written", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		saved := f.mustSave(t, &settings.Save{
			Part: conn("http://sonarr:8989", ""), Loaded: first.Version,
			Secrets: settings.SecretEdit{Clear: []string{"sonarr.api_key"}},
		})
		if got := outcomes(saved); got["sonarr.api_key"] != settings.SecretCleared {
			t.Errorf("outcomes = %v, want sonarr cleared", got)
		}
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretNotSet || !s.Value.IsZero() {
			t.Errorf("sonarr = %v, want not_set", s.State)
		}
		rec := capture.Default(t)
		f.seed(t, map[settings.SecretName]string{settings.SecretSonarrAPIKey: "from-env"})
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretNotSet {
			t.Errorf("a start seeded a cleared secret: %v", s.State)
		}
		if n := count(rec, "a secret's variable is set, but Settings holds the secret and the variable is not read; change the secret in Settings"); n != 1 {
			t.Errorf("%d WARN lines for the cleared secret's variable, want 1", n)
		}
	})

	t.Run("a save refuses what rule 7.2 refuses, naming each path, and writes nothing", func(t *testing.T) {
		f := openSettings(t)
		_, err := f.save(t, &settings.Save{Part: conn("ftp://sonarr", ""), Secrets: settings.SecretEdit{
			Set:   set("sonarr.api_key", "", "radarr.api_key", radarrKey, "prowlarr_key", "pk"),
			Clear: []string{"radarr.api_key", "oidc.client_secret", "sonarr.url"},
		}})
		want := map[string]string{
			"sonarr.url":     settings.CodeInvalidURL,
			"sonarr.api_key": settings.CodeRequired,
			"radarr.api_key": settings.CodeDuplicate,
			"prowlarr_key":   settings.CodeUnknown,
			"clear[1]":       settings.CodeUnknown,
			"clear[2]":       settings.CodeUnknown,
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
		for name, c := range map[string]struct{ value, code string }{
			"a line ending":            {sonarrKey + "\n", settings.CodeMalformed},
			"a space at the end":       {sonarrKey + " ", settings.CodeMalformed},
			"a space at the start":     {" " + sonarrKey, settings.CodeMalformed},
			"a control character":      {"key\x00" + sonarrKey, settings.CodeMalformed},
			"bytes that are not UTF-8": {"key\xff", settings.CodeMalformed},
			"over 4096 bytes":          {strings.Repeat("k", 4097), settings.CodeTooLong},
		} {
			_, err := f.save(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", c.value)}})
			if got := fieldPaths(err); !maps.Equal(got, map[string]string{"sonarr.api_key": c.code}) {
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
		f.mustSave(t, &settings.Save{Part: settings.Default(settings.PartSecurity), Secrets: settings.SecretEdit{Set: set("oidc.client_secret", "a secret with inner spaces")}})
		if got := f.secrets(t); got[settings.SecretOIDCClientSecret].Value.Reveal() != "a secret with inner spaces" {
			t.Error("a client secret with inner spaces was not stored as entered")
		}
	})

	t.Run("an outbound key takes exactly the bytes arrapi takes", func(t *testing.T) {
		f := openSettings(t)
		var loaded uint64
		for b := byte(0x20); b < 0x7f; b++ {
			key := "key" + string(b) + "key"
			_, apiErr := sonarr.New("http://sonarr:8989", masked.NewSecret(key))
			saved, err := f.save(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Loaded: loaded, Secrets: settings.SecretEdit{Set: set("sonarr.api_key", key)}})
			switch {
			case apiErr == nil && err != nil:
				t.Errorf("a key holding %q, which arrapi takes: Settings refuses it: %v", b, err)
			case apiErr == nil:
				loaded = saved.Version
			case fieldPaths(err)["sonarr.api_key"] == "":
				t.Errorf("a key holding %q, which arrapi refuses: Settings answers %v, want a field refusal", b, err)
			}
		}
	})

	t.Run("a retarget seals the kept secret for its new URL", func(t *testing.T) {
		f := openSettings(t)
		first := f.mustSave(t, &settings.Save{Part: conn("http://sonarr:8989", ""), Secrets: settings.SecretEdit{Set: set("sonarr.api_key", sonarrKey)}})
		saved := f.mustSave(t, &settings.Save{Part: conn("http://elsewhere:8989", ""), Loaded: first.Version})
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
		_, err := f.save(t, &settings.Save{Part: conn("http://elsewhere:8989", ""), Loaded: first.Version})
		if got := fieldPaths(err); !maps.Equal(got, map[string]string{"sonarr.api_key": settings.CodeInvalid}) {
			t.Errorf("field errors = %v, want sonarr.api_key invalid", got)
		}
		saved := f.mustSave(t, &settings.Save{
			Part: conn("http://elsewhere:8989", ""), Loaded: first.Version,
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
			Part: conn("http://sonarr:8989", ""), Loaded: first.Version,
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
}

// seed runs SeedSecrets with env as the variables, each from its plain
// variable.
func (f *fixture) seed(t *testing.T, env map[settings.SecretName]string) {
	t.Helper()
	f.seedFrom(t, func(name settings.SecretName) (string, envx.SecretSource, error) {
		v, ok := env[name]
		if !ok {
			return "", envx.SecretSourceNone, nil
		}
		return v, envx.SecretSourceEnv, nil
	})
}

// readVars are seeding variables read through a func: a variable is set
// when it reads a value or fails to read.
type readVars func(settings.SecretName) (string, envx.SecretSource, error)

func (r readVars) Set(name settings.SecretName) bool {
	v, _, err := r(name)
	return v != "" || err != nil
}

func (r readVars) Read(name settings.SecretName) (string, envx.SecretSource, error) { return r(name) }

// unreadVars are set for each name they hold, whose read fails, as a _FILE
// variable whose mount is gone does.
type unreadVars map[settings.SecretName]bool

func (u unreadVars) Set(name settings.SecretName) bool { return u[name] }

func (u unreadVars) Read(name settings.SecretName) (string, envx.SecretSource, error) {
	if u[name] {
		return "", envx.SecretSourceFile, errors.New("open /run/secrets/key: no such file or directory")
	}
	return "", envx.SecretSourceNone, nil
}

func (f *fixture) seedFrom(t *testing.T, read readVars) {
	t.Helper()
	f.seedVars(t, read)
}

func (f *fixture) seedVars(t *testing.T, vars settings.SecretVars) {
	t.Helper()
	err := f.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
		return f.set.SeedSecrets(tx, vars, t0)
	})
	if err != nil {
		t.Fatalf("SeedSecrets: %v", err)
	}
}

func count(rec *capture.Recorder, msg string) int {
	n := 0
	for _, r := range rec.Records() {
		if r.Message == msg {
			n++
		}
	}
	return n
}

func TestSeedSecrets(t *testing.T) {
	const seededLine = "secrets seeded into Settings from the environment"
	const notReadLine = "a secret's variable is set, but Settings holds the secret and the variable is not read; change the secret in Settings"

	t.Run("a first start seeds each set variable once, naming each with its variable", func(t *testing.T) {
		f := openSettings(t)
		rec := capture.Default(t)
		f.seedFrom(t, func(name settings.SecretName) (string, envx.SecretSource, error) {
			switch name {
			case settings.SecretSonarrAPIKey:
				return sonarrKey, envx.SecretSourceEnv, nil
			case settings.SecretOIDCClientSecret:
				return "client-secret", envx.SecretSourceFile, nil
			default:
			}
			return "", envx.SecretSourceNone, nil
		})
		got := f.secrets(t)
		if got[settings.SecretSonarrAPIKey].Value.Reveal() != sonarrKey || got[settings.SecretOIDCClientSecret].Value.Reveal() != "client-secret" {
			t.Errorf("seeded secrets = %v, %v", got[settings.SecretSonarrAPIKey].State, got[settings.SecretOIDCClientSecret].State)
		}
		if got[settings.SecretRadarrAPIKey].State != settings.SecretNotSet {
			t.Errorf("radarr = %v with its variable unset, want not_set", got[settings.SecretRadarrAPIKey].State)
		}
		var line map[string]string
		for _, r := range rec.Records() {
			if r.Message == seededLine && r.Level == slog.LevelInfo {
				line = map[string]string{}
				r.Attrs(func(a slog.Attr) bool {
					flatten(line, "", a)
					return true
				})
			}
		}
		want := map[string]string{
			"seeded.connections.sonarr.api_key": "SONARR_API_KEY", "seeded.security.oidc.client_secret": "SEADEX_SCOUT_OIDC_CLIENT_SECRET_FILE",
		}
		if !maps.Equal(line, want) {
			t.Errorf("seed line = %v, want %v", line, want)
		}
		for _, r := range rec.Records() {
			var text strings.Builder
			r.Attrs(func(a slog.Attr) bool { text.WriteString(a.Value.String()); return true })
			if strings.Contains(text.String(), sonarrKey) || strings.Contains(r.Message, sonarrKey) {
				t.Errorf("line %q carries the seeded key", r.Message)
			}
		}
	})

	t.Run("a later start keeps the stored secret and warns once per variable still set", func(t *testing.T) {
		f := openSettings(t)
		f.seed(t, map[settings.SecretName]string{settings.SecretSonarrAPIKey: sonarrKey})
		rec := capture.Default(t)
		f.seed(t, map[settings.SecretName]string{settings.SecretSonarrAPIKey: "other", settings.SecretRadarrAPIKey: radarrKey})
		got := f.secrets(t)
		if got[settings.SecretSonarrAPIKey].Value.Reveal() != sonarrKey {
			t.Error("a second start replaced the stored sonarr key with its variable")
		}
		if got[settings.SecretRadarrAPIKey].Value.Reveal() != radarrKey {
			t.Error("a second start did not seed radarr, whose row was never written")
		}
		if n := count(rec, notReadLine); n != 1 {
			t.Errorf("%d WARN lines, want 1 for SONARR_API_KEY", n)
		}
	})

	t.Run("a variable that cannot be read is named and seeds nothing", func(t *testing.T) {
		f := openSettings(t)
		rec := capture.Default(t)
		f.seedFrom(t, func(name settings.SecretName) (string, envx.SecretSource, error) {
			if name == settings.SecretProwlarrKey {
				return "", envx.SecretSourceNone, errors.New("SEADEX_SCOUT_PROWLARR_KEY_FILE: permission denied")
			}
			return "", envx.SecretSourceNone, nil
		})
		if n := count(rec, "a secret's variable could not be read; the secret is not seeded"); n != 1 {
			t.Errorf("%d ERROR lines, want 1", n)
		}
		if n := count(rec, seededLine); n != 0 {
			t.Errorf("%d seed lines with nothing seeded, want 0", n)
		}
		meta := read(t, f, func(s *settings.Tables, r *bolttable.ReadTx) (settings.Meta, error) {
			return s.Meta(r, settings.PartIndexer)
		})
		if meta.Version != 0 {
			t.Errorf("the Indexer part's version = %d after a seed that wrote nothing, want 0", meta.Version)
		}
	})

	t.Run("a written secret's set variable is warned of and never read", func(t *testing.T) {
		f := openSettings(t)
		f.seed(t, map[settings.SecretName]string{settings.SecretSonarrAPIKey: sonarrKey})
		rec := capture.Default(t)
		f.seedVars(t, unreadVars{settings.SecretSonarrAPIKey: true})
		if n := count(rec, notReadLine); n != 1 {
			t.Errorf("%d WARN lines, want 1 for SONARR_API_KEY", n)
		}
		if n := count(rec, "a secret's variable could not be read; the secret is not seeded"); n != 0 {
			t.Errorf("%d ERROR lines for a variable Settings no longer reads, want 0", n)
		}
	})

	t.Run("a variable whose value a save would refuse seeds nothing and is named", func(t *testing.T) {
		f := openSettings(t)
		rec := capture.Default(t)
		f.seed(t, map[settings.SecretName]string{settings.SecretSonarrAPIKey: sonarrKey + " "})
		if s := f.secrets(t)[settings.SecretSonarrAPIKey]; s.State != settings.SecretNotSet {
			t.Errorf("sonarr = %v, want not seeded", s.State)
		}
		if n := count(rec, "a secret's variable holds a value Settings refuses; the secret is not seeded"); n != 1 {
			t.Errorf("%d ERROR lines, want 1", n)
		}
	})

	t.Run("a value set in a _FILE variable by mistake never reaches the log", func(t *testing.T) {
		const inline = "inline-sonarr-key-7c1e0f"
		const unread = "a secret's variable could not be read; the secret is not seeded"
		for _, name := range settings.SecretNames() {
			t.Setenv(string(name), "")
			t.Setenv(string(name)+"_FILE", "")
		}
		t.Setenv("SONARR_API_KEY_FILE", inline)
		f := openSettings(t)
		rec := capture.Default(t)
		f.seedVars(t, settings.EnvVars{})
		if n := rec.CountLevel(slog.LevelError, unread); n != 1 {
			t.Errorf("%d ERROR lines, want 1", n)
		}
		if v, _ := rec.AttrValue(unread, "variable"); v != "SONARR_API_KEY" {
			t.Errorf("the line names variable %q, want SONARR_API_KEY", v)
		}
		for _, r := range rec.Records() {
			var text strings.Builder
			text.WriteString(r.Message)
			r.Attrs(func(a slog.Attr) bool { text.WriteString(" " + a.Value.String()); return true })
			if strings.Contains(text.String(), inline) {
				t.Errorf("the line %q quotes the _FILE variable's value", text.String())
			}
		}
	})

	t.Run("a seed with no key file writes nothing and says so", func(t *testing.T) {
		f := openSettings(t)
		f.keys = nil
		f.bind()
		rec := capture.Default(t)
		f.seed(t, map[settings.SecretName]string{settings.SecretSonarrAPIKey: sonarrKey})
		if n := count(rec, "a secret's variable could not be sealed into Settings; the secret is not seeded"); n != 1 {
			t.Errorf("%d ERROR lines, want 1", n)
		}
		if got := slices.Collect(maps.Values(f.secrets(t))); slices.ContainsFunc(got, func(s settings.Secret) bool { return s.State != settings.SecretNotSet }) {
			t.Error("a seed with no key file stored a secret")
		}
	})
}
