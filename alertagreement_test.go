package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// problemLabels are the labels of one seadex_scout_problem_active series
// that name what it reports.
type problemLabels struct{ class, condition, arr, secret string }

// failingSeries are the problem_active series a Failing component holds at
// 1, none for the components another series reports: the scout's clocks and
// the listener's own outage, which SeadexScoutDown reads from the scrape,
// and a Prowlarr scope's key turned off, which its secret's series reports.
// The credentials component holds one secret_rejected series per key turned
// off, a lasting condition an upstream or library series named by its
// condition code, a feed caller's state a feed series, and every other
// Failing reason a fault series named by that reason.
func (p *passHarness) failingSeries(t *testing.T, owner credential, c *wire.Component) []problemLabels {
	t.Helper()
	switch {
	case c.Kind == wire.ComponentScout && c.Reason != "pass_failed",
		c.Kind == wire.ComponentIndexer && c.Reason == "listener_failed",
		c.Kind == wire.ComponentProwlarr:
		return nil
	case c.Kind == wire.ComponentCredentials:
		var d wire.HealthDetail
		p.readAPI(t, owner, "/api/v1/health/credentials", &d)
		var out []problemLabels
		for i := range d.Credentials.Secrets {
			if s := &d.Credentials.Secrets[i]; s.Verdict == wire.KeyCredentialDisabled {
				out = append(out, problemLabels{class: "fault", condition: "secret_rejected", secret: string(secretNamed(s))})
			}
		}
		return out
	case c.Condition != "" && c.Kind == wire.ComponentArr:
		return []problemLabels{{class: "library", condition: c.Condition, arr: string(c.Arr)}}
	case c.Condition != "":
		return []problemLabels{{class: "upstream", condition: c.Condition}}
	case c.Kind == wire.ComponentIndexer && slices.Contains([]string{"caller_not_read", "caller_read_once", "read_gap"}, c.Reason):
		return []problemLabels{{class: "feed", condition: c.Reason}}
	}
	return []problemLabels{{class: "fault", condition: c.Reason, arr: string(c.Arr)}}
}

// activeProblems are the page's problem_active series at 1. A feed series's
// caller is left out: every caller's series reads the one indexer component.
func (pg metricsPage) activeProblems() []problemLabels {
	var out []problemLabels
	for _, s := range pg {
		if s.name == seriesProblem && s.value == 1 {
			out = append(out, problemLabels{class: s.labels["class"], condition: s.labels["condition"], arr: s.labels["arr"], secret: s.labels["secret"]})
		}
	}
	return out
}

// wantAgreement fails t unless the UI's reads and /metrics agree both ways:
// each Failing component's series is at 1 and each problem series at 1 has
// its Failing component, and each copy the UI shows with an alerted action
// exports its finding at 1 (none when the baseline forfeited it) and no
// finding is at 1 that no shown copy holds.
func (p *passHarness) wantAgreement(t *testing.T, owner credential, what string) {
	t.Helper()
	var h wire.Health
	p.readAPI(t, owner, "/api/v1/health", &h)
	lib := p.libraryCopies(t, owner)
	ignored := p.filters(t, owner).Filters.Ignore
	pg := p.scrape(t)

	active := pg.activeProblems()
	var failing []problemLabels
	for i := range h.Components {
		c := &h.Components[i]
		if c.State != wire.HealthFailing {
			continue
		}
		for _, want := range p.failingSeries(t, owner, c) {
			failing = append(failing, want)
			if !slices.Contains(active, want) {
				t.Errorf("%s: %s is Failing (%s %s) but no problem series %+v is at 1", what, c.ID, c.Reason, c.Condition, want)
			}
		}
	}
	for _, s := range active {
		if !slices.Contains(failing, s) {
			t.Errorf("%s: problem series %+v is at 1 but no component the UI shows Failing reports it", what, s)
		}
	}

	findings := pg.releaseFindings()
	shown := map[string]bool{}
	for _, c := range lib {
		key := fmt.Sprintf("%s/%d", c.Arr, c.ALID)
		s, exported := findings[key]
		if !alerted(string(c.Action)) || slices.Contains(ignored, wire.SafeInt(c.ALID)) {
			continue
		}
		shown[key] = true
		switch {
		case c.Baseline && exported:
			t.Errorf("%s: %s's finding was forfeited at the baseline, but exports %v", what, key, s.value)
		case !c.Baseline && (!exported || s.value != 1):
			t.Errorf("%s: the UI shows %s with %s, but its finding exports %v (present %t)", what, key, c.Action, s.value, exported)
		}
	}
	for key, s := range findings {
		if s.value == 1 && !shown[key] {
			t.Errorf("%s: the finding of %s is at 1, but the UI shows no alerted copy there", what, key)
		}
	}
}

// failingIn fails t unless the health read shows component id Failing with
// reason, so a scenario cannot pass because nothing failed.
func (p *passHarness) failingIn(t *testing.T, owner credential, id, reason string) {
	t.Helper()
	p.stateIn(t, owner, id, wire.HealthFailing, reason)
}

// stateIn fails t unless /api/v1/health shows id in state with reason.
func (p *passHarness) stateIn(t *testing.T, owner credential, id string, state wire.HealthState, reason string) {
	t.Helper()
	var h wire.Health
	p.readAPI(t, owner, "/api/v1/health", &h)
	if c, ok := component(&h, id); !ok || c.State != state || c.Reason != reason {
		t.Fatalf("%s = %+v (found %t), want %s %s", id, c, ok, state, reason)
	}
}

// TestUIAndAlertsAgree runs the health scenarios of the end-to-end flows and
// every copy state of the facts library, and checks after each pass that
// what the UI shows Failing or alerted is exactly what /metrics exports.
func TestUIAndAlertsAgree(t *testing.T) {
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys, expectedCallers: []settings.ExpectedCaller{
		{Arr: "sonarr", Route: settings.RouteDirect, EnvKey: true},
		{Arr: "radarr", Route: settings.RouteDirect, EnvKey: true},
	}}
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, o)
	owner := p.ownerSession(t, time.Now())
	serveFactsLibrary(t, up, p.clock.now(), false)
	full := func(t *testing.T) {
		t.Helper()
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
	}
	curate := func(id int, group string) {
		up.editEntry(id, p.clock.now(), func(e *seadex.Entry) {
			b := &e.Torrents[0]
			b.ReleaseGroup, b.URL = group, fmt.Sprintf("https://nyaa.si/view/%d", 9000+id)
			b.Files[0].Name = fmt.Sprintf("Series %d - 01 [%s].mkv", id, group)
		})
	}

	t.Run("the baseline", func(t *testing.T) {
		full(t)
		p.wantAgreement(t, owner, "after the first full check")
	})
	t.Run("findings after the baseline, one of them ignored", func(t *testing.T) {
		curate(1, "Newer")
		curate(2, "Newer")
		full(t)
		p.wantAgreement(t, owner, "after SeaDex curated new bests")
		decodeAnswer[wire.IgnoreSaved](t, "PUT ignore", p.call(t, owner, http.MethodPut, "/api/v1/settings/filters/ignore/1", nil), http.StatusOK)
		p.wantAgreement(t, owner, "after series 1 was ignored")
	})
	t.Run("SeaDex down", func(t *testing.T) {
		up.failLists(http.StatusInternalServerError, 0, 0)
		full(t)
		p.wantAgreement(t, owner, "after one failed catalogue fetch")
		full(t)
		p.failingIn(t, owner, "seadex", "fetch_failed")
		p.wantAgreement(t, owner, "after two failed catalogue fetches")
		up.failLists(0, 0, 0)
		full(t)
		p.wantAgreement(t, owner, "after SeaDex recovered")
	})
	t.Run("a Sonarr walk that fails", func(t *testing.T) {
		up.failSonarrList(http.StatusInternalServerError, "database is locked")
		full(t)
		p.failingIn(t, owner, "arr:sonarr", "walk_failed")
		p.wantAgreement(t, owner, "while Sonarr's walk fails")
		up.failSonarrList(0, "")
		full(t)
		p.wantAgreement(t, owner, "after Sonarr recovered")
	})
	t.Run("a Sonarr walk that lists nothing", func(t *testing.T) {
		up.mu.Lock()
		listed := slices.Clone(up.series)
		up.mu.Unlock()
		up.setSeries()
		full(t)
		p.wantAgreement(t, owner, "after one empty list")
		full(t)
		p.failingIn(t, owner, "arr:sonarr", "walk_empty")
		p.wantAgreement(t, owner, "after two empty lists")
		up.setSeries(listed...)
		full(t)
		p.wantAgreement(t, owner, "after Sonarr listed its series again")
	})
	t.Run("a rejected mapping release", func(t *testing.T) {
		up.mu.Lock()
		doc, tag := up.mappingDoc, up.mappingTag
		up.mappingDoc, up.mappingTag = []byte("not an animap document"), "rejected"
		up.mu.Unlock()
		for i := 0; ; i++ {
			p.clock.advance(time.Hour)
			p.run(t.Context(), passes.KindQuick)
			p.wantAgreement(t, owner, fmt.Sprintf("after %d refused releases", i+1))
			var h wire.Health
			p.readAPI(t, owner, "/api/v1/health", &h)
			if c, _ := component(&h, "mapping"); c.State == wire.HealthFailing {
				break
			}
			if i == 12 {
				t.Fatalf("the mapping = %+v after %d refused releases, want Failing", h, i+1)
			}
		}
		up.mu.Lock()
		up.mappingDoc, up.mappingTag = doc, tag
		up.mu.Unlock()
		full(t)
		p.wantAgreement(t, owner, "after the kept release was the latest again")
	})
	t.Run("a refused Prowlarr key waits", func(t *testing.T) {
		curate(3, "Newer")
		up.failProwlarr(http.StatusUnauthorized)
		full(t)
		p.stateIn(t, owner, "prowlarr:nyaa", wire.HealthDegraded, "credential_wait")
		p.stateIn(t, owner, "credentials", wire.HealthDegraded, "credential_wait")
		p.wantAgreement(t, owner, "while Prowlarr's key waits after a refusal")
		up.failProwlarr(0)
		full(t)
		p.wantAgreement(t, owner, "after Prowlarr would accept the key again")
	})
	t.Run("a feed nobody reads", func(t *testing.T) {
		p.clock.advance(24 * time.Hour)
		ctx, stop := context.WithCancel(t.Context())
		stop()
		if err := p.c.indexer.sink.Run(ctx, func() {}); err != nil {
			t.Fatalf("sink run: %v", err)
		}
		p.failingIn(t, owner, "indexer", "caller_not_read")
		p.wantAgreement(t, owner, "after a day with no read")
	})
}
