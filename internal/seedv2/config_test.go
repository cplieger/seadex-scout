// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package seedv2

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/settings"
)

const arrs = "sonarr:\n  enabled: true\n  url: \"http://sonarr.example.com:8989\"\n  api_key: \"${SONARR_API_KEY}\"\n"

func lookupOf(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

func TestDecodeConfigIgnore(t *testing.T) {
	t.Run("whole ids", func(t *testing.T) {
		got, err := decodeConfig([]byte(arrs+"filters:\n  ignore: [154587, 21519]\n"), lookupOf(nil))
		if err != nil {
			t.Fatalf("decodeConfig: %v", err)
		}
		if !slices.Equal(got.file.Filters.Ignore, []int{154587, 21519}) {
			t.Errorf("filters.ignore = %v, want [154587 21519]", got.file.Filters.Ignore)
		}
	})
	t.Run("a fractional id is refused at decode", func(t *testing.T) {
		_, err := decodeConfig([]byte(arrs+"filters:\n  ignore: [154587.9]\n"), lookupOf(nil))
		if err == nil {
			t.Fatal("decodeConfig accepted ignore: [154587.9], want the decode refusal")
		}
		if !strings.Contains(err.Error(), "cannot construct !!float <redacted> into int") {
			t.Errorf("error = %q, want the redacted float refusal", err)
		}
		if strings.Contains(err.Error(), "154587") {
			t.Errorf("error = %q echoes the value", err)
		}
	})
	t.Run("a string list is refused", func(t *testing.T) {
		if _, err := decodeConfig([]byte(arrs+"filters:\n  ignore: \"154587\"\n"), lookupOf(nil)); err == nil {
			t.Error("decodeConfig accepted a string filters.ignore")
		}
	})
}

func TestDecodeConfigExpansion(t *testing.T) {
	doc := "sonarr:\n  url: \"${SONARR_URL}\"\nradarr:\n  url: \"${RADARR_URL}\"\nreport:\n  dir: \"${HOME}\"\n"
	t.Run("an allowlisted reference resolves and names its variable", func(t *testing.T) {
		got, err := decodeConfig([]byte(doc), lookupOf(map[string]string{
			"SONARR_URL": "http://sonarr.example.com:8989", "HOME": "/root",
		}))
		if err != nil {
			t.Fatalf("decodeConfig: %v", err)
		}
		if got.file.Sonarr.URL != "http://sonarr.example.com:8989" {
			t.Errorf("sonarr.url = %q, want the SONARR_URL value", got.file.Sonarr.URL)
		}
		if got.urlFrom["sonarr"] != "SONARR_URL" {
			t.Errorf("sonarr.url from = %q, want SONARR_URL", got.urlFrom["sonarr"])
		}
		if got.file.Report.Dir != "${HOME}" {
			t.Errorf("report.dir = %q, want the literal ${HOME}: HOME is not allowlisted", got.file.Report.Dir)
		}
	})
	t.Run("an unset arr url reference reads as empty", func(t *testing.T) {
		got, err := decodeConfig([]byte(doc), lookupOf(nil))
		if err != nil {
			t.Fatalf("decodeConfig: %v", err)
		}
		if got.file.Radarr.URL != "" {
			t.Errorf("radarr.url = %q, want empty for an unset RADARR_URL", got.file.Radarr.URL)
		}
		if _, ok := got.urlFrom["radarr"]; ok {
			t.Error("radarr.url names a variable it did not read")
		}
		if !slices.Contains(got.unresolved, "RADARR_URL") {
			t.Errorf("unresolved = %v, want RADARR_URL", got.unresolved)
		}
	})
	t.Run("a literal url comes from the file", func(t *testing.T) {
		got, err := decodeConfig([]byte(arrs), lookupOf(nil))
		if err != nil {
			t.Fatalf("decodeConfig: %v", err)
		}
		if _, ok := got.urlFrom["sonarr"]; ok {
			t.Error("a literal sonarr.url names a variable")
		}
	})
}

func TestDecodeConfigSecrets(t *testing.T) {
	cases := []struct {
		name, doc string
		want      []secretRef
	}{
		{"the fixed variable", arrs, nil},
		{"absent", "radarr:\n  url: \"http://radarr.example.com\"\n", nil},
		{
			"a literal arr key", "sonarr:\n  url: \"http://s.example.com\"\n  api_key: \"0123456789abcdef\"\n",
			[]secretRef{{field: "sonarr.api_key", fixed: settings.SecretSonarrAPIKey}},
		},
		{
			"another variable", "radarr:\n  url: \"http://r.example.com\"\n  api_key: \"${RADARR_KEY}\"\n",
			[]secretRef{{field: "radarr.api_key", fixed: settings.SecretRadarrAPIKey}},
		},
		{
			"a brace-less reference", "radarr:\n  url: \"http://r.example.com\"\n  api_key: \"$RADARR_API_KEY\"\n",
			[]secretRef{{field: "radarr.api_key", fixed: settings.SecretRadarrAPIKey}},
		},
		{
			"the indexer's outbound secrets", "indexer:\n  prowlarr_api_key: \"p\"\n  ab_passkey: \"${SEADEX_SCOUT_AB}\"\n",
			[]secretRef{
				{field: "indexer.prowlarr_api_key", fixed: settings.SecretProwlarrKey},
				{field: "indexer.ab_passkey", fixed: settings.SecretABPasskey},
			},
		},
		{
			"the indexer's fixed variables", "indexer:\n  prowlarr_api_key: \"${SEADEX_SCOUT_PROWLARR_KEY}\"\n" +
				"  ab_passkey: \"${SEADEX_SCOUT_AB_PASSKEY}\"\n",
			nil,
		},
		{"the inbound feed key is not an outbound secret", "indexer:\n  feed_api_key: \"literal-feed-key\"\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeConfig([]byte(tc.doc), lookupOf(map[string]string{"RADARR_KEY": "k", "SEADEX_SCOUT_AB": "a"}))
			if err != nil {
				t.Fatalf("decodeConfig: %v", err)
			}
			if !slices.Equal(got.secrets, tc.want) {
				t.Errorf("secrets = %+v, want %+v", got.secrets, tc.want)
			}
		})
	}
}

func TestDecodeConfigFeedKey(t *testing.T) {
	got, err := decodeConfig([]byte("indexer:\n  feed_api_key: \"${SEADEX_SCOUT_FEED_KEY}\"\n"),
		lookupOf(map[string]string{"SEADEX_SCOUT_FEED_KEY": "feed-key-from-env"}))
	if err != nil {
		t.Fatalf("decodeConfig: %v", err)
	}
	if got.file.Indexer.FeedAPIKey != "feed-key-from-env" {
		t.Errorf("indexer.feed_api_key = %q, want the expanded value", got.file.Indexer.FeedAPIKey)
	}
}

func TestDecodeConfigRefusals(t *testing.T) {
	const secret = "s3cr3t-value-9f3a"
	cases := []struct{ name, doc string }{
		{"a second document", arrs + "---\n" + arrs},
		{"an unknown key", arrs + "alerting:\n  url: x\n"},
		{"a literal secret beside a type error", "sonarr:\n  api_key: \"" + secret + "\"\n  url: [1]\n"},
		{"an expanded secret in an int field", arrs + "filters:\n  ignore: [\"${SEADEX_SCOUT_LEAK}\"]\n"},
		{"an expanded secret in a bool field", arrs + "animebytes: \"${SEADEX_SCOUT_LEAK}\"\n"},
		{"not yaml", "sonarr: [\n  " + secret},
	}
	const fileText = "plain-file-text-7c21"
	textCases := []struct{ name, doc string }{
		{"a value beside a type error", "sonarr:\n  url: \"https://" + fileText + ".example\"\n  api_key: [1]\n"},
		{"a value in an int field", arrs + "filters:\n  ignore: [\"" + fileText + "\"]\n"},
		{"a value in a bool field", arrs + "animebytes: \"" + fileText + "\"\n"},
		{"a value in broken yaml", "sonarr: [\n  " + fileText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeConfig([]byte(tc.doc), lookupOf(map[string]string{"SEADEX_SCOUT_LEAK": secret}))
			if err == nil {
				t.Fatal("decodeConfig accepted the file")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error = %q carries the secret", err)
			}
		})
	}
	for _, tc := range textCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeConfig([]byte(tc.doc), lookupOf(nil))
			if err == nil {
				t.Fatal("decodeConfig accepted the file")
			}
			if strings.Contains(err.Error(), fileText) {
				t.Errorf("error = %q carries file text", err)
			}
		})
	}
}

// readAs reads name under root as the seed does: the bytes, the plan that
// listed the file, and the error its unreadable line carries.
func readAs(t *testing.T, root *os.Root, name string, limit int) ([]byte, *plan, error) {
	t.Helper()
	lines := capture.Default(t)
	p := &plan{}
	data := p.readFile(t.Context(), root, name, limit)
	v, logged := lines.Attr("v2 file unreadable", "error")
	if !logged {
		return data, p, nil
	}
	err, _ := v.Any().(error)
	return data, p, err
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	write := func(t *testing.T, name string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	unreadable := func(t *testing.T, name string, want error) {
		t.Helper()
		data, p, err := readAs(t, root, name, maxConfigBytes)
		if data != nil || !errors.Is(err, want) {
			t.Errorf("read %s = %d bytes, %v; want nothing and %v", name, len(data), err, want)
		}
		if want := []v2File{{name: name, state: fileUnreadable}}; !slices.Equal(p.files, want) {
			t.Errorf("files = %v, want %v", p.files, want)
		}
	}
	t.Run("at the bound", func(t *testing.T) {
		write(t, "at.yaml", maxConfigBytes)
		got, p, err := readAs(t, root, "at.yaml", maxConfigBytes)
		if err != nil || len(got) != maxConfigBytes {
			t.Errorf("read = %d bytes, %v; want %d bytes", len(got), err, maxConfigBytes)
		}
		if want := []v2File{{name: "at.yaml", state: fileRead}}; !slices.Equal(p.files, want) {
			t.Errorf("files = %v, want %v", p.files, want)
		}
	})
	t.Run("one byte over the bound", func(t *testing.T) {
		write(t, "over.yaml", maxConfigBytes+1)
		unreadable(t, "over.yaml", filesafe.ErrFileTooLarge)
	})
	t.Run("missing", func(t *testing.T) {
		data, p, err := readAs(t, root, "absent.yaml", maxConfigBytes)
		if data != nil || err != nil || len(p.files) != 0 {
			t.Errorf("read = %d bytes, %v, files %v; want nothing listed", len(data), err, p.files)
		}
	})
	t.Run("a directory", func(t *testing.T) {
		if err := os.Mkdir(filepath.Join(dir, "d.yaml"), 0o700); err != nil {
			t.Fatal(err)
		}
		unreadable(t, "d.yaml", filesafe.ErrNotRegular)
	})
	t.Run("a writerless FIFO does not block", func(t *testing.T) {
		if err := syscall.Mkfifo(filepath.Join(dir, "fifo.yaml"), 0o600); err != nil {
			t.Fatal(err)
		}
		unreadable(t, "fifo.yaml", filesafe.ErrNotRegular)
	})
	t.Run("a symlink out of the directory", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "secret.yaml")
		if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "link.yaml")); err != nil {
			t.Fatal(err)
		}
		data, p, err := readAs(t, root, "link.yaml", maxConfigBytes)
		if data != nil || err == nil || len(p.files) != 1 || p.files[0].state != fileUnreadable {
			t.Errorf("read = %d bytes, %v, files %v; want the link refused", len(data), err, p.files)
		}
	})
}
