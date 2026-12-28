package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sse/v2/ssetest"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/live"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

type keepPrincipal struct{}

func (keepPrincipal) Recheck(_ context.Context, p access.Principal) (access.Principal, error) {
	return p, nil
}

// capRig is the product server over a real live feed, served over TLS, with
// the owner's credentials.
type capRig struct {
	feed  *live.Live
	srv   *httptest.Server
	creds *credentials
}

func newCapRig(t *testing.T) *capRig {
	t.Helper()
	creds := mustCredentials(t)
	l, err := live.New(live.Config{
		Log: slog.New(slog.DiscardHandler), Recheck: keepPrincipal{},
		StoreFacts: func() healthstate.StoreFacts { return healthstate.StoreFacts{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	l.SetEpoch("epoch")
	s, _ := testServer(t, &Config{Log: slog.New(slog.DiscardHandler), Deps: Deps{Live: l}, Auth: creds.tree()})
	srv := httptest.NewTLSServer(s.Handler())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = l.Shutdown(ctx)
		srv.Close()
	})
	return &capRig{feed: l, srv: srv, creds: creds}
}

// capStream is one connect to GET /api/v1/events.
type capStream struct {
	resp   *http.Response
	frames <-chan ssetest.Frame
	cancel context.CancelFunc
}

// connect opens the event stream as as; a refused connect's body is read
// whole and closed.
func (rig *capRig) connect(t *testing.T, as caller) *capStream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.srv.URL+wirespec.Prefix+"/events", http.NoBody)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Host = "192.0.2.10:9118"
	as(req)
	resp, err := rig.srv.Client().Do(req) //nolint:bodyclose // closed by capStream.close, which t.Cleanup runs
	if err != nil {
		cancel()
		t.Fatalf("GET /events: %v", err)
	}
	s := &capStream{resp: resp, cancel: cancel}
	t.Cleanup(s.close)
	if resp.StatusCode != http.StatusOK {
		return s
	}
	frames := make(chan ssetest.Frame, 16)
	s.frames = frames
	go func() {
		defer close(frames)
		fr := ssetest.NewFrameReader(resp.Body)
		for {
			got, err := fr.Read(1)
			if err != nil {
				return
			}
			frames <- got[0]
		}
	}()
	return s
}

func (s *capStream) close() {
	s.cancel()
	_ = s.resp.Body.Close()
}

// open is connect failing t unless the stream opened.
func (rig *capRig) open(t *testing.T, as caller) *capStream {
	t.Helper()
	s := rig.connect(t, as)
	if s.resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(s.resp.Body)
		t.Fatalf("GET /events = %d %s, want an open stream", s.resp.StatusCode, body)
	}
	return s
}

// openN opens n streams as as.
func (rig *capRig) openN(t *testing.T, n int, as caller) []*capStream {
	t.Helper()
	out := make([]*capStream, n)
	for i := range out {
		out[i] = rig.open(t, as)
	}
	return out
}

// wantHeldLimit fails t unless s was refused 429 held_limit in the envelope
// with the catalog's remediation, before any stream byte.
func wantHeldLimit(t *testing.T, s *capStream) {
	t.Helper()
	if s.resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("GET /events = %d %s, want 429 held_limit", s.resp.StatusCode, s.resp.Header.Get("Content-Type"))
	}
	body, err := io.ReadAll(s.resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	env, err := httpwire.DecodeEnvelope(body)
	if err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	spec, _ := wirespec.Catalog.Lookup(wire.CodeHeldLimit)
	if env.Code != wire.CodeHeldLimit || env.Remediation != spec.Remediation || spec.Remediation == "" {
		t.Errorf("envelope %+v, want held_limit with the catalog's remediation %q", env, spec.Remediation)
	}
}

// wantRunProgress fails t unless every stream in ss receives the next
// run_progress frame within a second.
func wantRunProgress(t *testing.T, ss []*capStream) {
	t.Helper()
	for i, s := range ss {
		timer := time.NewTimer(time.Second)
		for got := false; !got; {
			select {
			case f, ok := <-s.frames:
				if !ok {
					t.Fatalf("stream %d ended before the run_progress frame", i)
				}
				var c wire.Changed
				got = f.Event == wirespec.EventChanged && json.Unmarshal([]byte(f.Data), &c) == nil &&
					len(c.Kinds) == 1 && c.Kinds[0] == wire.KindRunProgress
			case <-timer.C:
				t.Fatalf("stream %d received no run_progress frame within a second", i)
			}
		}
		timer.Stop()
	}
}

// opensWithin reports whether a connect as as opens within d; a stream
// whose count is given back after its connection ends may open a moment
// later.
func (rig *capRig) opensWithin(t *testing.T, d time.Duration, as caller) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		s := rig.connect(t, as)
		if s.resp.StatusCode == http.StatusOK {
			return true
		}
		s.close()
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamCapPerCredential(t *testing.T) {
	rig := newCapRig(t)
	session := rig.creds.ownerCaller(t)
	held := rig.openN(t, streamsPerCredential, session)

	wantHeldLimit(t, rig.connect(t, session))
	rig.feed.Notify(wire.KindRunProgress)
	wantRunProgress(t, held)

	t.Run("another credential opens", func(t *testing.T) {
		rig.open(t, rig.creds.ownerCaller(t)).close()
		key, _ := rig.creds.bearer(t, time.Time{}, wirespec.ScopeRead)
		rig.open(t, key).close()
	})
	t.Run("closing one lets the next open", func(t *testing.T) {
		held[0].close()
		if !rig.opensWithin(t, 2*time.Second, session) {
			t.Fatal("no stream opened after one of the 16 closed")
		}
		wantHeldLimit(t, rig.connect(t, session))
	})
}

func TestStreamCapInTotal(t *testing.T) {
	rig := newCapRig(t)
	var held []*capStream
	for range streamsInTotal / streamsPerCredential {
		held = append(held, rig.openN(t, streamsPerCredential, rig.creds.ownerCaller(t))...)
	}

	key, _ := rig.creds.bearer(t, time.Time{}, wirespec.ScopeRead)
	wantHeldLimit(t, rig.connect(t, key))
	wantHeldLimit(t, rig.connect(t, rig.creds.ownerCaller(t)))
	rig.feed.Notify(wire.KindRunProgress)
	wantRunProgress(t, held)

	held[len(held)-1].close()
	if !rig.opensWithin(t, 2*time.Second, key) {
		t.Fatal("no stream opened after one of the 64 closed")
	}
}
