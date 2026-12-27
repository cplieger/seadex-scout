package settings_test

import (
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// savedLines are rec's settings saved lines, each as its attributes with a
// group's members keyed "group.member".
func savedLines(rec *capture.Recorder) []map[string]string {
	var out []map[string]string
	for _, r := range rec.Records() {
		if r.Message != "settings saved" {
			continue
		}
		if r.Level != slog.LevelInfo {
			out = append(out, map[string]string{"level": r.Level.String()})
			continue
		}
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			flatten(attrs, "", a)
			return true
		})
		out = append(out, attrs)
	}
	return out
}

func flatten(into map[string]string, prefix string, a slog.Attr) {
	if a.Value.Kind() == slog.KindGroup {
		for _, m := range a.Value.Group() {
			flatten(into, prefix+a.Key+".", m)
		}
		return
	}
	into[prefix+a.Key] = a.Value.String()
}

func wantSaved(t *testing.T, rec *capture.Recorder, want map[string]string) {
	t.Helper()
	got := savedLines(rec)
	if len(got) != 1 || !maps.Equal(got[0], want) {
		t.Errorf("settings saved lines = %v, want one INFO line with %v", got, want)
	}
}

func TestSavedLine(t *testing.T) {
	t.Run("a save names its part, version and each changed field's new value", func(t *testing.T) {
		f := openSettings(t)
		rec := capture.Default(t)
		f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, 0, t0)
		wantSaved(t, rec, map[string]string{
			"part": "connections", "version": "1",
			"changed.sonarr.url": "http://sonarr:8989", "changed.sonarr.enabled": "true",
		})
	})

	t.Run("a later save lists only the fields it changed", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, 0, t0)
		rec := capture.Default(t)
		f.mustApply(t, &settings.Connections{
			Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true},
			Radarr: settings.Arr{PublicURL: "https://radarr.example.com"},
		}, saved.Version, t0)
		wantSaved(t, rec, map[string]string{
			"part": "connections", "version": "2", "changed.radarr.public_url": "https://radarr.example.com",
		})
	})

	t.Run("a save that changes nothing names no field", func(t *testing.T) {
		f := openSettings(t)
		saved := f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 60}, 0, t0)
		rec := capture.Default(t)
		f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 60}, saved.Version, t0)
		wantSaved(t, rec, map[string]string{"part": "checks", "version": "2"})
	})

	t.Run("a list or map field is logged as its new value", func(t *testing.T) {
		f := openSettings(t)
		rec := capture.Default(t)
		f.mustApply(t, &settings.Filters{Ignore: []int{30, 21}, ExcludeRemux: true}, 0, t0)
		wantSaved(t, rec, map[string]string{
			"part": "filters", "version": "1", "changed.ignore": "[21,30]", "changed.exclude_remux": "true",
		})
	})

	t.Run("a URL is named by its origin alone", func(t *testing.T) {
		const token = "0123456789abcdef0123456789abcdef"
		for _, c := range []struct{ name, url string }{
			{"a token in the path", "http://sonarr:8989/" + token + "/"},
			{"a percent-encoded token", "http://sonarr:8989/%30%31" + token[2:]},
			{"a token no secret names", "http://sonarr:8989/t/9f8e7d6c5b4a/sonarr"},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := openSettings(t)
				rec := capture.Default(t)
				f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: c.url, Enabled: true}}, 0, t0)
				wantSaved(t, rec, map[string]string{
					"part": "connections", "version": "1", "changed.sonarr.url": "http://sonarr:8989", "changed.sonarr.enabled": "true",
				})
			})
		}
		t.Run("an address not shown is told apart from a cleared one", func(t *testing.T) {
			f := openSettings(t)
			saved := f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", PublicURL: "https://[fe80::1%25eth0]:9118"}}, 0, t0)
			rec := capture.Default(t)
			f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, saved.Version, t0)
			wantSaved(t, rec, map[string]string{"part": "connections", "version": "2", "changed.sonarr.public_url": ""})
			f = openSettings(t)
			rec = capture.Default(t)
			f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", PublicURL: "https://[fe80::1%25eth0]:9118"}}, 0, t0)
			wantSaved(t, rec, map[string]string{"part": "connections", "version": "1", "changed.sonarr.url": "http://sonarr:8989", "changed.sonarr.public_url": logattr.NotShown})
		})
		t.Run("a public URL over the URL bound", func(t *testing.T) {
			f := openSettings(t)
			rec := capture.Default(t)
			f.mustApply(t, &settings.Connections{Sonarr: settings.Arr{PublicURL: "https://seadex.example.com/" + strings.Repeat("a", 400)}}, 0, t0)
			wantSaved(t, rec, map[string]string{"part": "connections", "version": "1", "changed.sonarr.public_url": "https://seadex.example.com"})
		})
	})

	t.Run("a refused save logs nothing", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Checks{QuickIntervalMinutes: 60}, 0, t0)
		rec := capture.Default(t)
		if _, err := f.apply(t, &settings.Checks{QuickIntervalMinutes: 120}, 0, t0); err == nil {
			t.Fatal("a stale save committed")
		}
		if got := savedLines(rec); len(got) != 0 {
			t.Errorf("settings saved lines = %v, want none", got)
		}
	})

	t.Run("restarting a key's callers logs the Indexer part it rewrote", func(t *testing.T) {
		f := openSettings(t)
		f.mustApply(t, &settings.Indexer{ExpectedCallers: []settings.ExpectedCaller{
			{Arr: "sonarr", Route: settings.RouteDirect, KeyID: 4},
		}}, 0, t0)
		later := t0.Add(time.Hour)
		rec := capture.Default(t)
		err := f.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error {
			return f.set.RestartCallersOfKey(tx, 4, later)
		})
		if err != nil {
			t.Fatal(err)
		}
		got := savedLines(rec)
		if len(got) != 1 || got[0]["part"] != "indexer" || got[0]["version"] != "2" ||
			!slices.Equal(slices.Sorted(maps.Keys(got[0])), []string{"changed.expected_callers", "part", "version"}) ||
			!strings.Contains(got[0]["changed.expected_callers"], `"key_id":4`) {
			t.Errorf("settings saved lines = %v, want one for the indexer part at version 2 naming expected_callers", got)
		}
	})
}
