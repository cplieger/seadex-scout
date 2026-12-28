//go:build functional || seadex_scout_e2e

package fakeup_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/fakeup"
)

// prowlarrCaps sets state on the Prowlarr fake, then reads its indexer 1
// capabilities in one attempt with the X-Api-Key header set to test-key.
func prowlarrCaps(t *testing.T, f *fakeup.Fakes, state fakeup.ProwlarrState) ([]byte, error) {
	t.Helper()
	if err := f.Prowlarr.Set(state); err != nil {
		t.Fatal(err)
	}
	return httpclient.GetBytes(t.Context(), &http.Client{Timeout: 10 * time.Second}, f.Prowlarr.URL()+"/1/api?t=caps",
		httpclient.WithMaxAttempts(1),
		httpclient.WithHeaders(func(r *http.Request) { r.Header.Set("X-Api-Key", "test-key") }))
}

// TestProwlarrServesTorznab reads the Prowlarr fake's indexer 1 caps with the
// X-Api-Key header and checks its 401 and failure-status answers.
func TestProwlarrServesTorznab(t *testing.T) {
	f := start(t)
	t.Run("caps with the key", func(t *testing.T) {
		body, err := prowlarrCaps(t, f, fakeup.ProwlarrState{APIKey: "test-key"})
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			XMLName xml.Name
		}
		if err := xml.NewDecoder(bytes.NewReader(body)).Decode(&doc); err != nil || doc.XMLName.Local != "caps" {
			t.Errorf("caps = %q, %v; want a capabilities document", body, err)
		}
	})
	for _, c := range []struct {
		name  string
		state fakeup.ProwlarrState
		want  int
	}{
		{"another key is refused", fakeup.ProwlarrState{APIKey: "other-key"}, http.StatusUnauthorized},
		{"a failure status", fakeup.ProwlarrState{Status: http.StatusServiceUnavailable}, http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := prowlarrCaps(t, f, c.state)
			if se, ok := errors.AsType[*httpclient.StatusError](err); !ok || se.Code != c.want {
				t.Errorf("caps = %v, want HTTP %d", err, c.want)
			}
		})
	}
}
