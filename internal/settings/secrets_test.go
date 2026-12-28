package settings_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/settings"
)

func TestSecretNames(t *testing.T) {
	t.Run("the fixed names", func(t *testing.T) {
		want := []settings.SecretName{
			"sonarr_api_key", "radarr_api_key", "prowlarr_key", "ab_passkey", "oidc_client_secret",
		}
		if got := settings.SecretNames(); !slices.Equal(got, want) {
			t.Errorf("SecretNames() = %v, want %v", got, want)
		}
	})

	t.Run("each fixed name has the part and field that answer its state", func(t *testing.T) {
		for _, n := range settings.SecretNames() {
			part, field, ok := settings.SecretField(n)
			if _, known := settings.ParsePart(string(part)); !ok || !known || field == "" {
				t.Errorf("SecretField(%s) = %q, %q, %v", n, part, field, ok)
			}
		}
		if _, _, ok := settings.SecretField("MY_SONARR_KEY"); ok {
			t.Error("SecretField(MY_SONARR_KEY) is ok, want no field")
		}
	})
}
