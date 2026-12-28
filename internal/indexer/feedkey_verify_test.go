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
)

// envKey verifies only itself, as key envKeyID; "" holds no key at all.
type envKey string

func (k envKey) Verify(_ context.Context, presented string) (uint64, error) {
	switch {
	case k == "":
		return 0, feedkeys.ErrNoneSet
	case subtle.ConstantTimeCompare([]byte(k), []byte(presented)) == 1:
		return envKeyID, nil
	}
	return 0, feedkeys.ErrRefused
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

// create stores key as the hex SHA-256 of its text.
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
	served := func(t *testing.T, keys KeyVerifier) (*Indexer, *Facts) {
		t.Helper()
		f := NewFacts()
		return New(&Config{Keys: keys, Facts: f, Feed: servedEmpty(), NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil), f
	}
	get := func(ix *Indexer, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		ix.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	t.Run("a stored key reads the feed under its id", func(t *testing.T) {
		ks := openKeyStore(t)
		id := ks.create(t, "Sonarr", "sonarr-key")
		ix, facts := served(t, ks.fk.Verifier(ks.st))
		if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); rec.Code != http.StatusOK {
			t.Errorf("caps with the stored key = %d, want 200", rec.Code)
		}
		if _, used := facts.LastUses()[id]; !used {
			t.Errorf("last uses = %v, want key %d", facts.LastUses(), id)
		}
	})

	t.Run("a UI API key is refused", func(t *testing.T) {
		ks := openKeyStore(t)
		ks.create(t, "Sonarr", "sonarr-key")
		ui, err := access.GenerateAPIKey("ssc_")
		if err != nil {
			t.Fatal(err)
		}
		ix, facts := served(t, ks.fk.Verifier(ks.st))
		if rec := get(ix, "/nyaa?t=caps&apikey="+ui.Plaintext.Reveal()); rec.Body.String() != badKeyBody {
			t.Errorf("caps with a UI API key = %d %q, want the bad-key answer", rec.Code, rec.Body.String())
		}
		if n, _ := facts.Refused(); n != 1 {
			t.Errorf("refused = %d, want 1", n)
		}
	})

	t.Run("a revoked key is refused at its next request", func(t *testing.T) {
		ks := openKeyStore(t)
		id := ks.create(t, "Sonarr", "sonarr-key")
		ks.create(t, "Radarr", "radarr-key")
		ix, _ := served(t, ks.fk.Verifier(ks.st))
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
		ix, facts := served(t, ks.fk.Verifier(ks.st))
		if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); !strings.Contains(rec.Body.String(), `<error code="910"`) {
			t.Errorf("caps with every key revoked = %d %q, want API Disabled", rec.Code, rec.Body.String())
		}
		if n, _ := facts.Refused(); n != 0 {
			t.Errorf("refused = %d with no key to compare, want 0", n)
		}
	})

	t.Run("an unreadable key table answers 503 and never the bad-key answer", func(t *testing.T) {
		ks := openKeyStore(t)
		ks.create(t, "Sonarr", "sonarr-key")
		v := ks.fk.Verifier(ks.st)
		if err := ks.st.Close(); err != nil {
			t.Fatal(err)
		}
		ix, facts := served(t, v)
		for range 12 {
			if rec := get(ix, "/nyaa?t=caps&apikey=sonarr-key"); rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("caps over a closed store = %d, want 503", rec.Code)
			}
		}
		if n, _ := facts.Refused(); n != 0 {
			t.Errorf("refused = %d for a key nothing could judge, want 0", n)
		}
	})

	t.Run("a stored key reaches no log record", func(t *testing.T) {
		ks := openKeyStore(t)
		ks.create(t, "Sonarr", "stored-feed-key")
		log, rec := capture.New()
		h := New(&Config{Keys: ks.fk.Verifier(ks.st), Feed: servedEmpty(), NyaaTorznabURL: "http://prowlarr/1/api"}, log, nil).Handler()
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
