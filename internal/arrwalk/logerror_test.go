package arrwalk

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
)

// TestLogErrorOfARedirectNamesNoKey: a proxy can carry a key in the address's path.
// A redirect to https on the same host repeats that path, so neither the walk's
// error nor a log line may show it.
func TestLogErrorOfARedirectNamesNoKey(t *testing.T) {
	const pathKey = "proxy-key-0123456789abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://"+r.Host+r.URL.Path, http.StatusMovedPermanently)
	}))
	defer srv.Close()
	client, err := sonarr.New(srv.URL+"/"+pathKey, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	log, rec := capture.New()
	_, _, err = NewWalker(&Config{Sonarr: FromSonarr(client), Logger: log}).Walk(t.Context())
	if err == nil {
		t.Fatal("Walk of a redirecting Sonarr = nil error")
	}
	text := LogError(err).Error()
	if strings.Contains(text, pathKey) || rec.AttrContains("", "", pathKey) {
		t.Errorf("the key in the path is shown: %q, %v", text, rec.Records())
	}
	if !strings.Contains(text, "change the url to https") {
		t.Errorf("LogError = %q, want what to change", text)
	}
}

// TestLogErrorAddsWhatArrapiLeavesOut pins the two facts docs/monitoring.md and a
// person at a proxy's sign-in page need beside arrapi's own text.
func TestLogErrorAddsWhatArrapiLeavesOut(t *testing.T) {
	changed := &walkSideError{arr: "sonarr", err: &arrapi.ServerChangedError{Origin: "http://sonarr:8989", From: "4.0.1.1", To: "4.0.2.2"}}
	if text := LogError(changed).Error(); !strings.Contains(text, "4.0.1.1") || !strings.Contains(text, "4.0.2.2") {
		t.Errorf("LogError(changed server) = %q, want both versions", text)
	}
	refused := &walkSideError{arr: "sonarr", err: &arrapi.RedirectRefusedError{Path: "/api", Origin: "https://auth.example", Reason: arrapi.RedirectOtherOrigin}}
	if text := LogError(refused).Error(); !strings.Contains(text, "https://auth.example") {
		t.Errorf("LogError(redirect) = %q, want the server it leads to", text)
	}
}
