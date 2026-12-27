// Package live is the change feed's browser half: the event stream every
// tab holds, its frames, and the streams' life bounded by their credential.
package live

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// recheckEvery is how often an open stream re-validates its principal.
const recheckEvery = 60 * time.Second

// The replay ring lets a short drop resume with no refetch; its
// TTL must clear the hub's floor of max(3 × keepalive, 15s) + 30s.
const (
	replayFrames = 256
	replayTTL    = 5 * time.Minute
)

// Only an owner session's stream subscribes to topicSession, the one topic
// a frame naming security_log is published on; every other stream is
// scoped to topicKey.
const (
	topicSession = "session"
	topicKey     = "key"
)

// Rechecker re-validates a stream's principal without writing activity.
type Rechecker interface {
	Recheck(ctx context.Context, p access.Principal) (access.Principal, error)
}

// Config is what [New] builds the feed from.
type Config struct {
	// Log receives the stream diagnostics; nil is slog.Default().
	Log *slog.Logger
	// Recheck re-validates every open stream once a minute.
	Recheck Rechecker
	// StoreFacts reads the store's in-memory health facts.
	StoreFacts func() healthstate.StoreFacts
}

// Live is the event stream's hub and the registry of its open streams.
type Live struct {
	hub     *sse.Hub
	log     *slog.Logger
	recheck Rechecker
	facts   func() healthstate.StoreFacts

	// mu guards sessions, keys, epoch, sent and closed.
	sessions map[string]map[*stream]struct{}
	keys     map[int64]map[*stream]struct{}
	epoch    string
	sent     healthstate.StoreFacts
	mu       sync.Mutex
	serving  sync.WaitGroup
	closed   bool
}

// stream is one open GET /api/v1/events.
type stream struct {
	cancel context.CancelFunc
}

// New builds the feed. It refuses a Config with no Recheck or StoreFacts.
func New(cfg Config) (*Live, error) {
	if cfg.Recheck == nil || cfg.StoreFacts == nil {
		return nil, errors.New("live: Config needs Recheck and StoreFacts")
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	hub, err := sse.New(sse.WithLogger(log), sse.WithReplay(replayFrames), sse.WithReplayTTL(replayTTL))
	if err != nil {
		return nil, err
	}
	return &Live{
		hub: hub, log: log, recheck: cfg.Recheck, facts: cfg.StoreFacts,
		sessions: map[string]map[*stream]struct{}{}, keys: map[int64]map[*stream]struct{}{},
	}, nil
}

// SetEpoch names the open store's epoch, which every frame carries; no
// frame is sent before it.
func (l *Live) SetEpoch(epoch [16]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch = wire.StoreEpoch(epoch)
}

// OnCommit sends the changed frame of one committed change; it never blocks.
// A change naming no kind sends nothing. A change naming security_log
// reaches session streams in full and every other stream, at the same rev,
// with its remaining kinds or not at all.
func (l *Live) OnCommit(c bolttable.Change) {
	kinds := kindsOfChange(c.Subjects)
	if len(kinds) == 0 {
		return
	}
	l.mu.Lock()
	epoch := l.epoch
	l.mu.Unlock()
	if epoch == "" {
		return
	}
	ch := wire.Changed{StoreEpoch: epoch, Kinds: kinds, Rev: wire.FromStore[wire.StoreSeq](c.Rev)}
	if !slices.Contains(kinds, wire.KindSecurityLog) {
		l.publish("", ch)
		return
	}
	l.publish(topicSession, ch)
	rest := slices.DeleteFunc(slices.Clone(kinds), func(k wire.ChangeKind) bool { return k == wire.KindSecurityLog })
	if len(rest) > 0 {
		ch.Kinds = rest
		l.publish(topicKey, ch)
	}
}

// StoreHealthChanged sends the store_health frame when the store's health
// facts differ from the ones the last frame followed. The read, the
// comparison and the send hold one lock, so two callers never send for one
// change and a late caller never sends facts older than the last frame's.
// StoreFacts must therefore never call into l.
func (l *Live) StoreHealthChanged() {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.facts()
	if sameFacts(&now, &l.sent) {
		return
	}
	l.sent = now
	if l.epoch == "" {
		return
	}
	l.publish("", wire.Changed{StoreEpoch: l.epoch, Kinds: []wire.ChangeKind{wire.KindStoreHealth}})
}

// RunProgress sends the run_progress frame: the executor's queue or its
// running pass's phase or step changed, which GET /api/v1/health's work reads.
func (l *Live) RunProgress() {
	l.mu.Lock()
	epoch := l.epoch
	l.mu.Unlock()
	if epoch == "" {
		return
	}
	l.publish("", wire.Changed{StoreEpoch: epoch, Kinds: []wire.ChangeKind{wire.KindRunProgress}})
}

// GateState sends the gate_state frame: an upstream gate's state changed, a
// hold's end passing included, which GET /api/v1/health's gates read.
func (l *Live) GateState() {
	l.mu.Lock()
	epoch := l.epoch
	l.mu.Unlock()
	if epoch == "" {
		return
	}
	l.publish("", wire.Changed{StoreEpoch: epoch, Kinds: []wire.ChangeKind{wire.KindGateState}})
}

func sameFacts(a, b *healthstate.StoreFacts) bool {
	return a.BackupFailed == b.BackupFailed && slices.Equal(a.Corrupt, b.Corrupt)
}

// publish sends c on topic; "" reaches every stream.
func (l *Live) publish(topic string, c wire.Changed) {
	data, err := json.Marshal(c)
	if err == nil {
		_, err = l.hub.Publish(sse.Event{Topic: topic, Name: wirespec.EventChanged, Data: data})
	}
	if err != nil {
		l.log.Error("live: changed frame not sent", "rev", c.Rev, "err", err)
	}
}

// Serve streams the frames to r under p until the peer leaves, p's session
// or key ends, its deadline passes, a recheck refuses it, or the feed shuts
// down. p is the principal the gate admitted. Only a stream whose p is a
// session receives the security_log kind, live or replayed; the request
// cannot widen its scope.
func (l *Live) Serve(w http.ResponseWriter, r *http.Request, p access.Principal) { //nolint:gocritic // hugeParam: the Principal the gate admitted
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	scope := sse.WithScope(sse.Topics(topicKey))
	if p.IsSession() {
		scope = sse.WithScope(sse.Topics(topicSession))
	}
	st := &stream{cancel: cancel}
	if !l.register(st, &p) {
		l.hub.Serve(w, r.WithContext(ctx), scope)
		return
	}
	defer l.serving.Done()
	defer l.unregister(st, &p)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		l.watch(ctx, cancel, p)
	}()
	l.hub.Serve(w, r.WithContext(ctx), scope)
	cancel()
	<-watched
}

// watch ends the stream at p's deadline or at the first recheck that
// refuses it. A deadline reached is rechecked once before it ends the
// stream, because the owner's other requests move the idle deadline and a
// recheck writes no activity. A recheck the auth backend could not answer
// keeps the stream up to its absolute deadline, with one WARN per run of
// such failures.
func (l *Live) watch(ctx context.Context, end context.CancelFunc, p access.Principal) { //nolint:gocritic // hugeParam: the stream's principal
	w := watcher{l: l, p: p, deadline: time.NewTimer(0)}
	defer w.deadline.Stop()
	tick := time.NewTicker(recheckEvery)
	defer tick.Stop()
	w.arm(deadlineOf(&w.p))
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.deadline.C:
			if !w.atDeadline(ctx) {
				end()
				return
			}
		case <-tick.C:
			if !w.recheck(ctx) {
				end()
				return
			}
			if !w.failing {
				w.arm(deadlineOf(&w.p))
			}
		}
	}
}

// watcher is one stream's principal and the timer at its deadline.
type watcher struct {
	l        *Live
	deadline *time.Timer
	p        access.Principal
	failing  bool
}

// arm sets the timer to at; a zero at leaves it stopped.
func (w *watcher) arm(at time.Time) {
	w.deadline.Stop()
	if !at.IsZero() {
		w.deadline.Reset(time.Until(at))
	}
}

// recheck re-validates the principal; false means it was refused.
func (w *watcher) recheck(ctx context.Context) bool {
	next, err := w.l.recheck.Recheck(ctx, w.p)
	switch {
	case err == nil:
		w.p, w.failing = next, false
		return true
	case errors.Is(err, access.ErrAuthBackend) && ctx.Err() == nil:
		if !w.failing {
			w.l.log.Warn("live: stream kept open, its recheck could not reach the auth store", "principal", w.p, "err", err)
		}
		w.failing = true
		return true
	default:
		return false
	}
}

// atDeadline decides a deadline reached; false ends the stream.
func (w *watcher) atDeadline(ctx context.Context) bool {
	if passed(w.p.AbsoluteDeadline) || !w.recheck(ctx) {
		return false
	}
	if w.failing {
		w.arm(w.p.AbsoluteDeadline)
		return true
	}
	at := deadlineOf(&w.p)
	if passed(at) {
		return false
	}
	w.arm(at)
	return true
}

func passed(at time.Time) bool {
	return !at.IsZero() && !at.After(time.Now())
}

// deadlineOf is the earlier of p's non-zero deadlines, zero for none.
func deadlineOf(p *access.Principal) time.Time {
	var at time.Time
	for _, d := range []time.Time{p.IdleDeadline, p.AbsoluteDeadline} {
		if !d.IsZero() && (at.IsZero() || d.Before(at)) {
			at = d
		}
	}
	return at
}

// register records st under the id the auth events name p by, its KeyID or
// its SessionID; it refuses once the feed has shut down.
func (l *Live) register(st *stream, p *access.Principal) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.serving.Add(1)
	switch {
	case p.KeyID != 0:
		add(l.keys, p.KeyID, st)
	case p.SessionID != "":
		add(l.sessions, p.SessionID, st)
	}
	return true
}

func (l *Live) unregister(st *stream, p *access.Principal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case p.KeyID != 0:
		remove(l.keys, p.KeyID, st)
	case p.SessionID != "":
		remove(l.sessions, p.SessionID, st)
	}
}

func add[K comparable](m map[K]map[*stream]struct{}, k K, st *stream) {
	if m[k] == nil {
		m[k] = map[*stream]struct{}{}
	}
	m[k][st] = struct{}{}
}

func remove[K comparable](m map[K]map[*stream]struct{}, k K, st *stream) {
	delete(m[k], st)
	if len(m[k]) == 0 {
		delete(m, k)
	}
}

// CloseSessions ends every open stream of the sessions ids name.
func (l *Live) CloseSessions(ids []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		for st := range l.sessions[id] {
			st.cancel()
		}
	}
}

// CloseKeys ends every open stream of the API keys ids name.
func (l *Live) CloseKeys(ids []int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range ids {
		for st := range l.keys[id] {
			st.cancel()
		}
	}
}

// Shutdown ends every stream and waits for each Serve to return, or for ctx.
func (l *Live) Shutdown(ctx context.Context) error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	if err := l.hub.Shutdown(ctx); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		l.serving.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
