package healthmark_test

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthmark"
)

// turn beats lp after every tick of its C until ctx ends, as an idle
// event-driven loop does.
func turn(ctx context.Context, lp *health.Loop) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-lp.C():
				lp.Beat()
			}
		}
	}()
}

func mustLoop(t *testing.T, s *healthmark.Status, id healthmark.LoopID, lease health.Lease) *health.Loop {
	t.Helper()
	lp, err := s.Loop(id, lease)
	if err != nil {
		t.Fatalf("Loop(%s): %v", id, err)
	}
	return lp
}

// A stopped loop fails /healthz naming that loop alone while the others
// beat, so the reasons say which loop to look at.
func TestStoppedLoopNamesItself(t *testing.T) {
	rec := capture.Default(t)
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		watch := mustLoop(t, s, healthmark.LoopArrWatch, health.Lease{Interval: time.Minute, Cycles: 3})
		tele := mustLoop(t, s, healthmark.LoopFeed, health.Lease{Interval: 2 * time.Second, Cycles: 15})
		start(t, s)
		s.Ready()
		watchCtx, stopWatch := context.WithCancel(t.Context())
		turn(watchCtx, watch)
		turn(t.Context(), tele)
		advance(2 * time.Minute)
		if code, b := healthz(t, s); code != http.StatusOK {
			t.Fatalf("every loop beating: %d %+v, want 200", code, b)
		}

		stopWatch()
		advance(2 * time.Minute)
		if code, _ := healthz(t, s); code != http.StatusOK {
			t.Errorf("the arr watch stopped within its 3-minute lease: %d, want 200", code)
		}
		advance(time.Minute + 2*tick)
		code, b := healthz(t, s)
		if want := []string{loopSentences[healthmark.LoopArrWatch]}; code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, want) {
			t.Errorf("the arr watch stopped past its lease: %d %v, want 503 %v", code, b.Reasons, want)
		}
	})
	if n := rec.Count("health.loop.stalled"); n != 1 {
		t.Errorf("%d health.loop.stalled records, want one, for the arr watch: %v", n, rec.Messages())
	}
}

// A per-pass loop never reads its C: it fails once its lease passes with
// no pass ended, and holds again at the next pass's end.
func TestPerPassLoopFailsOnceItsLeasePasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		lease := health.Lease{Interval: time.Hour, Cycles: 1, Timeout: 30 * time.Minute, Attempts: 1}
		pass := mustLoop(t, s, healthmark.LoopPasses, lease)
		start(t, s)
		s.Ready()
		advance(time.Minute)
		pass.Beat()

		advance(lease.Duration() - 2*tick)
		if code, b := healthz(t, s); code != http.StatusOK {
			t.Errorf("within the lease: %d %+v, want 200", code, b)
		}
		advance(4 * tick)
		code, b := healthz(t, s)
		if want := []string{loopSentences[healthmark.LoopPasses]}; code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, want) {
			t.Errorf("no pass ended within the lease: %d %v, want 503 %v", code, b.Reasons, want)
		}
		pass.Beat()
		advance(tick)
		if code, b := healthz(t, s); code != http.StatusOK {
			t.Errorf("after the next pass ended: %d %+v, want 200", code, b)
		}
	})
}

// A store that cannot open fails the verdict the owner sets, so the image's
// probe and Fresh read it, not only its own check; nothing clears it.
func TestMarkerReasons(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := running(t)
		if !healthmark.Verdict(s) {
			t.Fatal("ready with no reason: the verdict is unhealthy")
		}
		s.SetStoreUnavailable(healthmark.ClassUnreadable)
		advance(tick)
		if healthmark.Verdict(s) {
			t.Error("store_unreadable standing: the verdict stayed healthy")
		}
		if got, want := failing(s), []string{unavailableSentence(healthmark.ClassUnreadable)}; !slices.Equal(got, want) {
			t.Errorf("failing checks %v, want %v", got, want)
		}
		advance(3 * tick)
		if healthmark.Verdict(s) {
			t.Error("store_unreadable cleared itself")
		}
	})
}

// /healthz answers 503 from New until Ready and again from Close: the
// listener binds before Ready, and drains after Close.
func TestReadyAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		start(t, s)
		advance(tick)
		if code, b := healthz(t, s); code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{statusSentence}) {
			t.Errorf("before Ready: %d %+v, want 503 [%q]", code, b, statusSentence)
		}
		s.Ready()
		advance(tick)
		if code, b := healthz(t, s); code != http.StatusOK || b.Status != "ok" {
			t.Fatalf("after Ready with no reason: %d %+v, want 200 {status: ok}", code, b)
		}

		s.Close()
		if code, b := healthz(t, s); code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{statusSentence}) {
			t.Errorf("after Close: %d %+v, want 503 [%q]", code, b, statusSentence)
		}
		s.Ready()
		advance(3 * tick)
		if healthmark.Verdict(s) {
			t.Error("the owner set a healthy verdict after Close")
		}
		if code, _ := healthz(t, s); code != http.StatusServiceUnavailable {
			t.Errorf("Ready after Close: %d, want 503 (the drain is for good)", code)
		}
		s.SetStoreUnavailable(healthmark.ClassUnreadable)
		if _, b := healthz(t, s); !slices.Equal(b.Reasons, []string{statusSentence, unavailableSentence(healthmark.ClassUnreadable)}) {
			t.Errorf("a reason set after Close: reasons %v, want the status's sentence then the reason's", b.Reasons)
		}
	})
}

// Ending Run's context drains first, so the shutdown never reads healthy
// for the owner's lease.
func TestRunEndDrainsFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		stop := start(t, s)
		s.Ready()
		advance(tick)
		stop()
		synctest.Wait()
		if healthmark.Verdict(s) {
			t.Error("after Run's context ended: the verdict is still healthy")
		}
		if code, b := healthz(t, s); code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{statusSentence}) {
			t.Errorf("after Run's context ended: %d %+v, want 503 [%q]", code, b, statusSentence)
		}
	})
}

// A ready Status whose owner never ran never reads healthy: its registered
// loops, never armed, name themselves, and with none the owner is named.
func TestNoOwnerFailsNamingItsLoops(t *testing.T) {
	s := healthmark.New()
	mustLoop(t, s, healthmark.LoopArrWatch, health.Lease{Interval: time.Minute, Cycles: 3})
	s.Ready()
	if code, b := healthz(t, s); code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{loopSentences[healthmark.LoopArrWatch]}) {
		t.Errorf("ready with a loop and no owner running: %d %+v, want 503 [%q]", code, b, loopSentences[healthmark.LoopArrWatch])
	}
	bare := healthmark.New()
	bare.Ready()
	if code, b := healthz(t, bare); code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{statusSentence}) {
		t.Errorf("ready with no loop and no owner running: %d %+v, want 503 [%q]", code, b, statusSentence)
	}
}

// /healthz serves the verdict the owner sets: in the first seconds, between
// Ready and the owner's next set, the daemon is still starting, and it answers
// 200 once that set lands, within one tick.
func TestHealthzServesTheOwnersVerdict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		watch := mustLoop(t, s, healthmark.LoopArrWatch, health.Lease{Interval: time.Minute, Cycles: 3})
		start(t, s)
		turn(t.Context(), watch)
		advance(tick / 2)
		s.Ready()
		if code, b := healthz(t, s); healthmark.Verdict(s) || code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{statusSentence}) {
			t.Errorf("right after Ready, before the owner's next set: verdict %t, %d %+v, want unhealthy and 503 [%q]", healthmark.Verdict(s), code, b, statusSentence)
		}
		advance(tick)
		if code, b := healthz(t, s); !healthmark.Verdict(s) || code != http.StatusOK {
			t.Errorf("one tick after Ready: verdict %t, %d %+v, want healthy and 200", healthmark.Verdict(s), code, b)
		}
	})
}

// An owner that stopped setting while the daemon runs fails naming
// itself once its lease passes.
func TestStoppedOwnerNamesItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			healthmark.RunOwnerOnly(ctx, s)
		}()
		s.Ready()
		advance(tick)
		if code, b := healthz(t, s); code != http.StatusOK {
			t.Fatalf("owner running: %d %+v, want 200", code, b)
		}
		stop()
		<-done
		advance(4 * tick)
		if code, b := healthz(t, s); code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{ownerSentence}) {
			t.Errorf("owner stopped past its lease: %d %+v, want 503 [%q]", code, b, ownerSentence)
		}
	})
}

// A loop is registered before the owner runs, once per id.
func TestLoopRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		lease := health.Lease{Interval: time.Minute, Cycles: 3}
		mustLoop(t, s, healthmark.LoopStoreCare, lease)
		if _, err := s.Loop(healthmark.LoopStoreCare, lease); err == nil {
			t.Error("a second Loop(store_care): nil error")
		}
		start(t, s)
		if _, err := s.Loop(healthmark.LoopArrWatch, lease); err == nil {
			t.Error("Loop after Run: nil error")
		}
	})
}
