package settings_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/envx"
	"github.com/cplieger/seadex-scout/internal/settings"
)

func TestSecretNames(t *testing.T) {
	t.Run("the fixed names are the five outbound secrets and the feed key", func(t *testing.T) {
		want := []settings.SecretName{
			"SONARR_API_KEY", "RADARR_API_KEY", "SEADEX_SCOUT_PROWLARR_KEY",
			"SEADEX_SCOUT_AB_PASSKEY", "SEADEX_SCOUT_OIDC_CLIENT_SECRET", "SEADEX_SCOUT_FEED_KEY",
		}
		if got := settings.SecretNames(); !slices.Equal(got, want) {
			t.Errorf("SecretWithSourceNames() = %v, want %v", got, want)
		}
	})

	t.Run("each fixed name parses", func(t *testing.T) {
		for _, n := range settings.SecretNames() {
			if got, err := settings.ParseSecretName(string(n)); err != nil || got != n {
				t.Errorf("ParseSecretName(%s) = %s, %v", n, got, err)
			}
		}
	})

	t.Run("each fixed name has the part and field that answer its state", func(t *testing.T) {
		for _, n := range settings.SecretNames() {
			part, field, ok := settings.SecretField(n)
			if _, known := settings.ParsePart(string(part)); !ok || !known || field == "" {
				t.Errorf("SecretWithSourceField(%s) = %q, %q, %v", n, part, field, ok)
			}
		}
		if _, _, ok := settings.SecretField("MY_SONARR_KEY"); ok {
			t.Error("SecretField(MY_SONARR_KEY) is ok, want no field")
		}
	})

	t.Run("a secret named by another variable is refused", func(t *testing.T) {
		for _, name := range []string{"MY_SONARR_KEY", "sonarr_api_key", "SEADEX_SCOUT_ALERTMANAGER_TOKEN", "SONARR_API_KEY_FILE", ""} {
			if _, err := settings.ParseSecretName(name); !errors.Is(err, settings.ErrUnknownSecret) {
				t.Errorf("ParseSecretName(%q) = %v, want ErrUnknownSecret", name, err)
			}
		}
	})
}

func TestSecretWithSource(t *testing.T) {
	t.Run("the variable is read", func(t *testing.T) {
		t.Setenv("SONARR_API_KEY", "test-key")
		t.Setenv("SONARR_API_KEY_FILE", "")
		if v, _, err := settings.SecretWithSource(settings.SecretSonarrAPIKey); err != nil || v != "test-key" {
			t.Errorf("SecretWithSource = %q, %v, want test-key", v, err)
		}
	})

	t.Run("the _FILE form wins and loses one trailing newline", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "radarr")
		if err := os.WriteFile(path, []byte("file-key\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("RADARR_API_KEY", "env-key")
		t.Setenv("RADARR_API_KEY_FILE", path)
		if v, _, err := settings.SecretWithSource(settings.SecretRadarrAPIKey); err != nil || v != "file-key" {
			t.Errorf("SecretWithSource = %q, %v, want file-key", v, err)
		}
	})

	t.Run("an unset secret is empty with no error", func(t *testing.T) {
		t.Setenv("SEADEX_SCOUT_AB_PASSKEY", "")
		t.Setenv("SEADEX_SCOUT_AB_PASSKEY_FILE", "")
		if v, _, err := settings.SecretWithSource(settings.SecretABPasskey); err != nil || v != "" {
			t.Errorf("SecretWithSource = %q, %v, want empty", v, err)
		}
	})

	t.Run("an unreadable _FILE is an error naming the variable", func(t *testing.T) {
		t.Setenv("SEADEX_SCOUT_PROWLARR_KEY_FILE", filepath.Join(t.TempDir(), "absent"))
		_, _, err := settings.SecretWithSource(settings.SecretProwlarrKey)
		if err == nil || !strings.Contains(err.Error(), "SEADEX_SCOUT_PROWLARR_KEY") {
			t.Errorf("SecretWithSource = %v, want an error naming the variable", err)
		}
	})

	t.Run("the source names the channel that supplied the value", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "radarr")
		if err := os.WriteFile(path, []byte("file-key\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SONARR_API_KEY", "env-key")
		t.Setenv("SONARR_API_KEY_FILE", "")
		t.Setenv("RADARR_API_KEY", "env-key")
		t.Setenv("RADARR_API_KEY_FILE", path)
		t.Setenv("SEADEX_SCOUT_AB_PASSKEY", "")
		t.Setenv("SEADEX_SCOUT_AB_PASSKEY_FILE", "")
		for _, c := range []struct {
			name settings.SecretName
			src  envx.SecretSource
		}{
			{settings.SecretSonarrAPIKey, envx.SecretSourceEnv},
			{settings.SecretRadarrAPIKey, envx.SecretSourceFile},
			{settings.SecretABPasskey, envx.SecretSourceNone},
		} {
			if _, src, err := settings.SecretWithSource(c.name); err != nil || src != c.src {
				t.Errorf("SecretWithSourceWithSource(%s) source = %q, %v, want %q", c.name, src, err, c.src)
			}
		}
	})

	t.Run("a name outside the fixed set is refused", func(t *testing.T) {
		t.Setenv("OTHER_KEY", "x")
		if _, _, err := settings.SecretWithSource("OTHER_KEY"); !errors.Is(err, settings.ErrUnknownSecret) {
			t.Errorf("SecretWithSource(OTHER_KEY) = %v, want ErrUnknownSecret", err)
		}
	})
}
