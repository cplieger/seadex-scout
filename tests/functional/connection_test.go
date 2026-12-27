//go:build functional

package functional

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const radarrKey = "radarr-test-key"

// TestConnectionTestOverHTTP runs a connection test of each arr against the
// built binary at its public URL: Sonarr's detection passes and its series
// list fails, which keeps the version beside the list's failure; Radarr
// refuses the key, which names the key and runs no list.
func TestConnectionTestOverHTTP(t *testing.T) {
	u := startUpstream(t)
	site := startAuthSiteOver(t, u, mfaIdP(t), "SONARR_API_KEY="+sonarrKey, "RADARR_API_KEY="+radarrKey)
	owner := site.setUp(t)
	public := strings.TrimPrefix(site.public, "https://")
	owner.savePart(t, public, "connections", wire.ConnectionsSave{
		Sonarr: wire.ArrConnectionSave{URL: u.Sonarr.URL(), Enabled: true},
		Radarr: wire.ArrConnectionSave{URL: u.Radarr.URL(), Enabled: true},
	})
	test := func(t *testing.T, arr string) wire.ConnectionCheck {
		t.Helper()
		resp, body := owner.product(t, http.MethodPost, "/api/v1/settings/connections/"+arr+"/test", []byte(`{}`))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST the %s test = %d %s, want 200", arr, resp.StatusCode, body)
		}
		return decodeAs[wire.ConnectionCheck](t, "the "+arr+" test", body)
	}

	t.Run("a passed detection keeps its version beside the list's failure", func(t *testing.T) {
		if err := u.Sonarr.Set(fakeup.SonarrState{APIKey: sonarrKey, Status: http.StatusInternalServerError}); err != nil {
			t.Fatal(err)
		}
		defer u.serveLibrary(t)
		got := test(t, "sonarr")
		if got.Outcome != wire.ConnectionConnected || got.Version == "" || got.API != wire.ArrAPIv3 || got.Items != nil ||
			got.ListFailure == nil || got.ListFailure.Code != wire.ArrStatus || got.ListFailure.Status != http.StatusInternalServerError {
			t.Errorf("the Sonarr test = %+v (list %+v), want connected with its version and the list's arr_status 500", got, got.ListFailure)
		}
	})
	t.Run("a refused key names the key and runs no list", func(t *testing.T) {
		if err := u.Radarr.Set(fakeup.RadarrState{APIKey: "another-key"}); err != nil {
			t.Fatal(err)
		}
		got := test(t, "radarr")
		if got.Outcome != wire.ConnectionFailed || got.Reason != wire.ConnectionKey || got.Failure == nil ||
			got.Failure.Code != wire.ArrUnauthorized || got.Failure.Status != http.StatusUnauthorized || got.Items != nil || got.Version != "" {
			t.Errorf("the Radarr test = %+v (failure %+v), want failed on the key with 401 and no list", got, got.Failure)
		}
	})
}
