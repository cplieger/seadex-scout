package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// liveKeys are the secrets the Indexer save tests start with: the fakes'
// arr keys, and an own Prowlarr key, passkey and feed key each test can
// tell apart from a saved one.
var liveKeys = testSecrets{
	sonarrKey: "test-key", radarrKey: "test-key", prowlarrKey: "live-prowlarr-sentinel-1",
	abPasskey: "live-ab-passkey-1", feedKey: "live-feed-key-1",
}

// torznab is one Torznab request to the product port with key, as an arr
// sends it: "feed" for an RSS answer, else the Torznab error code.
func (p *passHarness) torznab(t harnessT, target, key string) string {
	t.Helper()
	w := p.torznabAnswer(t, target, key)
	body := w.Body.String()
	if w.Code == http.StatusOK && strings.Contains(body, "<rss") {
		return "feed"
	}
	if m := torznabErrorCode.FindStringSubmatch(body); w.Code == http.StatusOK && m != nil {
		return m[1]
	}
	return fmt.Sprintf("%d %s", w.Code, body)
}

func (p *passHarness) torznabAnswer(t harnessT, target, key string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://192.0.2.10:29302"+target+"&apikey="+url.QueryEscape(key), nil)
	p.serve(t, w, r)
	return w
}

// indexerEdit is a save of the indexer's section: its addresses, a new key or passkey,
// and the secrets to remove.
type indexerEdit struct {
	settings.Indexer
	prowlarr, passkey string
	clear             []string
}

// saveIndexer saves the stored section as the owner c, changed by edit.
func (p *passHarness) saveIndexer(t harnessT, c credential, edit func(*indexerEdit)) {
	t.Helper()
	is := section[settings.Indexer](t, p, c, settings.SectionIndexer)
	x := indexerEdit{Indexer: is.Value}
	edit(&x)
	typed := map[string]string{}
	for name, text := range map[string]string{"prowlarr_key": x.prowlarr, "ab_passkey": x.passkey} {
		if text != "" {
			typed[name] = text
		}
	}
	r := p.request(t, c, http.MethodPut, "/api/settings/indexer", []byte(asJSON(t, map[string]any{"value": x.Indexer, "secrets": typed, "clear": append([]string{}, x.clear...)})))
	r.Header.Set("If-Match", strconv.Quote(is.Tag))
	decodeAnswer[settingsapi.View[settings.Indexer]](t, "the save", p.serveDaemon(t, r), http.StatusOK)
}

const nyaaSearch = "/nyaa/api?t=search&q=Series"

// TestIndexerSavesApplyAtOnce walks one daemon from a start with no Torznab
// URL through Indexer saves, each used by the next request with no restart:
// the first URL serves the feed, a moved URL and another Prowlarr key are
// the next search's, clearing every URL answers API Disabled and sends
// Prowlarr nothing, and setting one again serves the feed again.
func TestIndexerSavesApplyAtOnce(t *testing.T) {
	t.Parallel()
	keys := liveKeys
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{keys: &keys})
	owner := p.ownerSession(t, time.Now())
	at := func(path string) string { return up.prowlarr.URL + path }
	wantSent := func(t *testing.T, path, key string) {
		t.Helper()
		seen := up.prowlarrRequests()
		if len(seen) != 1 || seen[0].path != path || seen[0].key != key {
			t.Errorf("Prowlarr answered %+v, want one request to %s with the key %q", seen, path, key)
		}
	}

	t.Run("a blank start answers API Disabled and sends nothing", func(t *testing.T) {
		if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "910" {
			t.Errorf("a search before any Torznab URL = %s, want 910 API Disabled", got)
		}
		body := p.torznabAnswer(t, nyaaSearch, keys.feedKey).Body.String()
		if !strings.Contains(body, "Prowlarr Torznab URL") || strings.Contains(body, "restart") {
			t.Errorf("the API Disabled answer = %q, want the Torznab URL to set and no restart", body)
		}
		if seen := up.prowlarrRequests(); len(seen) != 0 {
			t.Errorf("Prowlarr answered %+v, want nothing sent", seen)
		}
	})
	t.Run("the first URL serves the feed", func(t *testing.T) {
		p.saveIndexer(t, owner, func(x *indexerEdit) { x.NyaaTorznabURL = settings.TorznabAddress(at("/1/api")) })
		if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
			t.Errorf("the search after the first save = %s, want a feed", got)
		}
		wantSent(t, "/1/api", keys.prowlarrKey)
	})
	t.Run("a moved URL is the next search's", func(t *testing.T) {
		p.saveIndexer(t, owner, func(x *indexerEdit) { x.NyaaTorznabURL = settings.TorznabAddress(at("/3/api")) })
		if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
			t.Errorf("the search after the move = %s, want a feed", got)
		}
		wantSent(t, "/3/api", keys.prowlarrKey)
	})
	t.Run("another Prowlarr key is the next search's", func(t *testing.T) {
		p.saveIndexer(t, owner, func(x *indexerEdit) { x.prowlarr = "live-prowlarr-sentinel-2" })
		if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
			t.Errorf("the search after the key save = %s, want a feed", got)
		}
		wantSent(t, "/3/api", "live-prowlarr-sentinel-2")
	})
	t.Run("clearing every URL answers API Disabled", func(t *testing.T) {
		p.saveIndexer(t, owner, func(x *indexerEdit) { x.NyaaTorznabURL, x.ABTorznabURL = "", "" })
		if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "910" {
			t.Errorf("the search with every URL cleared = %s, want 910 API Disabled", got)
		}
		if seen := up.prowlarrRequests(); len(seen) != 0 {
			t.Errorf("Prowlarr answered %+v, want nothing sent", seen)
		}
	})
	t.Run("setting a URL again serves the feed again", func(t *testing.T) {
		p.saveIndexer(t, owner, func(x *indexerEdit) { x.NyaaTorznabURL = settings.TorznabAddress(at("/1/api")) })
		if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
			t.Errorf("the search after the URL came back = %s, want a feed", got)
		}
		wantSent(t, "/1/api", "live-prowlarr-sentinel-2")
	})
}

// TestATorznabURLSaveMovesTheHarvest: after a save that moves the Nyaa
// Torznab URL, the next full check's title harvest asks the new URL, and
// nothing goes to the old one.
func TestATorznabURLSaveMovesTheHarvest(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	full := func() {
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
	}
	full()
	up.editEntry(1, p.clock.now(), func(e *seadex.Entry) {
		b := &e.Torrents[0]
		b.ReleaseGroup, b.URL = "Newer", "https://nyaa.si/view/9001"
		b.Files[0].Name = "Series 1 - 01 [Newer].mkv"
	})
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.NyaaTorznabURL = settings.TorznabAddress(up.prowlarr.URL + "/3/api") })
	up.prowlarrRequests()
	full()
	seen := up.prowlarrRequests()
	if len(seen) == 0 {
		t.Fatal("the full check after the move asked Prowlarr nothing, want its title harvest")
	}
	for _, r := range seen {
		if r.path != "/3/api" {
			t.Errorf("the harvest asked %s, want only the saved /3/api", r.path)
		}
	}
}

// TestAPasskeySaveAppliesToTheNextRead: the AnimeBytes RSS feed links its
// items with the passkey held when it is read, so a saved passkey is the
// next read's with no pass between, and a cleared one makes the feed answer
// the missing-passkey error at once.
func TestAPasskeySaveAppliesToTheNextRead(t *testing.T) {
	t.Parallel()
	keys := liveKeys
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	full := func() {
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
	}
	full()
	up.editEntry(1, p.clock.now(), func(e *seadex.Entry) {
		ab := e.Torrents[0]
		ab.Tracker, ab.URL, ab.ReleaseGroup, ab.InfoHash = "AnimeBytes", "https://animebytes.tv/torrents.php?id=7&torrentid=70", "Newer", ""
		ab.Files = []seadex.File{{Name: "Series 1 - 01 [Newer].mkv", Length: ab.Files[0].Length}}
		e.Torrents = append(e.Torrents, ab)
	})
	full()
	const abRSS = "/ab/api?t=tvsearch&cat=5070&limit=100"
	read := func(t *testing.T) string {
		t.Helper()
		w := p.torznabAnswer(t, abRSS, keys.feedKey)
		if w.Code != http.StatusOK {
			t.Fatalf("the AnimeBytes RSS read = %d %s, want 200", w.Code, w.Body)
		}
		return w.Body.String()
	}
	if body := read(t); !strings.Contains(body, "/download/"+keys.abPasskey) {
		t.Fatalf("the AnimeBytes feed before the save = %s, want a link with the held passkey", body)
	}
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.passkey = "live-ab-passkey-2" })
	if body := read(t); !strings.Contains(body, "/download/live-ab-passkey-2") || strings.Contains(body, keys.abPasskey) {
		t.Errorf("the AnimeBytes feed after the save = %s, want its links under the saved passkey only", body)
	}
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.clear = []string{"ab_passkey"} })
	if body := read(t); !strings.Contains(body, "<error") || !strings.Contains(body, "passkey") || strings.Contains(body, "live-ab-passkey") {
		t.Errorf("the AnimeBytes feed after the clear = %s, want the missing-passkey error and no passkey", body)
	}
}

// TestAProwlarrErrorQuotingThePasskeyIsKeptOut: a Prowlarr Torznab error
// that quotes the AnimeBytes passkey, bare and inside a tracker link, leaves
// it in no log line and no stored scope row; the scope's last error says
// what failed with the passkey replaced.
func TestAProwlarrErrorQuotingThePasskeyIsKeptOut(t *testing.T) {
	logs := &lockedBuffer{}
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	keys := liveKeys
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	up.mu.Lock()
	up.prowlarrBody = `<?xml version="1.0" encoding="UTF-8"?><error code="900" description="AnimeBytes failed for ` +
		keys.abPasskey + `: https://animebytes.tv/scrape.php?torrent_pass=` + keys.abPasskey + `"/>`
	up.mu.Unlock()
	p.torznab(t, nyaaSearch, keys.feedKey)
	p.clock.advance(time.Hour)
	p.run(t.Context(), passes.KindFull)
	var d wire.ComponentDetail
	p.readAPI(t, owner, "/api/status/components/prowlarr:nyaa", &d)
	if d.Prowlarr == nil || !strings.Contains(d.Prowlarr.LastError, "AnimeBytes failed for [redacted]") {
		t.Errorf("prowlarr:nyaa's detail = %+v, want the failure with the passkey replaced", d.Prowlarr)
	}
	if strings.Contains(fmt.Sprint(d), keys.abPasskey) {
		t.Errorf("prowlarr:nyaa's detail carries the passkey: %+v", d)
	}
	if strings.Contains(string(logs.take()), keys.abPasskey) {
		t.Error("the passkey appears in a log record")
	}
}

// TestAKeySaveOverAWaitingProwlarrKey: a Prowlarr key the scope's gate makes
// wait is replaced by a save; the saved key reads accepted at once, the next
// search sends it with no wait, and the old key leaves no disable record.
func TestAKeySaveOverAWaitingProwlarrKey(t *testing.T) {
	t.Parallel()
	keys := liveKeys
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	up.failProwlarr(http.StatusUnauthorized)
	p.torznab(t, nyaaSearch, keys.feedKey)
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.Verdict != wire.KeyCredentialWait {
		t.Fatalf("the Prowlarr key after a 401 = %+v, want credential_wait", v)
	}
	up.failProwlarr(0)
	up.prowlarrRequests()
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.prowlarr = "live-prowlarr-sentinel-2" })
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.Verdict != wire.KeyAccepted {
		t.Errorf("the saved Prowlarr key = %+v, want accepted", v)
	}
	if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
		t.Errorf("the search after the save = %s, want a feed", got)
	}
	if seen := up.prowlarrRequests(); len(seen) != 1 || seen[0].key != "live-prowlarr-sentinel-2" {
		t.Errorf("Prowlarr answered %+v, want one search with the saved key", seen)
	}
	for _, scope := range feedscope.Names() {
		if at, err := p.c.fetch.gates.DisabledAt(t.Context(), gates.Prowlarr(scope), masked.NewSecret(keys.prowlarrKey)); err != nil || !at.IsZero() {
			t.Errorf("%s's record of the replaced key = %v, %v, want none", scope, at, err)
		}
	}
}

// TestAClearedScopeNoLongerJudgesTheKey: the AnimeBytes scope's gate makes
// the Prowlarr key wait; a save that clears the AnimeBytes Torznab URL
// leaves the key judged by the Nyaa scope alone, which accepts it.
func TestAClearedScopeNoLongerJudgesTheKey(t *testing.T) {
	t.Parallel()
	keys := liveKeys
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	up.mu.Lock()
	up.prowlarrPathStatus = map[string]int{"/2/api": http.StatusUnauthorized}
	up.mu.Unlock()
	p.torznab(t, "/ab/api?t=search&q=Series", keys.feedKey)
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.Verdict != wire.KeyCredentialWait || v.Upstream != "prowlarr:ab" {
		t.Fatalf("the Prowlarr key after the AnimeBytes scope's 401 = %+v, want credential_wait at prowlarr:ab", v)
	}
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.ABTorznabURL = "" })
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.Verdict != wire.KeyAccepted || v.Upstream != "prowlarr:nyaa" {
		t.Errorf("the Prowlarr key with the AnimeBytes URL cleared = %+v, want accepted at prowlarr:nyaa", v)
	}
}

// TestThePassReadsThePasskeySwitch: with no passkey the AnimeBytes scope is
// Not configured; once a passkey is saved, the next pass reads it so.
func TestThePassReadsThePasskeySwitch(t *testing.T) {
	t.Parallel()
	keys := liveKeys
	keys.abPasskey = ""
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	state := func(t *testing.T) wire.HealthState {
		t.Helper()
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
		var h status.Status
		p.readAPI(t, owner, "/api/status", &h)
		c, _ := component(&h, "prowlarr:ab")
		return c.State
	}
	if got := state(t); got != wire.HealthNotConfigured {
		t.Fatalf("prowlarr:ab with no passkey = %s, want not_configured", got)
	}
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.passkey = "live-ab-passkey-2" })
	if got := state(t); got == wire.HealthNotConfigured {
		t.Errorf("prowlarr:ab after the passkey save = %s, want configured", got)
	}
}

// TestALateRefusalOfARetiredKeyTurnsNothingOff: a search sent with key A is
// answered 401 only after a save replaced A with B. The refusal leaves A no
// record, B is the next search's, and A saved again is accepted and sent.
func TestALateRefusalOfARetiredKeyTurnsNothingOff(t *testing.T) {
	t.Parallel()
	keys := liveKeys
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, keys: &keys})
	owner := p.ownerSession(t, time.Now())
	reached, release := up.hold(fakeProwlarr)
	done := make(chan string, 1)
	go func() { done <- p.torznab(t, nyaaSearch, keys.feedKey) }()
	<-reached
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.prowlarr = "live-prowlarr-sentinel-2" })
	up.failProwlarr(http.StatusUnauthorized)
	release()
	<-done
	up.failProwlarr(0)
	up.prowlarrRequests()
	for _, scope := range feedscope.Names() {
		if at, err := p.c.fetch.gates.DisabledAt(t.Context(), gates.Prowlarr(scope), masked.NewSecret(keys.prowlarrKey)); err != nil || !at.IsZero() {
			t.Errorf("%s's record of the retired key = %v, %v, want none", scope, at, err)
		}
	}
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.Verdict != wire.KeyAccepted {
		t.Errorf("the saved key after the late refusal = %+v, want accepted", v)
	}
	if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
		t.Errorf("the search with the saved key = %s, want a feed", got)
	}
	if seen := up.prowlarrRequests(); len(seen) != 1 || seen[0].key != "live-prowlarr-sentinel-2" {
		t.Errorf("Prowlarr answered %+v, want one search with the saved key", seen)
	}
	p.saveIndexer(t, owner, func(x *indexerEdit) { x.prowlarr = keys.prowlarrKey })
	if v := p.keyVerdict(t, owner, settings.SecretProwlarrKey); v.Verdict != wire.KeyAccepted {
		t.Errorf("the first key saved again = %+v, want accepted", v)
	}
	if got := p.torznab(t, nyaaSearch, keys.feedKey); got != "feed" {
		t.Errorf("the search with the first key again = %s, want a feed", got)
	}
	if seen := up.prowlarrRequests(); len(seen) != 1 || seen[0].key != keys.prowlarrKey {
		t.Errorf("Prowlarr answered %+v, want one search with the first key", seen)
	}
}

// TestASaveCutsOffOnlyTheScopeItMoves: work that holds the configuration from
// before a save goes on at each Prowlarr scope whose Torznab URL and key the
// save left alone, and is refused at one it moved.
func TestASaveCutsOffOnlyTheScopeItMoves(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{feed: true, abFeed: true})
	owner := p.ownerSession(t, time.Now())
	for _, tc := range []struct {
		name    string
		save    func()
		refused map[string]bool
	}{
		{"Sonarr's address", func() {
			p.saveSettings(t, &settings.Connections{Sonarr: settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL + "/sonarr")}})
		}, nil},
		{"the AnimeBytes URL", func() {
			p.saveIndexer(t, owner, func(x *indexerEdit) { x.ABTorznabURL = settings.TorznabAddress(up.prowlarr.URL + "/3/api") })
		}, map[string]bool{feedscope.AB: true}},
		{"the Prowlarr key", func() {
			p.saveIndexer(t, owner, func(x *indexerEdit) { x.prowlarr = "live-prowlarr-sentinel-2" })
		}, map[string]bool{feedscope.AB: true, feedscope.Nyaa: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := p.c.fetch.upstream()
			tc.save()
			for _, scope := range feedscope.Names() {
				err := before.Gates[scope].Binding.Call(t.Context(), callgate.Person, func(context.Context) error { return nil })
				if refused := errors.Is(err, callgate.ErrReleased); refused != tc.refused[scope] || (err != nil && !refused) {
					t.Errorf("a %s call after the save = %v, want it refused: %t", scope, err, tc.refused[scope])
				}
			}
		})
	}
}

// TestASavedTargetStartsTheScopesVerdictAnew: a Prowlarr failure belongs to
// the Torznab URL and key it came from. Once a save replaced one, the next
// pass reads the scope Unknown, also after a search already sent to the old
// one failed later, and the failures stay counted.
func TestASavedTargetStartsTheScopesVerdictAnew(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(up *upstreamFakes, x *indexerEdit){
		"another URL": func(up *upstreamFakes, x *indexerEdit) {
			x.NyaaTorznabURL = settings.TorznabAddress(up.prowlarr.URL + "/3/api")
		},
		"another key": func(_ *upstreamFakes, x *indexerEdit) {
			x.prowlarr = "live-prowlarr-sentinel-2"
		},
	} {
		t.Run(name, func(t *testing.T) {
			keys := liveKeys
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{feed: true, keys: &keys})
			owner := p.ownerSession(t, time.Now())
			serveFactsLibrary(t, up, p.clock.now(), false)
			afterAPass := func(t *testing.T) wire.ComponentDetail {
				t.Helper()
				p.clock.advance(time.Hour)
				p.run(t.Context(), passes.KindFull)
				var d wire.ComponentDetail
				p.readAPI(t, owner, "/api/status/components/prowlarr:nyaa", &d)
				return d
			}
			up.failProwlarr(http.StatusNotFound)
			p.torznab(t, nyaaSearch, keys.feedKey)
			if d := afterAPass(t); d.Component.State != wire.HealthDegraded || d.Prowlarr.LastError == "" {
				t.Fatalf("prowlarr:nyaa after a failed search = %+v %+v, want degraded with its error", d.Component, d.Prowlarr)
			}

			reached, release := up.hold(fakeProwlarr)
			done := make(chan string, 1)
			go func() { done <- p.torznab(t, nyaaSearch, keys.feedKey) }()
			<-reached
			p.saveIndexer(t, owner, func(x *indexerEdit) { edit(up, x) })
			release()
			<-done
			d := afterAPass(t)
			if d.Component.State != wire.HealthUnknown || d.Prowlarr.LastClass != "" || d.Prowlarr.LastError != "" || d.Prowlarr.LastAt != nil {
				t.Errorf("prowlarr:nyaa after the save = %+v %+v, want unknown with no last call", d.Component, d.Prowlarr)
			}
			if f := d.Prowlarr.Failures; len(f) != 1 || f[0].Count != 2 {
				t.Errorf("the scope's failures after the save = %+v, want both counted", f)
			}

			up.failProwlarr(0)
			p.torznab(t, nyaaSearch, keys.feedKey)
			if d := afterAPass(t); d.Component.State != wire.HealthOK || d.Prowlarr.Successes != 1 {
				t.Errorf("prowlarr:nyaa after a good search = %+v %+v, want ok", d.Component, d.Prowlarr)
			}
		})
	}
}

// TestAnIndexerSaveDuringAFullCheckIsWhatItPublishes: the Indexer part is
// saved while a full check harvests titles. The check stores all it fetched,
// and its feed is the one the saved part serves: a release new since the last
// check is journaled while its tracker is on, given up for good while it is
// off, and left for later while its passkey is not set.
func TestAnIndexerSaveDuringAFullCheckIsWhatItPublishes(t *testing.T) {
	t.Parallel()
	const nyaa, ab = "nyaa:9001", "ab:70"
	for _, tc := range []struct {
		name            string
		nyaaOff         bool
		edit            func(up *upstreamFakes, x *indexerEdit)
		journaled, lost []string
	}{
		{
			name: "Nyaa turned off", journaled: []string{ab}, lost: []string{nyaa},
			edit: func(_ *upstreamFakes, x *indexerEdit) { x.NyaaTorznabURL = "" },
		},
		{
			name: "Nyaa turned on", nyaaOff: true, journaled: []string{ab, nyaa},
			edit: func(up *upstreamFakes, x *indexerEdit) {
				x.NyaaTorznabURL = settings.TorznabAddress(up.prowlarr.URL + "/1/api")
			},
		},
		{
			name: "the passkey cleared", journaled: []string{nyaa},
			edit: func(_ *upstreamFakes, x *indexerEdit) { x.clear = []string{"ab_passkey"} },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keys := liveKeys
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{feed: !tc.nyaaOff, abFeed: true, keys: &keys})
			owner := p.ownerSession(t, time.Now())
			serveFactsLibrary(t, up, p.clock.now(), false)
			p.runFull(t, "the first full check")
			up.editEntry(1, p.clock.now(), func(e *seadex.Entry) {
				e.Torrents[0].URL, e.Torrents[0].ReleaseGroup = "https://nyaa.si/view/9001", "Newer"
				other := e.Torrents[0]
				other.Tracker, other.URL, other.InfoHash = "AnimeBytes", "https://animebytes.tv/torrents.php?id=7&torrentid=70", ""
				e.Torrents = append(e.Torrents, other)
			})

			release, done := p.runHeld(t, t.Context(), fakeProwlarr)
			p.saveIndexer(t, owner, func(x *indexerEdit) { tc.edit(up, x) })
			release()
			if rep := <-done; rep.Failed || rep.Degraded != "" || rep.Reevaluate {
				t.Fatalf("the full check over the save = %+v, want a clean one that published", rep)
			}
			var journaled, lost []string
			for _, item := range []string{ab, nyaa} {
				if storetest.Count(t, p.c.db.db, "feed_items", "item = ?", item) == 1 {
					journaled = append(journaled, item)
				}
				if storetest.Count(t, p.c.db.db, "feed_ledger", "identity = ? and forfeited", item) == 1 {
					lost = append(lost, item)
				}
			}
			if !slices.Equal(journaled, tc.journaled) || !slices.Equal(lost, tc.lost) {
				t.Errorf("the check journaled %q and gave up %q, want %q and %q", journaled, lost, tc.journaled, tc.lost)
			}
			offered := storetest.Count(t, p.c.db.db, "feed_offers", "item = ?", nyaa) > 0
			if want := slices.Contains(tc.journaled, nyaa); offered != want {
				t.Errorf("the check stored an offering of %s: %t, want %t", nyaa, offered, want)
			}
			if storetest.Count(t, p.c.db.db, "catalogue", "body like '%/view/9001%'") != 1 {
				t.Error("the check lost the entry it fetched")
			}
		})
	}
}
