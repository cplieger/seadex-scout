package main

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// conditionLabels are the labels of one seadex_scout_condition series.
type conditionLabels struct{ code, id string }

// failingSeries are the condition series a Failing component holds at
// 1, none for the components another series reports: the scout's clocks,
// and a Prowlarr scope's key turned off, which its secret's series reports.
// The credentials component holds one secret_rejected series per key turned
// off, a lasting condition the series of its code, and every other Failing
// reason the series of that reason, each naming its arr.
func (p *passHarness) failingSeries(t *testing.T, owner credential, c *wire.Component) []conditionLabels {
	t.Helper()
	switch {
	case c.Kind == wire.ComponentScout && c.Reason != "pass_failed",
		c.Kind == wire.ComponentProwlarr:
		return nil
	case c.Kind == wire.ComponentCredentials:
		var d wire.ComponentDetail
		p.readAPI(t, owner, "/api/status/components/credentials", &d)
		var out []conditionLabels
		for i := range d.Credentials.Secrets {
			if s := &d.Credentials.Secrets[i]; s.Verdict == wire.KeyCredentialDisabled {
				out = append(out, conditionLabels{code: "secret_rejected", id: string(secretNamed(s))})
			}
		}
		return out
	}
	return []conditionLabels{{code: cmp.Or(c.Condition, c.Reason), id: string(c.Arr)}}
}

// activeConditions are the page's condition series at 1.
func (pg metricsPage) activeConditions() []conditionLabels {
	var out []conditionLabels
	for _, s := range pg {
		if s.name == seriesCondition && s.value == 1 {
			out = append(out, conditionLabels{code: s.labels["code"], id: s.labels["id"]})
		}
	}
	return out
}

// wantAgreement fails t unless the UI's reads and /metrics agree both ways:
// each Failing component's series is at 1 and each condition series at 1 has
// its Failing component, and each copy the UI shows with an alerted action
// exports its finding at 1 (none when the baseline forfeited it) and no
// finding is at 1 that no shown copy holds.
func (p *passHarness) wantAgreement(t *testing.T, owner credential, what string) {
	t.Helper()
	var h status.Status
	p.readAPI(t, owner, "/api/status", &h)
	lib := p.libraryCopies(t, owner)
	ignored := p.filters(t, owner).Value.Ignore
	pg := p.scrape(t)

	active := pg.activeConditions()
	var failing []conditionLabels
	for i := range h.Components {
		c := &h.Components[i]
		if c.State != wire.HealthFailing {
			continue
		}
		for _, want := range p.failingSeries(t, owner, c) {
			failing = append(failing, want)
			if !slices.Contains(active, want) {
				t.Errorf("%s: %s is Failing (%s %s) but no condition series %+v is at 1", what, c.ID, c.Reason, c.Condition, want)
			}
		}
	}
	for _, s := range active {
		if !slices.Contains(failing, s) {
			t.Errorf("%s: condition series %+v is at 1 but no component the UI shows Failing reports it", what, s)
		}
	}

	// The list of what is wrong says the same as the figures. The two clocks have figures of
	// their own, and an id of the store or of access stands in the list alone.
	var listed []conditionLabels
	for _, c := range h.Conditions.Conditions {
		if err := status.Codes().Check(health.Condition{Code: string(c.Code), ID: c.ID, Level: c.Level, Since: c.Since, Seen: c.Seen, Facts: c.Facts}); err != nil {
			t.Errorf("%s: GET /api/status: %v", what, err)
		}
		l := conditionLabels{code: string(c.Code)}
		if l.code == status.DeadlinePassed || l.code == status.FullCheckStale {
			continue
		}
		if l.id = c.ID; !slices.ContainsFunc(active, func(a conditionLabels) bool { return a == l }) {
			l.id = ""
		}
		listed = append(listed, l)
		if !slices.Contains(active, l) {
			t.Errorf("%s: GET /api/status has the condition %s %s and no series of it is at 1", what, c.Code, c.ID)
		}
	}
	for _, s := range active {
		if !slices.Contains(listed, s) {
			t.Errorf("%s: condition series %+v is at 1 and GET /api/status does not list it", what, s)
		}
	}

	findings := pg.releaseFindings()
	shown := map[string]bool{}
	for _, c := range lib {
		key := fmt.Sprintf("%s/%d", c.Arr, c.ALID)
		s, exported := findings[key]
		if !alerted(string(c.Action)) || slices.Contains(ignored, settings.AniListID(c.ALID)) {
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

// stateIn fails t unless /api/status shows id in state with reason.
func (p *passHarness) stateIn(t *testing.T, owner credential, id string, state wire.HealthState, reason string) {
	t.Helper()
	var h status.Status
	p.readAPI(t, owner, "/api/status", &h)
	if c, ok := component(&h, id); !ok || c.State != state || c.Reason != reason {
		t.Fatalf("%s = %+v (found %t), want %s %s", id, c, ok, state, reason)
	}
}

// TestUIAndAlertsAgree runs the health scenarios of the end-to-end flows and
// every copy state of the facts library, and checks after each pass that
// what the UI shows Failing or alerted is exactly what /metrics exports.
func TestUIAndAlertsAgree(t *testing.T) {
	t.Parallel()
	keys := harnessKeys
	keys.feedKey = "test-key"
	o := harnessOptions{feed: true, keys: &keys}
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
		decodeAnswer[wire.IgnoreSaved](t, "PUT ignore", p.call(t, owner, http.MethodPost, "/api/entries/1/ignore", nil), http.StatusOK)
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
		p.failingIn(t, owner, "arr:sonarr", "arr_unavailable")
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
			var h status.Status
			p.readAPI(t, owner, "/api/status", &h)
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
	t.Run("a feed whose only key is revoked", func(t *testing.T) {
		keys := decodeAnswer[wire.FeedKeys](t, "GET feed keys", p.call(t, owner, http.MethodGet, "/api/feed/keys/all", nil), http.StatusOK).Keys
		for i := range keys {
			decodeAnswer[wire.FeedKey](t, "revoke", p.call(t, owner, http.MethodDelete, feedKeyPath(uint64(keys[i].ID)), nil), http.StatusOK)
		}
		if err := observeFeed(t.Context(), &p.deps.schema, p.c.db.db, p.c.indexer.facts, p.c.fetch.calls, p.clock.now()); err != nil {
			t.Fatal(err)
		}
		p.failingIn(t, owner, "indexer", "no_feed_key")
		p.wantAgreement(t, owner, "after the only feed key was revoked")
	})
}
