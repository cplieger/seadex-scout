package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// feedKeyWrites is a feed harness whose next feed key write, once armed,
// ends its request's context from the store's after-commit hook.
type feedKeyWrites struct {
	p     *passHarness
	owner credential
	end   atomic.Pointer[context.CancelFunc]
}

func newFeedKeyWrites(t *testing.T) *feedKeyWrites {
	t.Helper()
	w := &feedKeyWrites{}
	w.p = newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, beforeLines: func(ctx context.Context) {
		if op, _ := store.OpOf(ctx); op != feedkeys.OpWrite.Name {
			return
		}
		if end := w.end.Swap(nil); end != nil {
			(*end)()
		}
	}})
	w.owner = w.p.ownerSession(t, time.Now())
	return w
}

// call serves one feed key route as the owner; with ending set, the
// request's context ends as its write commits.
func (w *feedKeyWrites) call(t *testing.T, method, target string, body []byte, ending bool) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if ending {
		w.end.Store(&cancel)
	}
	got := w.p.serveDaemon(w.p.request(t, w.owner, method, target, body).WithContext(ctx))
	if w.end.Swap(nil) != nil {
		t.Errorf("%s %s committed no feed key write", method, target)
	}
	return got
}

// stored reads key id as user.feed_keys holds it.
func (w *feedKeyWrites) stored(t *testing.T, id uint64) feedkeys.Key {
	t.Helper()
	var k feedkeys.Key
	var found bool
	err := w.p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
		k, found, err = w.p.c.reads.FeedKeys.Get(r, id)
		return err
	})
	if err != nil || !found {
		t.Fatalf("feed key %d: found %t, %v", id, found, err)
	}
	return k
}

// TestFeedKeyWritesKeepTheirCommit answers each committed feed key write
// with what it committed. A request whose context ends at the commit still
// gets its answer, and a request record that does not decode fails only the
// key's last use, telemetry's derived read: the durable write stands.
func TestFeedKeyWritesKeepTheirCommit(t *testing.T) {
	t.Run("a request that ends at the commit gets the committed key", func(t *testing.T) {
		w := newFeedKeyWrites(t)
		created := decodeAnswer[wire.FeedKeyCreated](t, "create", w.call(t, http.MethodPost, "/api/v1/feed/keys", nameBody("Sonarr"), true), http.StatusCreated)
		if !strings.HasPrefix(created.Key, "ssf_") || created.Name != "Sonarr" || created.LastUsed != nil {
			t.Errorf("created %q as %+v, want an ssf_ key named Sonarr, never used", created.Key, created.FeedKey)
		}
		if code := w.p.feedRead(t, created.Key); code != "feed" {
			t.Errorf("a feed read with the created key = %s, want the feed", code)
		}
		renamed := decodeAnswer[wire.FeedKey](t, "rename", w.call(t, http.MethodPatch, feedKeyPath(uint64(created.ID)), nameBody("Radarr"), true), http.StatusOK)
		if renamed.ID != created.ID || renamed.Name != "Radarr" || w.stored(t, uint64(created.ID)).Name != "Radarr" {
			t.Errorf("renamed %+v, want key %d named Radarr", renamed, created.ID)
		}
		revoked := decodeAnswer[wire.FeedKey](t, "revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(created.ID)), nil, true), http.StatusOK)
		if s := w.stored(t, uint64(created.ID)); revoked.RevokedAt == nil || !revoked.RevokedAt.Equal(s.RevokedAt) {
			t.Errorf("revoked %+v, want the stored revocation %v", revoked, s.RevokedAt)
		}
	})

	t.Run("rename and revoke answer the key's last use", func(t *testing.T) {
		w := newFeedKeyWrites(t)
		k := decodeAnswer[wire.FeedKeyCreated](t, "create", w.call(t, http.MethodPost, "/api/v1/feed/keys", nameBody("Sonarr"), false), http.StatusCreated)
		used := w.p.clock.now().Truncate(time.Millisecond)
		err := w.p.c.db.db.Write(t.Context(), telemetry.OpFlush, func(tx *store.Tx) error {
			return w.p.c.reads.Telemetry.Append(tx, []telemetry.Request{{
				At: used, Function: telemetry.FunctionRSS, Outcome: telemetry.OutcomeAnswered,
				Client: "sonarr", Key: telemetry.Key{ID: uint64(k.ID)},
			}}, 0, w.p.clock.now())
		})
		if err != nil {
			t.Fatal(err)
		}
		wantUsed := func(t *testing.T, what string, got *wire.FeedKey) {
			t.Helper()
			if got.LastUsed == nil || !got.LastUsed.Equal(used) {
				t.Errorf("%s answered last_used %v, want the request's %v", what, got.LastUsed, used)
			}
		}
		renamed := decodeAnswer[wire.FeedKey](t, "rename", w.call(t, http.MethodPatch, feedKeyPath(uint64(k.ID)), nameBody("Sonarr 4K"), true), http.StatusOK)
		wantUsed(t, "rename", &renamed)
		revoked := decodeAnswer[wire.FeedKey](t, "revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(k.ID)), nil, false), http.StatusOK)
		wantUsed(t, "revoke", &revoked)
		again := decodeAnswer[wire.FeedKey](t, "a second revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(k.ID)), nil, true), http.StatusOK)
		wantUsed(t, "a second revoke", &again)
		if again.RevokedAt == nil || revoked.RevokedAt == nil || !again.RevokedAt.Equal(*revoked.RevokedAt) {
			t.Errorf("a second revoke answered revoked_at %v, want the first %v", again.RevokedAt, revoked.RevokedAt)
		}
	})

	t.Run("a corrupt request record fails only the last use", func(t *testing.T) {
		w := newFeedKeyWrites(t)
		k := decodeAnswer[wire.FeedKeyCreated](t, "create", w.call(t, http.MethodPost, "/api/v1/feed/keys", nameBody("Sonarr"), false), http.StatusCreated)
		other := decodeAnswer[wire.FeedKeyCreated](t, "create another", w.call(t, http.MethodPost, "/api/v1/feed/keys", nameBody("Radarr"), false), http.StatusCreated)
		err := w.p.c.db.db.Write(t.Context(), telemetry.OpFlush, func(tx *store.Tx) error {
			return w.p.c.reads.Telemetry.Append(tx, []telemetry.Request{{
				At: w.p.clock.now(), Function: telemetry.FunctionRSS, Outcome: telemetry.OutcomeAnswered,
				Client: "corrupt-request", Key: telemetry.Key{ID: uint64(k.ID + 100)},
			}}, 0, w.p.clock.now())
		})
		if err != nil {
			t.Fatal(err)
		}
		corruptLiveRow(t, w.p.deps.path, `"client":"corrupt-request"`)
		wantCorrupt := func(t *testing.T, what string, got *httptest.ResponseRecorder) {
			t.Helper()
			if env := decodeAnswer[httpwire.Envelope](t, what, got, http.StatusServiceUnavailable); env.Code != wire.CodeStoreCorrupt {
				t.Errorf("%s answered %q, want store_corrupt", what, env.Code)
			}
		}

		for _, ending := range []bool{false, true} {
			wantCorrupt(t, "rename", w.call(t, http.MethodPatch, feedKeyPath(uint64(k.ID)), nameBody("Sonarr 4K"), ending))
			if got := w.stored(t, uint64(k.ID)).Name; got != "Sonarr 4K" {
				t.Errorf("stored name after the rename = %q, want Sonarr 4K", got)
			}
		}
		wantCorrupt(t, "revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(k.ID)), nil, false))
		revokedAt := w.stored(t, uint64(k.ID)).RevokedAt
		if revokedAt.IsZero() {
			t.Error("the key is not revoked after the revoke")
		}
		if code := w.p.feedRead(t, k.Key); code != "100" {
			t.Errorf("a feed read with the revoked key = %s, want the bad-key answer (100)", code)
		}
		if code := w.p.feedRead(t, other.Key); code != "feed" {
			t.Errorf("a feed read with the other key = %s, want the feed", code)
		}
		wantCorrupt(t, "a second revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(k.ID)), nil, true))
		if got := w.stored(t, uint64(k.ID)).RevokedAt; !got.Equal(revokedAt) {
			t.Errorf("revoked_at after a second revoke = %v, want the first %v", got, revokedAt)
		}
		next := decodeAnswer[wire.FeedKeyCreated](t, "create beside the corrupt record", w.call(t, http.MethodPost, "/api/v1/feed/keys", nameBody("Prowlarr"), true), http.StatusCreated)
		if code := w.p.feedRead(t, next.Key); next.Name != "Prowlarr" || code != "feed" {
			t.Errorf("created %+v whose key reads %s, want Prowlarr reading the feed", next.FeedKey, code)
		}
		wantAPIStore(t, w.p.c.reads, "after the corrupt request record", wire.HealthFailing, "store_corrupt", "telemetry.requests")
	})
}
