package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// feedKeyWrites is a feed harness whose next feed key write, once armed,
// ends its request's context from the store's after-commit hook.
type feedKeyWrites struct {
	p     *passHarness
	owner credential
	end   atomic.Pointer[context.CancelFunc]
}

// endingKey marks the context of the request that is to end.
type endingKey struct{}

func newFeedKeyWrites(t *testing.T) *feedKeyWrites {
	t.Helper()
	w := &feedKeyWrites{}
	w.p = newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true, beforeLines: func(ctx context.Context) {
		if ctx.Value(endingKey{}) == nil {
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
		ctx = context.WithValue(ctx, endingKey{}, true)
		w.end.Store(&cancel)
	}
	got := w.p.serveDaemon(t, w.p.request(t, w.owner, method, target, body).WithContext(ctx))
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
// with what it committed: a request whose context ends at the commit still
// gets its answer.
func TestFeedKeyWritesKeepTheirCommit(t *testing.T) {
	t.Parallel()
	t.Run("a request that ends at the commit gets the committed key", func(t *testing.T) {
		w := newFeedKeyWrites(t)
		created := decodeAnswer[wire.FeedKeyCreated](t, "create", w.call(t, http.MethodPost, "/api/feed/keys", nameBody("Sonarr"), true), http.StatusCreated)
		if !strings.HasPrefix(created.Key, "seadex_scout_feed_") || created.Name != "Sonarr" || created.LastUsed != nil {
			t.Errorf("created %q as %+v, want a seadex_scout_feed_ key named Sonarr, never used", created.Key, created.FeedKey)
		}
		if code := w.p.feedRead(t, created.Key); code != "feed" {
			t.Errorf("a feed read with the created key = %s, want the feed", code)
		}
		renamed := decodeAnswer[wire.FeedKey](t, "rename", w.call(t, http.MethodPost, feedKeyPath(uint64(created.ID))+"/rename", nameBody("Radarr"), true), http.StatusOK)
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
		k := decodeAnswer[wire.FeedKeyCreated](t, "create", w.call(t, http.MethodPost, "/api/feed/keys", nameBody("Sonarr"), false), http.StatusCreated)
		used := w.p.clock.now()
		if code := w.p.feedRead(t, k.Key); code != "feed" {
			t.Fatalf("a feed read with the created key = %s, want the feed", code)
		}
		wantUsed := func(t *testing.T, what string, got *wire.FeedKey) {
			t.Helper()
			if got.LastUsed == nil || !got.LastUsed.Equal(used) {
				t.Errorf("%s answered last_used %v, want the request's %v", what, got.LastUsed, used)
			}
		}
		renamed := decodeAnswer[wire.FeedKey](t, "rename", w.call(t, http.MethodPost, feedKeyPath(uint64(k.ID))+"/rename", nameBody("Sonarr 4K"), true), http.StatusOK)
		wantUsed(t, "rename", &renamed)
		revoked := decodeAnswer[wire.FeedKey](t, "revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(k.ID)), nil, false), http.StatusOK)
		wantUsed(t, "revoke", &revoked)
		again := decodeAnswer[wire.FeedKey](t, "a second revoke", w.call(t, http.MethodDelete, feedKeyPath(uint64(k.ID)), nil, true), http.StatusOK)
		wantUsed(t, "a second revoke", &again)
		if again.RevokedAt == nil || revoked.RevokedAt == nil || !again.RevokedAt.Equal(*revoked.RevokedAt) {
			t.Errorf("a second revoke answered revoked_at %v, want the first %v", again.RevokedAt, revoked.RevokedAt)
		}
	})
}
