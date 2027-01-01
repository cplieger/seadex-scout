//go:build seadex_scout_e2e

package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// testControlListenEnv is the loopback address of the e2e binary's control
// routes, kept off the web UI's port so no unauthenticated pass trigger sits on the UI
// tree; unset starts no control listener.
const testControlListenEnv = "SEADEX_SCOUT_TEST_CONTROL_LISTEN"

// e2eClock is the one clock compose reads and the control route advances.
var e2eClock = fakeup.NewClock()

// applyE2EHooks puts the daemon on e2eClock and every upstream the
// environment does not name on an in-process fake, so an e2e run never
// reaches SeaDex, AniList or GitHub.
func applyE2EHooks() error {
	testClock = e2eClock
	named := testDeps
	testDeps = func(d *composeDeps) {
		named(d)
		if os.Getenv(testSeaDexEnv) != "" && os.Getenv(testAniListEnv) != "" && os.Getenv(testAnimapEnv) != "" {
			return
		}
		fakes := fakeup.Start()
		if os.Getenv(testSeaDexEnv) == "" {
			d.upstream.seadex = fakes.SeaDex.URL()
		}
		if os.Getenv(testAniListEnv) == "" {
			d.upstream.anilist = fakes.AniList.URL()
		}
		if os.Getenv(testAnimapEnv) == "" {
			d.upstream.mapping.Base = fakes.Animap.URL()
			d.upstream.transport = fakes.Animap.Client().Transport
		}
		slog.Info("app.test_upstreams.started", "seadex", d.upstream.seadex, "anilist", d.upstream.anilist,
			"animap", d.upstream.mapping.Base)
	}
	return nil
}

// startTestControl serves fakeup's control routes on testControlListenEnv's
// address, running passes on ex. The returned func closes the listener. A
// bind failure logs one ERROR and serves nothing, like the trigger socket's.
func startTestControl(ctx context.Context, ex *passes.Executor) (stop func()) {
	addr := os.Getenv(testControlListenEnv)
	if addr == "" {
		return func() {}
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		slog.Error("app.test_control.unavailable", "detail", "the e2e control listener is unavailable, so no spec can start a pass or move the clock",
			"env", testControlListenEnv, "addr", addr, "error", err)
		return func() {}
	}
	srv := &http.Server{Handler: fakeup.ControlHandler(submitAndWait(ex), e2eClock), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if serr := srv.Serve(ln); !errors.Is(serr, http.ErrServerClosed) {
			slog.Error("app.test_control.stopped", "error", serr)
		}
	}()
	slog.Info("app.test_control.opened", "addr", ln.Addr().String())
	return func() { _ = srv.Close() }
}

// submitAndWait queues a pass of kind on ex the way poll does and waits for
// its outcome, or for the caller to leave.
func submitAndWait(ex *passes.Executor) fakeup.RunPass {
	return func(ctx context.Context, kind passes.Kind) (trigger.Result, error) {
		t, err := ex.Submit(passes.Request{Kind: kind, Source: passes.SourcePoll})
		if err != nil {
			return trigger.Result{}, err
		}
		select {
		case out := <-t.Result():
			return out, nil
		case <-ctx.Done():
			return trigger.Result{}, ctx.Err()
		}
	}
}
