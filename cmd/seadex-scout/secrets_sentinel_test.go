package main

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// sentinelKeys gives every secret the daemon reads its own value.
var sentinelKeys = testSecrets{
	sonarrKey: "sentinel-sonarr-7c1e", radarrKey: "sentinel-radarr-52ab", prowlarrKey: "sentinel-prowlarr-e903",
	abPasskey: "sentinel-ab-passkey-4d6f", feedKey: "sentinel-feed-key-81c2", oidcSecret: "sentinel-oidc-secret-a07d",
}

// TestSecretsNeverLeave composes the daemon with every secret a sentinel
// and Sonarr's list failing with a message that quotes a tracker URL
// holding the AnimeBytes passkey and Sonarr's key, the passkey bare and
// Radarr's key bare (arrapi purges only its own client's key), runs a full
// check, then reads every UI read (the store backup included) and every
// authenticated auth read as the owner, the ops listener's routes and the
// store file itself: no answer's body or header, no log record and no byte
// of the file carries a secret or the setup token written before the first
// account: the store keeps arr text through the arr text rule.
func TestSecretsNeverLeave(t *testing.T) {
	logs := &lockedBuffer{}
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &sentinelKeys})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, p.up, p.clock.now())

	raw, err := os.ReadFile(filepath.Join(p.dir, "run", "setup-token"))
	if err != nil {
		t.Fatalf("read the setup token file: %v", err)
	}
	sentinels := maps.Clone(sentinelKeys.byName())
	sentinels["feed key"] = sentinelKeys.feedKey
	sentinels["setup token"] = strings.TrimSuffix(string(raw), "\n")

	owner := p.ownerSession(t, time.Now())
	stream := p.openStream(t, owner)
	p.up.failSonarrList(http.StatusInternalServerError, quotingSecrets(sentinelKeys.abPasskey))
	p.runExecuted(t, passes.KindFull)
	if got := p.feedRead(t, sentinelKeys.feedKey); got != "feed" {
		t.Fatalf("a feed read with the feed key = %s, want the feed", got)
	}

	var answers []string
	keep := func(target string, w *httptest.ResponseRecorder) {
		var b strings.Builder
		for k, vs := range w.Header() {
			b.WriteString(k + ": " + strings.Join(vs, ", ") + "\n")
		}
		b.Write(w.Body.Bytes())
		answers = append(answers, target+"\n"+b.String())
	}
	for _, target := range sentinelReadTargets(t, p, owner) {
		keep(target, p.call(t, owner, http.MethodGet, target, nil))
	}
	answers = append(answers, streamAnswer(t, stream))
	mounted, _ := authDescriptors(t)
	for _, d := range mounted {
		if d.Method != http.MethodGet || strings.Contains(d.Path, "{") {
			continue
		}
		r := httptest.NewRequest(http.MethodGet, "https://192.0.2.10:9118"+d.Path, nil)
		owner.apply(p, r)
		keep(d.Path, p.serveDaemon(r))
	}
	keep("/api/openapi.json", p.serveDaemon(httptest.NewRequest(http.MethodGet, "http://192.0.2.10:9118/api/openapi.json", nil)))
	for _, target := range []string{"/healthz", "/metrics"} {
		w := httptest.NewRecorder()
		p.c.server.OpsHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://192.0.2.10:8119"+target, nil))
		keep(target, w)
	}

	stored := storeFile(t, p)
	answers = append(answers, "the store file\n"+stored)
	logged := string(logs.take())
	for name, secret := range sentinels {
		if secret == "" {
			t.Fatalf("the %s sentinel is empty", name)
		}
		for _, a := range answers {
			if strings.Contains(a, secret) {
				t.Errorf("the %s appears in the answer to %s", name, strings.SplitN(a, "\n", 2)[0])
			}
		}
		if strings.Contains(logged, secret) {
			t.Errorf("the %s appears in a log record", name)
		}
	}
	if !strings.Contains(strings.Join(answers, "\n"), "Indexer failed: https://tracker.example…") {
		t.Error("no answer carries Sonarr's failure, so the arr text never reached the wire")
	}
	if !strings.Contains(stored, "passkey [redacted], radarr [redacted]") {
		t.Error("the store file holds no redacted Sonarr failure, so the arr text was never stored")
	}
}

// quotingSecrets is Sonarr's failure text quoting passkey in a tracker link
// and bare, with Sonarr's key in the link and Radarr's key bare.
func quotingSecrets(passkey string) string {
	return "Indexer failed: https://tracker.example/rss/" + passkey + "/feed?key=" + sentinelKeys.sonarrKey +
		"; passkey " + passkey + ", radarr " + sentinelKeys.radarrKey
}

// storeFile is the bytes of p's store as they stand: its file, the log beside
// it that holds what is not in the file yet, and the accounts' file.
func storeFile(t *testing.T, p *passHarness) string {
	t.Helper()
	var out strings.Builder
	for _, path := range []string{liveFile(p.dir), liveFile(p.dir) + "-wal", filepath.Join(p.dir, "accounts.db")} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read the store file: %v", err)
		}
		out.Write(raw)
	}
	return out.String()
}

// TestARotatedQuotedSecretStaysRedacted: Sonarr's failure quotes the
// AnimeBytes passkey, the owner saves a new one, Sonarr's next failure
// quotes the new one, and the daemon restarts holding only the new one: each
// pass's run row keeps its own failure as the arr text rule stores it, and no
// read and no byte of the store file holds either value, the old one
// included, which the restarted process no longer knows.
func TestARotatedQuotedSecretStaysRedacted(t *testing.T) {
	const rotated = "sentinel-ab-passkey-rotated-93d1"
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, keys: &sentinelKeys})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, p.up, p.clock.now())
	owner := p.ownerSession(t, time.Now())
	p.up.failSonarrList(http.StatusInternalServerError, quotingSecrets(sentinelKeys.abPasskey))
	first := p.runExecuted(t, passes.KindFull)

	got := p.getPart(t, owner, settings.PartIndexer)
	x := indexerSave(got.Indexer)
	x.ABPasskey = new(rotated)
	if w := p.putVersioned(t, owner, "/api/settings/indexer", uint64(got.Version), partBody(t, settings.PartIndexer, x)); w.Code != http.StatusOK {
		t.Fatalf("the passkey save = %d %s, want 200", w.Code, w.Body)
	}
	p.up.failSonarrList(http.StatusInternalServerError, "After the save: "+quotingSecrets(rotated))
	second := p.runExecuted(t, passes.KindFull)
	// No seed on the reopen: the harness's seed would write the test keys
	// again, and a real restart reads the passkey the owner saved.
	p.reopen(t, harnessOptions{feed: true, keys: &sentinelKeys, noSeed: true})
	if !p.c.secrets.holds(rotated) || p.c.secrets.holds(sentinelKeys.abPasskey) {
		t.Fatal("the restarted daemon does not hold the new passkey alone")
	}
	rows := p.runRows(t)
	for _, run := range []struct {
		name   string
		id     uint64
		prefix string
	}{
		{"first", first.ID, "Indexer failed: https://tracker.example"},
		{"second", second.ID, "After the save: Indexer failed: https://tracker.example"},
	} {
		if !storedSkip(rows, run.id, run.prefix) {
			t.Errorf("after the restart the %s pass's run row holds no Sonarr failure %q..., so that pass's quote never reached the store", run.name, run.prefix)
		}
	}

	owner = p.ownerSession(t, time.Now())
	answers := []string{"the store file\n" + storeFile(t, p)}
	for _, target := range sentinelReadTargets(t, p, owner) {
		answers = append(answers, target+"\n"+p.call(t, owner, http.MethodGet, target, nil).Body.String())
	}
	for name, secret := range map[string]string{"old passkey": sentinelKeys.abPasskey, "new passkey": rotated} {
		for _, a := range answers {
			if strings.Contains(a, secret) {
				t.Errorf("the %s appears in %s", name, strings.SplitN(a, "\n", 2)[0])
			}
		}
	}
}

// storedSkip reports whether run id's stored row holds a skipped arr whose
// failure detail begins with prefix and quotes the secrets only as the arr
// text rule stores them.
func storedSkip(runs []passes.Record, id uint64, prefix string) bool {
	for i := range runs {
		if runs[i].ID != id {
			continue
		}
		for _, s := range runs[i].Skipped {
			if strings.HasPrefix(s.Failure.Detail, prefix) && strings.Contains(s.Failure.Detail, "passkey [redacted], radarr [redacted]") {
				return true
			}
		}
	}
	return false
}

// streamAnswer is s's headers and every frame it sent through the pass's
// commits, read until a changed frame and then the stream's end.
func streamAnswer(t *testing.T, s *harnessStream) string {
	t.Helper()
	_, first := s.nextChanged(t, 5*time.Second)
	s.cancel()
	var b strings.Builder
	b.WriteString("/api/events\n")
	for k, vs := range s.resp.Header {
		b.WriteString(k + ": " + strings.Join(vs, ", ") + "\n")
	}
	b.Write(first)
	for f := range s.frames {
		b.WriteString(f.Event + " " + f.Data + "\n")
	}
	return b.String()
}

// sentinelReadTargets is every UI read of the table but the backup, each
// path field filled with a value the store holds.
func sentinelReadTargets(t *testing.T, p *passHarness, owner credential) []string {
	t.Helper()
	var health wire.Health
	if w := p.call(t, owner, http.MethodGet, "/api/health", nil); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &health) != nil {
		t.Fatalf("GET /api/health = %d %s", w.Code, w.Body)
	}
	// Neither test's failed walk leaves a finding, so its read answers 404.
	fill := map[string][]string{"{al_id}": {"1"}, "{finding}": {"000000000000"}}
	for _, c := range health.Components {
		fill["{component}"] = append(fill["{component}"], c.ID)
	}
	for _, part := range settings.Parts() {
		fill["{part}"] = append(fill["{part}"], string(part))
	}
	var targets []string
	eps := wirespec.Product().Endpoints
	for i := range eps {
		ep := &eps[i]
		if ep.Method != http.MethodGet || ep.Kind == httpwire.Stream {
			continue
		}
		path := wirespec.Prefix + ep.Path
		field := pathField.FindString(path)
		if field == "" {
			targets = append(targets, path)
			continue
		}
		values, ok := fill[field]
		if !ok || len(values) == 0 {
			t.Fatalf("no value for %s in %s", field, path)
		}
		for _, v := range values {
			targets = append(targets, strings.Replace(path, field, v, 1))
		}
	}
	return targets
}
