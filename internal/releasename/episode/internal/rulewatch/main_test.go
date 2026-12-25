package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// proposal runs the command over one set whose copy of name is old, against a
// Sonarr that holds now, and returns its notices.
func proposal(t *testing.T, name, old, now string, status int) ([]notice, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/branches/"):
			_, _ = w.Write([]byte(`{"commit": {"sha": "` + head + `"}}`))
		case r.URL.Path == "/Sonarr/Sonarr/"+head+"/src/"+name:
			w.WriteHeader(status)
			_, _ = w.Write([]byte(now))
		default:
			t.Errorf("asked for %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	data, out := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(data, "sonarr-v9"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"commit": "` + strings.Repeat("b", 40) + `", "repository": "https://github.com/Sonarr/Sonarr", "branch": "develop",
		"files": {"` + name + `": {"path": "src/` + name + `"}}}`
	if err := os.WriteFile(filepath.Join(data, "sonarr-v9", name), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "sonarr-v9", "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), source{client: srv.Client(), api: srv.URL, raw: srv.URL}, data, out); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(out, "notices.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ns []notice
	if err := json.Unmarshal(b, &ns); err != nil {
		t.Fatal(err)
	}
	return ns, nil
}

func TestNotices(t *testing.T) {
	for _, tt := range []struct {
		name, file, old, now string
		status               int
		behind               bool
	}{
		{"the same file says nothing", "Parser.cs", "one\n", "one\n", http.StatusOK, false},
		{"other line ends are the same file", "Parser.cs", "one\n", "one\r\n", http.StatusOK, false},
		{"a changed file is reported", "Parser.cs", "one\n", "two\n", http.StatusOK, true},
		{"a file that is gone is reported", "Parser.cs", "one\n", "", http.StatusNotFound, true},
		{"another library's version says nothing", "Common.csproj", "NLog 1\nDiacritical.Net 1\n", "NLog 2\nDiacritical.Net 1\n", http.StatusOK, false},
		{"the character map's version is reported", "Common.csproj", "NLog 1\nDiacritical.Net 1\n", "NLog 1\nDiacritical.Net 2\n", http.StatusOK, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ns, err := proposal(t, tt.file, tt.old, tt.now, tt.status)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(ns) == 1; got != tt.behind {
				t.Fatalf("notices = %+v, want one: %v", ns, tt.behind)
			}
			if tt.behind && (ns[0].To != head || !strings.Contains(ns[0].Body, "`src/"+tt.file+"`")) {
				t.Errorf("the notice names neither the new commit nor the file: %+v", ns[0])
			}
		})
	}
}

func TestAFailedReadIsNoAnswer(t *testing.T) {
	if ns, err := proposal(t, "Parser.cs", "one\n", "", http.StatusTooManyRequests); err == nil {
		t.Errorf("a refused read passed as an answer: %+v", ns)
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the token's host was left") }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	s := source{client: &http.Client{CheckRedirect: stay}, api: srv.URL, token: "t"}
	if _, _, err := s.get(t.Context(), srv.URL+"/repos"); err == nil {
		t.Error("a redirect passed as an answer")
	}
}
