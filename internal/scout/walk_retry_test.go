package scout

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/notify"
	"github.com/cplieger/seadex-scout/internal/state"
)

// startingSonarr refuses the first refusals walks with err, as an arr still
// starting does, then answers every walk as pass.
type startingSonarr struct {
	pass     arrwalk.SonarrPass
	err      error
	refusals int
	pins     int
}

func (s *startingSonarr) Pin(context.Context) (arrwalk.SonarrPass, error) {
	s.pins++
	if s.pins <= s.refusals {
		return nil, s.err
	}
	return s.pass, nil
}

// refusedPinError is the error the real Sonarr client's Pin returns, on one
// attempt, from a port nothing listens on.
func refusedPinError(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	c, err := sonarr.New("http://"+addr, masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	defer c.Close()
	_, err = c.Pin(t.Context())
	if err == nil {
		t.Fatal("Pin answered from a closed port, want a refusal")
	}
	return err
}

// walkRetryScout is a Scout whose one Sonarr is arr and whose reconcile, once
// the walk reads, compares the Frieren catalogue to completion.
func walkRetryScout(logger *slog.Logger, arr *startingSonarr, retry bool) *Scout {
	return New(&Deps{
		Logger:       logger,
		Store:        &fakeStore{st: state.State{Mapping: frierenMappingCache()}},
		Library:      arrwalk.NewWalker(&arrwalk.Config{Sonarr: arr, Logger: scoutTestLogger()}),
		Mapping:      fakeMapping{},
		SeaDex:       &fakeSeaDex{entries: seadexFrierenEntry()},
		Matcher:      match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger()}),
		Comparer:     compare.New(compare.Config{}),
		Notifier:     notify.NewNotifier(logger, nil),
		PollInterval: 15 * time.Minute,
		RetryWalks:   retry,
	})
}

// TestReconcileRetriesATransientWalkFailure pins the scout's half of the walk
// retry: with RetryWalks a full pass whose arr answers within the walk's
// retries is healthy, and without it the pass reads once. Which failures the
// walker reads again, and how often, is arrwalk's to pin.
func TestReconcileRetriesATransientWalkFailure(t *testing.T) {
	refused := refusedPinError(t)
	cases := []struct {
		name     string
		refusals int
		retry    bool
		healthy  bool
		walks    int
		waited   time.Duration
	}{
		{name: "answers after two refusals", refusals: 2, retry: true, healthy: true, walks: 3, waited: 45 * time.Second},
		{name: "refuses through every retry", refusals: 6, retry: true, walks: 6, waited: 7*time.Minute + 45*time.Second},
		{name: "an outside scheduler", refusals: 1, walks: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logger, recorder := capture.New()
				arr := &startingSonarr{pass: frierenSonarr(), err: refused, refusals: tc.refusals}
				s := walkRetryScout(logger, arr, tc.retry)
				start := time.Now()

				healthy := s.Cycle(t.Context())

				if healthy != tc.healthy {
					t.Errorf("Cycle healthy = %t, want %t", healthy, tc.healthy)
				}
				if got := time.Since(start); got != tc.waited {
					t.Errorf("the pass waited %s, want %s", got, tc.waited)
				}
				if arr.pins != tc.walks {
					t.Errorf("walks = %d, want %d", arr.pins, tc.walks)
				}
				wantErrors, wantComplete := 1, 0
				if tc.healthy {
					wantErrors, wantComplete = 0, 1
				}
				if n := recorder.CountExact("library walk failed; cycle unhealthy"); n != wantErrors {
					t.Errorf("walk-failure ERROR count = %d, want %d", n, wantErrors)
				}
				if n := recorder.CountExact("cycle complete"); n != wantComplete {
					t.Errorf("'cycle complete' count = %d, want %d", n, wantComplete)
				}
			})
		})
	}
}

// TestShutdownDuringAWalkRetryEndsThePass pins that the wait before a retry
// ends with the context: the pass stops at once as a shutdown during the walk,
// never as a failed walk.
func TestShutdownDuringAWalkRetryEndsThePass(t *testing.T) {
	refused := refusedPinError(t)
	synctest.Test(t, func(t *testing.T) {
		logger, recorder := capture.New()
		arr := &startingSonarr{pass: frierenSonarr(), err: refused, refusals: 6}
		s := walkRetryScout(logger, arr, true)
		ctx, cancel := context.WithCancel(t.Context())
		start := time.Now()
		healthy := make(chan bool)
		go func() { healthy <- s.Cycle(ctx) }()
		synctest.Wait()
		cancel()

		if !<-healthy {
			t.Error("Cycle healthy = false, want true: a shutdown is not an ingest fault")
		}
		if got := time.Since(start); got != 0 {
			t.Errorf("the pass waited %s after the shutdown, want 0", got)
		}
		if arr.pins != 1 {
			t.Errorf("walks = %d, want 1", arr.pins)
		}
		if n := recorder.CountExact("cycle interrupted by shutdown during library walk"); n != 1 {
			t.Errorf("shutdown WARN count = %d, want 1", n)
		}
		if n := recorder.CountExact("library walk failed; cycle unhealthy"); n != 0 {
			t.Errorf("walk-failure ERROR count = %d, want 0", n)
		}
	})
}
