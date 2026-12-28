package feedkeys_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/store"
)

// storedHash is a key's stored form, the hex SHA-256 of its text, as
// Settings → Indexer writes it.
func storedHash(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return []byte(hex.EncodeToString(sum[:]))
}

func (f *fixture) revoke(t *testing.T, id uint64) {
	t.Helper()
	if err := f.write(t, func(tx *store.Tx) error { return f.fk.Revoke(tx, id, t0) }); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) keys(t *testing.T) []feedkeys.Key {
	t.Helper()
	var keys []feedkeys.Key
	if err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		keys, err = f.fk.List(r)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestVerifier(t *testing.T) {
	t.Run("a stored key verifies by its hash only", func(t *testing.T) {
		f := openKeys(t)
		id, err := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0)
		if err != nil {
			t.Fatal(err)
		}
		v := f.fk.Verifier(f.st)
		if got, err := v.Verify(t.Context(), "sonarr-key"); err != nil || got != id {
			t.Errorf("Verify(key) = %d, %v, want key %d", got, err, id)
		}
		if _, err := v.Verify(t.Context(), string(storedHash("sonarr-key"))); !errors.Is(err, feedkeys.ErrRefused) {
			t.Errorf("Verify(stored hash) = %v, want ErrRefused", err)
		}
	})

	t.Run("a key revoked is refused at its next request", func(t *testing.T) {
		f := openKeys(t)
		id, _ := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0)
		other, _ := f.create(t, feedkeys.New{Name: "Radarr", Hash: storedHash("radarr-key")}, t0)
		v := f.fk.Verifier(f.st)
		if _, err := v.Verify(t.Context(), "sonarr-key"); err != nil {
			t.Fatalf("Verify before the revoke = %v", err)
		}
		f.revoke(t, id)
		if _, err := v.Verify(t.Context(), "sonarr-key"); !errors.Is(err, feedkeys.ErrRefused) {
			t.Errorf("Verify after the revoke = %v, want ErrRefused", err)
		}
		if got, err := v.Verify(t.Context(), "radarr-key"); err != nil || got != other {
			t.Errorf("Verify(other key) = %d, %v, want key %d", got, err, other)
		}
	})

	t.Run("a key created after a request verifies at the next one", func(t *testing.T) {
		f := openKeys(t)
		if _, err := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0); err != nil {
			t.Fatal(err)
		}
		v := f.fk.Verifier(f.st)
		if _, err := v.Verify(t.Context(), "new-key"); !errors.Is(err, feedkeys.ErrRefused) {
			t.Fatalf("Verify before the create = %v, want ErrRefused", err)
		}
		id, _ := f.create(t, feedkeys.New{Name: "Prowlarr", Hash: storedHash("new-key")}, t0)
		if got, err := v.Verify(t.Context(), "new-key"); err != nil || got != id {
			t.Errorf("Verify after the create = %d, %v, want key %d", got, err, id)
		}
	})

	t.Run("a key the table does not hold is refused, a UI API key included", func(t *testing.T) {
		f := openKeys(t)
		if _, err := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0); err != nil {
			t.Fatal(err)
		}
		ui, err := access.GenerateAPIKey("ssc_")
		if err != nil {
			t.Fatal(err)
		}
		v := f.fk.Verifier(f.st)
		for name, presented := range map[string]string{
			"a UI API key": ui.Plaintext.Reveal(),
			"no key":       "",
			"another key":  "sonarr-key2",
		} {
			if _, err := v.Verify(t.Context(), presented); !errors.Is(err, feedkeys.ErrRefused) {
				t.Errorf("%s: Verify = %v, want ErrRefused", name, err)
			}
		}
	})

	t.Run("with no key set every request answers ErrNoneSet", func(t *testing.T) {
		f := openKeys(t)
		v := f.fk.Verifier(f.st)
		if _, err := v.Verify(t.Context(), "any-key"); !errors.Is(err, feedkeys.ErrNoneSet) {
			t.Errorf("Verify on an empty table = %v, want ErrNoneSet", err)
		}
		id, _ := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0)
		if _, err := v.Verify(t.Context(), "any-key"); !errors.Is(err, feedkeys.ErrRefused) {
			t.Errorf("Verify with a key set = %v, want ErrRefused", err)
		}
		f.revoke(t, id)
		if _, err := v.Verify(t.Context(), "sonarr-key"); !errors.Is(err, feedkeys.ErrNoneSet) {
			t.Errorf("Verify once the only key is revoked = %v, want ErrNoneSet", err)
		}
	})

	t.Run("NoneUsable reads what Verify refuses with ErrNoneSet", func(t *testing.T) {
		f := openKeys(t)
		none := func() (none bool) {
			t.Helper()
			if err := f.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
				none, err = f.fk.NoneUsable(r)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return none
		}
		if !none() {
			t.Error("NoneUsable on an empty table = false, want true")
		}
		id, _ := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0)
		if none() {
			t.Error("NoneUsable with a stored key = true, want false")
		}
		f.revoke(t, id)
		if !none() {
			t.Error("NoneUsable once the only key is revoked = false, want true")
		}
	})
}
