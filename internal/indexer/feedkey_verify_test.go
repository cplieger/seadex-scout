package indexer

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
)

// envKey verifies only itself, as the environment key, the way
// feedkeys.Verifier does with SEADEX_SCOUT_FEED_KEY set and no key stored;
// "" holds no key at all.
type envKey string

func (k envKey) Verify(_ context.Context, presented string) (telemetry.Key, error) {
	switch {
	case k == "":
		return telemetry.Key{}, feedkeys.ErrNoneSet
	case subtle.ConstantTimeCompare([]byte(k), []byte(presented)) == 1:
		return telemetry.Key{Env: true}, nil
	}
	return telemetry.Key{}, feedkeys.ErrRefused
}

// keyStore is a store holding only the feed-key table.
type keyStore struct {
	st *store.Store
	fk *feedkeys.Tables
}

func openKeyStore(t *testing.T) *keyStore {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	fk, err := feedkeys.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "keys.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &keyStore{st: st, fk: fk}
}

// create stores key as a v2 seed stores it, the hex SHA-256 of its text.
func (k *keyStore) create(t *testing.T, name, key string) uint64 {
	t.Helper()
	sum := sha256.Sum256([]byte(key))
	var id uint64
	err := k.st.Write(t.Context(), feedkeys.OpWrite, func(tx *store.Tx) error {
		var err error
		id, err = k.fk.Create(tx, &feedkeys.New{Name: name, Hash: []byte(hex.EncodeToString(sum[:]))}, time.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (k *keyStore) revoke(t *testing.T, id uint64) {
	t.Helper()
	if err := k.st.Write(t.Context(), feedkeys.OpWrite, func(tx *store.Tx) error {
		return k.fk.Revoke(tx, id, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
}

// TestFeedKeysOnTheStore serves the feed through the store's verifier.
func TestFeedKeysOnTheStore(t *testing.T) {
	served := func(t *testing.T, keys KeyVerifier) (*Indexer, *sinkRecorder) {
		t.Helper()
		sink := &sinkRecorder{}
		return New(&Config{Keys: keys, Requests: sink, Feed: servedEmpty(), Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, nil, nil), sink
	}
	get := func(ix *Indexer, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		ix.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	t.Run("the seeded v2 key reads the feed as its stored key", func(t *testing.T) {
		ks := openKeyStore(t)
		id := ks.create(t, "from config.yaml", "v2-feed-key")
		ix, sink := served(t, ks.fk.Verifier(ks.st, ""))
		if rec := get(ix, "/nyaa?t=caps&apikey=v2-feed-key"); rec.Code != http.StatusOK {
			t.Errorf("caps with the seeded key = %d, want 200", rec.Code)
		}
		if got := sink.records(); len(got) != 1 || got[0].Key != (telemetry.Key{ID: id}) {
			t.Errorf("records = %+v, want one naming key %d", got, id)
		}
	})

	t.Run("SEADEX_SCOUT_FEED_KEY reads the feed as the environment key", func(t *testing.T) {
		ks := openKeyStore(t)
		ix, sink := served(t, ks.fk.Verifier(ks.st, "env-feed-key"))
		if rec := get(ix, "/nyaa?t=caps&apikey=env-feed-key"); rec.Code != http.StatusOK {
			t.Errorf("caps with the environment key = %d, want 200", rec.Code)
		}
		if got := sink.records(); len(got) != 1 || got[0].Key != (telemetry.Key{Env: true}) {
			t.Errorf("records = %+v, want one naming the environment key", got)
		}
	})

	t.Run("a UI API key is refused", func(t *testing.T) {
		ks := openKeyStore(t)
		ks.create(t, "Sonarr", "sonarr-key")
		ui, err := access.GenerateAPIKey("ssc_")
		if err != nil {
			t.Fatal(err)
		}
		ix, sink := served(t, ks.fk.Verifier(ks.st, "env-feed-key"))
		if rec := get(ix, "/nyaa?t=caps&apikey="+ui.Plaintext.Reveal()); rec.Body.String() != badKeyBody {
			t.Errorf("caps with a UI API key = %d %q, want the bad-key answer", rec.Code, rec.Body.String())
		}
		if got := sink.records(); len(got) != 1 || got[0].Reason != telemetry.ReasonBadKey {
			t.Errorf("records = %+v, want one bad_apikey rejection", got)
		}
	})

	t.Run("a revoked key is refused at its next request", func(t *testing.T) {
		ks := openKeyStore(t)
		id := ks.create(t, "Sonarr", "sonarr-key")
		ks.create(t, "Radarr", "radarr-key")
		ix, _ := served(t, ks.fk.Verifier(ks.st, ""))
		if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); rec.Code != http.StatusOK {
			t.Fatalf("caps before the revoke = %d, want 200", rec.Code)
		}
		ks.revoke(t, id)
		if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); rec.Body.String() != badKeyBody {
			t.Errorf("caps after the revoke = %d %q, want the bad-key answer", rec.Code, rec.Body.String())
		}
		if rec := get(ix, "/nyaa?t=caps&apikey=radarr-key"); rec.Code != http.StatusOK {
			t.Errorf("caps with the other key after the revoke = %d, want 200", rec.Code)
		}
	})

	t.Run("with no key set the feed answers API Disabled", func(t *testing.T) {
		ks := openKeyStore(t)
		id := ks.create(t, "Sonarr", "sonarr-key")
		ks.revoke(t, id)
		ix, sink := served(t, ks.fk.Verifier(ks.st, ""))
		if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); !strings.Contains(rec.Body.String(), `<error code="910"`) {
			t.Errorf("caps with every key revoked = %d %q, want API Disabled", rec.Code, rec.Body.String())
		}
		if got := sink.records(); len(got) != 1 || got[0].Reason != telemetry.ReasonFeedKeyNotSet {
			t.Errorf("records = %+v, want one feed_key_not_set rejection", got)
		}
	})

	t.Run("an unreadable key table answers 503 and never the bad-key answer", func(t *testing.T) {
		ks := openKeyStore(t)
		ks.create(t, "Sonarr", "sonarr-key")
		v := ks.fk.Verifier(ks.st, "")
		if err := ks.st.Close(); err != nil {
			t.Fatal(err)
		}
		ix, sink := served(t, v)
		for range 12 {
			if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("caps over a closed store = %d, want 503", rec.Code)
			}
		}
		if got := sink.records(); len(got) == 0 || got[0].Outcome != telemetry.OutcomeFault || got[0].Reason != telemetry.ReasonFeedKeysUnreadable {
			t.Errorf("records = %+v, want feed_keys_unreadable faults", got)
		}
	})

	t.Run("a stored key reaches no log record", func(t *testing.T) {
		ks := openKeyStore(t)
		ks.create(t, "Sonarr", "stored-feed-key")
		log, rec := capture.New()
		h := New(&Config{Keys: ks.fk.Verifier(ks.st, ""), Feed: servedEmpty(), Live: live(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"})}, log, nil).Handler()
		for _, target := range []string{
			"/nyaa?t=caps&apikey=stored-feed-key",
			"/nyaa?t=search&cat=5070&apikey=stored-feed-key",
			"/other?t=caps&apikey=stored-feed-key",
			"/nyaa?t=caps&apikey=stored-feed-key-wrong",
		} {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
		}
		if rec.Len() == 0 {
			t.Fatal("no log records captured")
		}
		if rec.Contains("stored-feed-key") || rec.AttrContains("", "", "stored-feed-key") {
			t.Errorf("log records leak the feed key: %v", rec.Records())
		}
	})
}
