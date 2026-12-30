package passes_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// waitTimeout bounds every wait on a real socket, which synctest cannot drive.
const waitTimeout = 10 * time.Second

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(waitTimeout):
		t.Fatalf("timed out after %v waiting for %s", waitTimeout, what)
		var zero T
		return zero
	}
}

// serve listens on a trigger socket under a fresh directory and serves ex on
// it until the test ends. Not parallel: trigger.Listen swaps the process umask.
func serve(t *testing.T, ex *passes.Executor) string {
	t.Helper()
	sock := filepath.Join(shortDir(t), "run", "trigger.sock")
	ln, err := passes.ListenTrigger(sock)
	if err != nil {
		t.Fatalf("ListenTrigger(%q) = %v", sock, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- ex.Serve(ctx, ln) }()
	startExecutor(t, ex)
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve = %v, want nil after the context ended", err)
		}
	})
	return sock
}

type submitted struct {
	err error
	ev  trigger.Event
}

// shortDir is a directory whose sockets' paths fit a socket's address, which
// one named after its test may not.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestListenTriggerIsOwnerOnly(t *testing.T) {
	sock := filepath.Join(shortDir(t), "run", "trigger.sock")
	ln, err := passes.ListenTrigger(sock)
	if err != nil {
		t.Fatalf("ListenTrigger(%q) = %v", sock, err)
	}
	defer func() { _ = ln.Close() }()
	dir, err := os.Stat(filepath.Dir(sock))
	if err != nil {
		t.Fatalf("stat run dir: %v", err)
	}
	if got := dir.Mode().Perm(); got != 0o700 {
		t.Errorf("run dir mode = %#o, want 0700", got)
	}
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("socket mode = %#o, want 0600", got)
	}
}

// TestListenTriggerRefusesAnUnsafeDir: a socket directory that already exists
// is proved owned, and refused as found, never chmodded to 0700.
func TestListenTriggerRefusesAnUnsafeDir(t *testing.T) {
	for _, tc := range []struct {
		dir  func(t *testing.T) string
		want error
		name string
	}{
		{name: "owned by another uid", want: filesafe.ErrNotOwned, dir: func(t *testing.T) string {
			if os.Geteuid() != 0 {
				t.Skip("chown to another uid needs root")
			}
			dir := runDir(t)
			if err := os.Chown(dir, 65534, 65534); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{name: "owned by root, unprivileged", want: filesafe.ErrNotOwned, dir: func(t *testing.T) string {
			if os.Geteuid() == 0 {
				t.Skip("root owns /")
			}
			return "/"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.dir(t)
			before, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}
			sock := filepath.Join(dir, "trigger.sock")
			ln, err := passes.ListenTrigger(sock)
			if err == nil {
				_ = ln.Close()
				t.Fatalf("ListenTrigger(%q) = nil, want %v", sock, tc.want)
			}
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), dir) {
				t.Errorf("ListenTrigger = %q, want %v and no path", err, tc.want)
			}
			if _, err := os.Lstat(sock); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("socket: %v, want none bound", err)
			}
			if after, err := os.Stat(dir); err != nil || after.Mode() != before.Mode() {
				t.Errorf("directory %v (%v), want it left at %v", after.Mode(), err, before.Mode())
			}
		})
	}
}

// runDir is an owner-only directory to put a socket in.
func runDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(shortDir(t), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPollDuringARunningPassGetsItsOwnResult(t *testing.T) {
	release := make(chan struct{})
	started := make(chan passes.Request, 4)
	ex := newExecutor(t, func(_ context.Context, req passes.Request) passes.Outcome {
		started <- req
		if req.Source == passes.SourceUI {
			<-release
			return passes.Outcome{OK: true}
		}
		return passes.Outcome{Reason: "the poll's own pass failed"}
	})
	sock := serve(t, ex)

	first := submit(t, ex, passes.KindQuick)
	recv(t, started, "the UI's pass to start")

	queued := make(chan struct{})
	done := make(chan submitted, 1)
	go func() {
		ev, err := trigger.Submit(context.Background(), sock, passes.Request{Kind: passes.KindQuick}, func(ev trigger.Event) {
			if ev.Kind == trigger.EventQueued {
				close(queued)
			}
		})
		done <- submitted{err: err, ev: ev}
	}()
	recv(t, queued, "the poll to be queued")
	close(release)

	got := recv(t, done, "the poll's result")
	if got.err != nil {
		t.Fatalf("trigger.Submit = %v, want nil", got.err)
	}
	if got.ev.OK || got.ev.Reason != "the poll's own pass failed" {
		t.Errorf("poll's final event = %+v, want its own failed run", got.ev)
	}
	req := recv(t, started, "the poll's pass to start")
	if req.Source != passes.SourcePoll || req.Kind != passes.KindQuick {
		t.Errorf("poll's request = %+v, want a quick check from poll", req)
	}
	if out := recv(t, first.Result(), "the UI's result"); !out.OK {
		t.Errorf("the UI's pass = %+v, want OK", out)
	}
}

func TestTriggerSocketRefusesUnknownKinds(t *testing.T) {
	var ran atomic.Int32
	ex := newExecutor(t, func(context.Context, passes.Request) passes.Outcome {
		ran.Add(1)
		return passes.Outcome{OK: true}
	})
	sock := serve(t, ex)

	for _, frame := range []any{
		map[string]string{"kind": "library"},
		map[string]string{"kind": "entry"},
		map[string]string{},
	} {
		ev, err := trigger.Submit(t.Context(), sock, frame, nil)
		if err != nil {
			t.Fatalf("trigger.Submit(%v) = %v, want a refusal event", frame, err)
		}
		if ev.OK {
			t.Errorf("trigger.Submit(%v) = %+v, want refused", frame, ev)
		}
	}
	if n := ran.Load(); n != 0 {
		t.Errorf("%d passes ran, want 0 for refused frames", n)
	}
}
