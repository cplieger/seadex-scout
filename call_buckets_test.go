package main

import (
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// callBuckets are upstream's stored call buckets.
func (p *passHarness) callBuckets(t harnessT, upstream string) []telemetry.CallBucket {
	t.Helper()
	var out []telemetry.CallBucket
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		out, err = p.deps.schema.telemetry.UpstreamCalls(r, upstream, p.clock.now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// calls is how many calls upstream's stored buckets count.
func (p *passHarness) calls(t harnessT, upstream string) int64 {
	t.Helper()
	var n int64
	for _, b := range p.callBuckets(t, upstream) {
		n += b.Calls
	}
	return n
}

func TestCallBuckets(t *testing.T) {
	t.Run("a pass writes each upstream's calls at its end", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		f.serve(t, up, p.clock.now())
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
			t.Fatalf("the full check failed: %+v", rep)
		}
		hour := p.clock.now().Truncate(time.Hour)
		for _, upstream := range []string{"seadex", "mapping", "arr:sonarr", "arr:radarr"} {
			got := p.callBuckets(t, upstream)
			if len(got) != 1 || got[0].Calls == 0 || !got[0].Hour.Equal(hour) {
				t.Errorf("%s buckets after the pass = %+v, want one at %v with its calls", upstream, got, hour)
			}
		}
	})
	t.Run("an upstream's status block reads its stored calls", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		f := skipFixture()
		f.serve(t, up, p.clock.now())
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
			t.Fatalf("the full check failed: %+v", rep)
		}
		owner := p.ownerSession(t, time.Now())
		for _, upstream := range []string{"seadex", "arr:sonarr"} {
			var d wire.HealthDetail
			p.readAPI(t, owner, "/api/v1/health/"+upstream, &d)
			stored := p.callBuckets(t, upstream)
			if d.Calls == nil || len(d.Calls.Buckets) != len(stored) || len(stored) == 0 || d.Calls.Buckets[0].Calls != wire.Count(stored[0].Calls) {
				t.Errorf("GET /api/v1/health/%s calls = %+v, want the stored %+v", upstream, d.Calls, stored)
			}
		}
	})
	t.Run("the hourly care and the shutdown write the calls between passes", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		up.setReads(fakeSonarr, nil)
		up.setReads(fakeRadarr, nil)
		p.watchRound(t)
		if n := p.calls(t, "arr:sonarr"); n != 0 {
			t.Fatalf("arr:sonarr calls stored before any flush = %d, want 0", n)
		}
		hourlyCare(t.Context(), p.c.db.db, p.c.calls, p.clock.now(), func() {})
		first := p.calls(t, "arr:sonarr")
		if first == 0 {
			t.Fatal("the hourly care stored no arr:sonarr call of the watch's tick")
		}
		before := len(sonarrWatchReads(up))
		p.watchRound(t)
		tick := int64(len(sonarrWatchReads(up)) - before)
		p.reopen(t, harnessOptions{})
		if n := p.calls(t, "arr:sonarr"); tick == 0 || n != first+tick {
			t.Errorf("arr:sonarr calls after a second tick of %d reads and a restart = %d, want %d", tick, n, first+tick)
		}
	})
	t.Run("the feed harvest's Prowlarr reads are calls of their scope", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{feed: true})
		serveFactsLibrary(t, up, p.clock.now(), false)
		p.run(t.Context(), passes.KindFull)
		// A best curated after the baseline is a title the harvest asks Prowlarr for.
		up.editEntry(1, p.clock.now(), func(e *seadex.Entry) {
			b := &e.Torrents[0]
			b.ReleaseGroup, b.URL = "Newer", "https://nyaa.si/view/9001"
			b.Files[0].Name = "Series 1 - 01 [Newer].mkv"
		})
		p.clock.advance(time.Hour)
		p.run(t.Context(), passes.KindFull)
		flushCalls(t.Context(), p.c.calls)
		if n := p.calls(t, "prowlarr:nyaa"); n < 1 {
			t.Errorf("prowlarr:nyaa calls = %d, want the harvest's reads", n)
		}
	})
	t.Run("AniList's client reports to the folder", func(t *testing.T) {
		up := newUpstreamFakes(t)
		p := newPassHarness(t, up, harnessOptions{})
		core := buildCore(t.Context(), &p.deps, p.c.calls, p.c.gates, &aniListBudget{})
		t.Cleanup(core.cleanup)
		_, _ = core.anilist.Fetch(t.Context(), 1)
		flushCalls(t.Context(), p.c.calls)
		if n := p.calls(t, "anilist"); n != 1 {
			t.Errorf("anilist calls = %d, want 1", n)
		}
	})
}

func sonarrWatchReads(up *upstreamFakes) []watchRead {
	var out []watchRead
	for _, r := range up.answeredWatchReads() {
		if r.Arr == fakeSonarr {
			out = append(out, r)
		}
	}
	return out
}
