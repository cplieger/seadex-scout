package live_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sse/v2/ssetest"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/live"
	"github.com/cplieger/seadex-scout/internal/store"
)

// rechecks is a Rechecker answering each call with the next of its
// answers, and with p unchanged once they run out.
type rechecks struct {
	answers []recheck
	calls   int
	mu      sync.Mutex
}

type recheck struct {
	err  error
	idle time.Duration
}

func (r *rechecks) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *rechecks) Recheck(_ context.Context, p access.Principal) (access.Principal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if len(r.answers) == 0 {
		return p, nil
	}
	a := r.answers[0]
	r.answers = r.answers[1:]
	if a.err != nil {
		return access.Principal{}, a.err
	}
	if a.idle > 0 {
		p.IdleDeadline = time.Now().Add(a.idle)
	}
	return p, nil
}

// records keeps every log record at WARN and above; warns counts live's
// own, not the hub's.
type records struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (r *records) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }
func (r *records) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs = append(r.recs, rec)
	return nil
}
func (r *records) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *records) WithGroup(string) slog.Handler      { return r }

func (r *records) warns() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, rec := range r.recs {
		if rec.Level == slog.LevelWarn && strings.HasPrefix(rec.Message, "live:") {
			n++
		}
	}
	return n
}

// feed is a Live under test with its fakes.
type feed struct {
	*live.Live
	recheck *rechecks
	log     *records
	facts   *healthstate.StoreFacts
	mu      *sync.Mutex
}

var testEpoch = [16]byte{0xde, 0xad, 0xbe, 0xef}

func newFeed(t *testing.T, answers ...recheck) *feed {
	t.Helper()
	f := &feed{recheck: &rechecks{answers: answers}, log: &records{}, facts: &healthstate.StoreFacts{}, mu: &sync.Mutex{}}
	l, err := live.New(live.Config{
		Log: slog.New(f.log), Recheck: f.recheck,
		StoreFacts: func() healthstate.StoreFacts {
			f.mu.Lock()
			defer f.mu.Unlock()
			return *f.facts
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.Live = l
	return f
}

func (f *feed) setFacts(s healthstate.StoreFacts) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*f.facts = s
}

// stream is one open GET /api/v1/events served by a feed.
type stream struct {
	rec  *ssetest.Recorder
	done chan struct{}
}

func (s *stream) ended() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// changed is every changed frame the stream sent, once it ended.
func (s *stream) changed(t *testing.T) []map[string]any {
	t.Helper()
	<-s.done
	frames, err := s.rec.Frames()
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, fr := range frames {
		if fr.Event != "changed" {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(fr.Data), &data); err != nil {
			t.Fatalf("frame data %q: %v", fr.Data, err)
		}
		out = append(out, data)
	}
	return out
}

// lastID is the id of the last changed frame the stream sent, once it ended.
func (s *stream) lastID(t *testing.T) string {
	t.Helper()
	<-s.done
	frames, err := s.rec.Frames()
	if err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, fr := range frames {
		if fr.Event == "changed" {
			id = fr.ID
		}
	}
	if id == "" {
		t.Fatal("the stream sent no changed frame")
	}
	return id
}

func (f *feed) open(p access.Principal) *stream {
	return f.openWith(p, nil)
}

// openWith is open with the request carrying header.
func (f *feed) openWith(p access.Principal, header http.Header) *stream {
	s := &stream{rec: ssetest.NewRecorder(), done: make(chan struct{})}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/events", nil)
	maps.Copy(r.Header, header)
	go func() {
		defer close(s.done)
		f.Serve(s.rec, r, p)
	}()
	return s
}

func session(id string, idle, absolute time.Duration) access.Principal {
	now := time.Now()
	return access.Principal{Method: access.MethodPassword, SessionID: id, IdleDeadline: now.Add(idle), AbsoluteDeadline: now.Add(absolute)}
}

func key(id int64, absolute time.Duration) access.Principal {
	p := access.Principal{Method: access.MethodAPIKey, KeyID: id}
	if absolute > 0 {
		p.AbsoluteDeadline = time.Now().Add(absolute)
	}
	return p
}

func TestNewRefusesAnIncompleteConfig(t *testing.T) {
	facts := func() healthstate.StoreFacts { return healthstate.StoreFacts{} }
	if _, err := live.New(live.Config{StoreFacts: facts}); err == nil {
		t.Error("New accepted a Config with no Recheck")
	}
	if _, err := live.New(live.Config{Recheck: &rechecks{}}); err == nil {
		t.Error("New accepted a Config with no StoreFacts")
	}
}

// sub is the subject of row n of the table spec names.
func sub(spec store.TableSpec, n uint64) bolttable.Subject {
	return bolttable.Subject{spec.Prefix, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
}

func change(rev uint64, subs ...bolttable.Subject) bolttable.Change {
	return bolttable.Change{Rev: rev, Subjects: subs}
}

func TestChangedFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		s := f.open(session("s1", time.Hour, time.Hour))
		synctest.Wait()
		f.OnCommit(change(3, sub(store.Copies, 1)))
		f.SetEpoch(testEpoch)
		f.OnCommit(change(4, sub(store.Copies, 1), sub(store.Settings, 2), sub(store.Copies, 7)))
		f.OnCommit(change(5, bolttable.Subject{store.LedgerAlerts.Prefix, 1}))
		f.OnCommit(change(6))
		f.OnCommit(change(7, sub(store.Runs, 1)))
		synctest.Wait()
		f.CloseSessions([]string{"s1"})
		got := s.changed(t)
		epoch := hex.EncodeToString(testEpoch[:])
		want := []map[string]any{
			{"store_epoch": epoch, "rev": float64(4), "kinds": []any{"copy", "dismissal", "settings"}},
			{"store_epoch": epoch, "rev": float64(7), "kinds": []any{"runs"}},
		}
		if !framesEqual(got, want) {
			t.Errorf("frames %v, want %v: none before the epoch, one per commit naming a kind", got, want)
		}
	})
}

func TestStoreHealthFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		s := f.open(session("s1", time.Hour, time.Hour))
		synctest.Wait()
		f.StoreHealthChanged()
		f.setFacts(healthstate.StoreFacts{BackupFailed: true})
		f.StoreHealthChanged()
		f.StoreHealthChanged()
		f.setFacts(healthstate.StoreFacts{BackupFailed: true, Corrupt: []string{"inputs.library"}})
		f.StoreHealthChanged()
		f.setFacts(healthstate.StoreFacts{})
		f.StoreHealthChanged()
		synctest.Wait()
		f.CloseSessions([]string{"s1"})
		got := s.changed(t)
		frame := map[string]any{"store_epoch": hex.EncodeToString(testEpoch[:]), "kinds": []any{"store_health"}}
		if want := []map[string]any{frame, frame, frame}; !framesEqual(got, want) {
			t.Errorf("frames %v, want one store_health frame with no rev per change of the facts", got)
		}
	})
}

func TestRunProgressFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		s := f.open(session("s1", time.Hour, time.Hour))
		synctest.Wait()
		f.RunProgress()
		f.SetEpoch(testEpoch)
		f.RunProgress()
		f.RunProgress()
		synctest.Wait()
		f.CloseSessions([]string{"s1"})
		got := s.changed(t)
		frame := map[string]any{"store_epoch": hex.EncodeToString(testEpoch[:]), "kinds": []any{"run_progress"}}
		if want := []map[string]any{frame, frame}; !framesEqual(got, want) {
			t.Errorf("frames %v, want none before the epoch, then one run_progress frame with no rev per call", got)
		}
	})
}

func TestGateStateFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		s := f.open(session("s1", time.Hour, time.Hour))
		synctest.Wait()
		f.GateState()
		f.SetEpoch(testEpoch)
		f.GateState()
		f.GateState()
		synctest.Wait()
		f.CloseSessions([]string{"s1"})
		got := s.changed(t)
		frame := map[string]any{"store_epoch": hex.EncodeToString(testEpoch[:]), "kinds": []any{"gate_state"}}
		if want := []map[string]any{frame, frame}; !framesEqual(got, want) {
			t.Errorf("frames %v, want none before the epoch, then one gate_state frame with no rev per call", got)
		}
	})
}

func framesEqual(a, b []map[string]any) bool {
	return slices.EqualFunc(a, b, func(x, y map[string]any) bool {
		xb, _ := json.Marshal(x)
		yb, _ := json.Marshal(y)
		return string(xb) == string(yb)
	})
}

func TestCloseEndsOnlyItsStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		s1a, s1b := f.open(session("s1", time.Hour, time.Hour)), f.open(session("s1", time.Hour, time.Hour))
		s2 := f.open(session("s2", time.Hour, time.Hour))
		k7, k8 := f.open(key(7, 0)), f.open(key(8, 0))
		synctest.Wait()
		f.CloseKeys([]int64{7})
		synctest.Wait()
		if !k7.ended() || k8.ended() || s1a.ended() || s1b.ended() || s2.ended() {
			t.Errorf("after closing key 7: k7 %t k8 %t s1 %t %t s2 %t; want k7 alone ended",
				k7.ended(), k8.ended(), s1a.ended(), s1b.ended(), s2.ended())
		}
		f.CloseSessions([]string{"s1", "s9"})
		synctest.Wait()
		if !s1a.ended() || !s1b.ended() || s2.ended() || k8.ended() {
			t.Errorf("after closing s1: s1 %t %t s2 %t k8 %t; want both s1 streams alone ended",
				s1a.ended(), s1b.ended(), s2.ended(), k8.ended())
		}
		f.CloseSessions([]string{"8"})
		synctest.Wait()
		if k8.ended() {
			t.Error("a session id ended the key stream with the same digits")
		}
		if err := f.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !s2.ended() || !k8.ended() {
			t.Errorf("after Shutdown: s2 %t k8 %t; want every stream ended", s2.ended(), k8.ended())
		}
	})
}

func TestStreamEndsAtItsDeadline(t *testing.T) {
	cases := []struct {
		p    func() access.Principal
		name string
		ends time.Duration
	}{
		{name: "a session at its idle deadline", p: func() access.Principal { return session("s1", 50*time.Second, time.Hour) }, ends: 50 * time.Second},
		{name: "a session at its absolute deadline", p: func() access.Principal { return session("s1", time.Hour, 45*time.Second) }, ends: 45 * time.Second},
		{name: "a key at its expiry", p: func() access.Principal { return key(7, 30*time.Second) }, ends: 30 * time.Second},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFeed(t)
				s := f.open(c.p())
				time.Sleep(c.ends - time.Second)
				synctest.Wait()
				if s.ended() {
					t.Fatalf("ended before %v", c.ends)
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if !s.ended() {
					t.Errorf("still open at %v", c.ends)
				}
			})
		})
	}
	t.Run("a key with no expiry stays open", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFeed(t)
			s := f.open(key(7, 0))
			time.Sleep(10 * time.Minute)
			synctest.Wait()
			if s.ended() {
				t.Error("a key stream with no expiry and a passing recheck ended")
			}
			if err := f.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	})
}

func TestStreamRecheck(t *testing.T) {
	t.Run("a refusal ends the stream at the recheck", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFeed(t, recheck{err: access.ErrUnauthenticated})
			s := f.open(key(7, 0))
			time.Sleep(59 * time.Second)
			synctest.Wait()
			if s.ended() || f.recheck.count() != 0 {
				t.Fatalf("ended %t after %d rechecks before 60 s", s.ended(), f.recheck.count())
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if !s.ended() {
				t.Error("a refused recheck left the stream open")
			}
		})
	})
	t.Run("a backend failure keeps the stream with one WARN", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFeed(t, recheck{err: access.ErrAuthBackend})
			s := f.open(session("s1", time.Hour, time.Hour))
			time.Sleep(61 * time.Second)
			synctest.Wait()
			if s.ended() {
				t.Fatal("an unavailable backend ended the stream")
			}
			if n := f.log.warns(); n != 1 {
				t.Errorf("%d WARN records, want 1", n)
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			if s.ended() || f.recheck.count() != 2 || f.log.warns() != 1 {
				t.Errorf("ended %t after %d rechecks and %d WARN; want open after 2 and still 1", s.ended(), f.recheck.count(), f.log.warns())
			}
			if err := f.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	})
	t.Run("a recheck's later idle deadline holds", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFeed(t, recheck{idle: 30 * time.Minute})
			s := f.open(session("s1", 90*time.Second, time.Hour))
			time.Sleep(10 * time.Minute)
			synctest.Wait()
			if s.ended() {
				t.Error("the stream ended at the idle deadline its recheck moved")
			}
			time.Sleep(21 * time.Minute)
			synctest.Wait()
			if !s.ended() {
				t.Error("the stream outlived the idle deadline its recheck read")
			}
		})
	})
	t.Run("an idle deadline moved since the last recheck holds", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFeed(t, recheck{idle: 30 * time.Minute})
			s := f.open(session("s1", 50*time.Second, time.Hour))
			time.Sleep(10 * time.Minute)
			synctest.Wait()
			if s.ended() {
				t.Fatal("the stream ended at an idle deadline the session had moved")
			}
			time.Sleep(20*time.Minute + 50*time.Second)
			synctest.Wait()
			if !s.ended() {
				t.Error("the stream outlived the idle deadline read at its old one")
			}
		})
	})
	t.Run("a refusal at the idle deadline ends the stream", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newFeed(t, recheck{err: access.ErrUnauthenticated})
			s := f.open(session("s1", 50*time.Second, time.Hour))
			time.Sleep(49 * time.Second)
			synctest.Wait()
			if s.ended() {
				t.Fatal("ended before the idle deadline")
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if !s.ended() {
				t.Error("a refused recheck at the idle deadline left the stream open")
			}
		})
	})
	t.Run("a backend failure at the idle deadline keeps the stream to its absolute deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			down := make([]recheck, 10)
			for i := range down {
				down[i] = recheck{err: access.ErrAuthBackend}
			}
			f := newFeed(t, down...)
			s := f.open(session("s1", 50*time.Second, 5*time.Minute))
			time.Sleep(5*time.Minute - time.Second)
			synctest.Wait()
			if s.ended() {
				t.Fatal("an unavailable backend ended the stream at its idle deadline")
			}
			if n := f.log.warns(); n != 1 {
				t.Errorf("%d WARN records, want 1 for the run of failures", n)
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if !s.ended() {
				t.Error("the stream outlived its absolute deadline")
			}
		})
	})
}

// owner mints the owner's principals through access's own verifiers,
// because a principal built by hand passes neither IsSession nor IsAPIKey.
type owner struct {
	store *accesstest.MemStore
	auth  *access.Authenticator
	user  access.User
}

func newOwner(t *testing.T) *owner {
	t.Helper()
	st := accesstest.NewMemStore()
	now := time.Now()
	u := access.User{CreatedAt: now, UpdatedAt: now, Username: "owner", Role: access.RoleAdmin, Enabled: true}
	if err := st.CreateInitialUser(t.Context(), &u); err != nil {
		t.Fatal(err)
	}
	a, err := access.New(st, access.Config{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	return &owner{store: st, auth: a, user: u}
}

func (o *owner) authenticate(t *testing.T, r *http.Request) access.Principal {
	t.Helper()
	p, err := o.auth.Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	return p
}

// session is a new browser session of the owner's.
func (o *owner) session(t *testing.T) access.Principal {
	t.Helper()
	token, hash := access.GenerateSessionToken()
	now := time.Now()
	s := access.Session{
		CreatedAt: now, LastActivity: now, AuthTime: now, ID: access.HexSHA256(token.Reveal())[:32],
		TokenHash: hash, AuthMethod: access.MethodPassword, UserID: o.user.ID, MultiFactor: true,
	}
	if err := o.store.CreateSession(t.Context(), &s); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://scout.example/api/v1/events", http.NoBody)
	cookie := o.auth.Cookie()
	r.AddCookie(&http.Cookie{Name: cookie.CookieName(), Value: token.Reveal()})
	p := o.authenticate(t, r)
	if !p.IsSession() {
		t.Fatal("the session authenticated as something else")
	}
	return p
}

// key is a new API key of the owner's holding scope.
func (o *owner) key(t *testing.T, scope string) access.Principal {
	t.Helper()
	g, err := access.GenerateAPIKey("sxk_")
	if err != nil {
		t.Fatal(err)
	}
	k := access.Key{
		CreatedAt: time.Now(), KeyHash: g.Hash, KeyPrefix: g.DisplayPrefix, KeySuffix: g.DisplaySuffix,
		Label: scope, Scopes: []string{scope}, UserID: o.user.ID,
	}
	if err := o.store.CreateAPIKey(t.Context(), &k); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://scout.example/api/v1/events", http.NoBody)
	r.Header.Set("Authorization", "Bearer "+g.Plaintext.Reveal())
	p := o.authenticate(t, r)
	if !p.IsAPIKey() {
		t.Fatal("the key authenticated as something else")
	}
	return p
}

var keyScopes = []string{"read", "operate", "admin"}

// frame is the changed frame at rev naming kinds, under testEpoch.
func frame(rev uint64, kinds ...string) map[string]any {
	ks := make([]any, len(kinds))
	for i, k := range kinds {
		ks[i] = k
	}
	return map[string]any{"store_epoch": hex.EncodeToString(testEpoch[:]), "rev": float64(rev), "kinds": ks}
}

func TestSecurityLogReachesOnlySessionStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		o := newOwner(t)
		sp := o.session(t)
		s := f.open(sp)
		keys := map[string]*stream{}
		var ids []int64
		for _, scope := range keyScopes {
			p := o.key(t, scope)
			ids = append(ids, p.KeyID)
			keys[scope] = f.open(p)
		}
		synctest.Wait()
		f.OnCommit(change(4, sub(store.SecurityLog, 1)))
		f.OnCommit(change(5, sub(store.Settings, 1)))
		synctest.Wait()
		f.CloseSessions([]string{sp.SessionID})
		f.CloseKeys(ids)
		if got, want := s.changed(t), []map[string]any{frame(4, "security_log"), frame(5, "settings")}; !framesEqual(got, want) {
			t.Errorf("session frames %v, want %v", got, want)
		}
		for _, scope := range keyScopes {
			if got, want := keys[scope].changed(t), []map[string]any{frame(5, "settings")}; !framesEqual(got, want) {
				t.Errorf("%s key frames %v, want %v: no security_log", scope, got, want)
			}
		}
	})
}

func TestSecurityLogSplitFromOtherKinds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		o := newOwner(t)
		sp := o.session(t)
		s := f.open(sp)
		keys := map[string]*stream{}
		var ids []int64
		for _, scope := range keyScopes {
			p := o.key(t, scope)
			ids = append(ids, p.KeyID)
			keys[scope] = f.open(p)
		}
		synctest.Wait()
		f.OnCommit(change(6, sub(store.Settings, 2), sub(store.SecurityLog, 1), sub(store.SecurityLogClasses, 1)))
		synctest.Wait()
		f.CloseSessions([]string{sp.SessionID})
		f.CloseKeys(ids)
		if got, want := s.changed(t), []map[string]any{frame(6, "security_log", "settings")}; !framesEqual(got, want) {
			t.Errorf("session frames %v, want %v", got, want)
		}
		for _, scope := range keyScopes {
			if got, want := keys[scope].changed(t), []map[string]any{frame(6, "settings")}; !framesEqual(got, want) {
				t.Errorf("%s key frames %v, want %v", scope, got, want)
			}
		}
	})
}

func TestResumeReplaysSecurityLogOnlyToSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		o := newOwner(t)
		sp, kp := o.session(t), o.key(t, "read")
		s, k := f.open(sp), f.open(kp)
		synctest.Wait()
		f.OnCommit(change(1, sub(store.Settings, 1)))
		synctest.Wait()
		f.CloseSessions([]string{sp.SessionID})
		f.CloseKeys([]int64{kp.KeyID})
		sID, kID := s.lastID(t), k.lastID(t)
		f.OnCommit(change(2, sub(store.SecurityLog, 1), sub(store.Settings, 1)))
		s = f.openWith(sp, http.Header{"Last-Event-Id": {sID}})
		k = f.openWith(kp, http.Header{"Last-Event-Id": {kID}})
		synctest.Wait()
		f.CloseSessions([]string{sp.SessionID})
		f.CloseKeys([]int64{kp.KeyID})
		if got, want := s.changed(t), []map[string]any{frame(2, "security_log", "settings")}; !framesEqual(got, want) {
			t.Errorf("session replay %v, want %v", got, want)
		}
		if got, want := k.changed(t), []map[string]any{frame(2, "settings")}; !framesEqual(got, want) {
			t.Errorf("key replay %v, want %v: no security_log", got, want)
		}
	})
}

func TestKeyStreamIgnoresRequestedTopics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		kp := newOwner(t).key(t, "admin")
		k := f.openWith(kp, http.Header{"Sse-Topics": {`["session"]`}})
		synctest.Wait()
		f.OnCommit(change(3, sub(store.SecurityLog, 1)))
		f.OnCommit(change(4, sub(store.Settings, 1)))
		synctest.Wait()
		f.CloseKeys([]int64{kp.KeyID})
		if got, want := k.changed(t), []map[string]any{frame(4, "settings")}; !framesEqual(got, want) {
			t.Errorf("key frames %v, want %v: its SSE-Topics header asked for session", got, want)
		}
	})
}

func TestNoSecurityLogForAnUnsourcedPrincipal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		p := access.Principal{Method: access.MethodBypass, User: &access.User{Role: access.RoleAdmin, Enabled: true}}
		s := f.open(p)
		synctest.Wait()
		f.OnCommit(change(3, sub(store.SecurityLog, 1)))
		f.OnCommit(change(4, sub(store.Settings, 1)))
		synctest.Wait()
		if err := f.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got, want := s.changed(t), []map[string]any{frame(4, "settings")}; !framesEqual(got, want) {
			t.Errorf("frames %v, want %v: only a session principal reads the security log", got, want)
		}
	})
}

func TestInMemoryFramesReachEveryStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFeed(t)
		f.SetEpoch(testEpoch)
		o := newOwner(t)
		sp, kp := o.session(t), o.key(t, "read")
		s, k := f.open(sp), f.open(kp)
		synctest.Wait()
		f.setFacts(healthstate.StoreFacts{BackupFailed: true})
		f.StoreHealthChanged()
		f.RunProgress()
		f.GateState()
		synctest.Wait()
		f.CloseSessions([]string{sp.SessionID})
		f.CloseKeys([]int64{kp.KeyID})
		epoch := hex.EncodeToString(testEpoch[:])
		want := []map[string]any{
			{"store_epoch": epoch, "kinds": []any{"store_health"}},
			{"store_epoch": epoch, "kinds": []any{"run_progress"}},
			{"store_epoch": epoch, "kinds": []any{"gate_state"}},
		}
		if got := s.changed(t); !framesEqual(got, want) {
			t.Errorf("session frames %v, want %v", got, want)
		}
		if got := k.changed(t); !framesEqual(got, want) {
			t.Errorf("key frames %v, want %v", got, want)
		}
	})
}
