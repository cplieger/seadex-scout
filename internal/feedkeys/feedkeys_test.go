package feedkeys_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/store"
)

var t0 = time.Date(2026, 11, 8, 14, 0, 0, 0, time.UTC)

type fixture struct {
	st   *store.Store
	fk   *feedkeys.Tables
	path string
}

func openKeys(t *testing.T) *fixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	fk, err := feedkeys.Declare(s)
	if err != nil {
		t.Fatalf("Declare: %v", err)
	}
	path := filepath.Join(t.TempDir(), "seadex-scout.db")
	st, err := store.Open(path, s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fixture{st: st, fk: fk, path: path}
}

func (f *fixture) write(t *testing.T, fn func(tx *store.Tx) error) error {
	t.Helper()
	return f.st.Write(t.Context(), feedkeys.OpWrite, fn)
}

func (f *fixture) create(t *testing.T, k feedkeys.New, now time.Time) (uint64, error) {
	t.Helper()
	var id uint64
	err := f.write(t, func(tx *store.Tx) error {
		var err error
		id, err = f.fk.Create(tx, &k, now)
		return err
	})
	return id, err
}

func (f *fixture) get(t *testing.T, id uint64) (feedkeys.Key, bool) {
	t.Helper()
	var k feedkeys.Key
	var found bool
	if err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		k, found, err = f.fk.Get(r, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return k, found
}

func sonarrKey() feedkeys.New {
	return feedkeys.New{Name: "Sonarr", Prefix: "sx_ab", Suffix: "9f", Hash: []byte("hash-1")}
}

func TestCreate(t *testing.T) {
	t.Run("a created key reads back with its id and time", func(t *testing.T) {
		f := openKeys(t)
		id, err := f.create(t, sonarrKey(), t0)
		if err != nil || id == 0 {
			t.Fatalf("Create = %d, %v", id, err)
		}
		k, found := f.get(t, id)
		if !found || k.ID != id || k.Name != "Sonarr" || k.Prefix != "sx_ab" || k.Suffix != "9f" ||
			!bytes.Equal(k.Hash, []byte("hash-1")) || !k.CreatedAt.Equal(t0) || !k.RevokedAt.IsZero() {
			t.Errorf("Get = %+v, %v", k, found)
		}
	})

	t.Run("ids are not reused", func(t *testing.T) {
		f := openKeys(t)
		a, _ := f.create(t, sonarrKey(), t0)
		second := sonarrKey()
		second.Name, second.Hash = "Radarr", []byte("hash-2")
		b, err := f.create(t, second, t0)
		if err != nil || b == a {
			t.Errorf("second Create = %d, %v, after %d", b, err, a)
		}
	})

	t.Run("a hash already stored is refused", func(t *testing.T) {
		f := openKeys(t)
		if _, err := f.create(t, sonarrKey(), t0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.create(t, sonarrKey(), t0); !errors.Is(err, feedkeys.ErrDuplicateHash) {
			t.Errorf("Create = %v, want ErrDuplicateHash", err)
		}
	})

	t.Run("a blank or over-long name or an empty hash is refused", func(t *testing.T) {
		f := openKeys(t)
		for name, k := range map[string]feedkeys.New{
			"blank name": {Name: "  ", Hash: []byte("h")},
			"long name":  {Name: strings.Repeat("n", feedkeys.MaxNameLen+1), Hash: []byte("h")},
			"no hash":    {Name: "Radarr"},
		} {
			if _, err := f.create(t, k, t0); !errors.Is(err, feedkeys.ErrInvalid) {
				t.Errorf("%s: Create = %v, want ErrInvalid", name, err)
			}
		}
	})
}

func TestNamesUnique(t *testing.T) {
	radarr := feedkeys.New{Name: "Radarr", Hash: []byte("hash-2")}
	t.Run("a usable key's name is refused in any case", func(t *testing.T) {
		f := openKeys(t)
		if _, err := f.create(t, sonarrKey(), t0); err != nil {
			t.Fatal(err)
		}
		dup := feedkeys.New{Name: " SONARR ", Hash: []byte("hash-2")}
		if _, err := f.create(t, dup, t0); !errors.Is(err, feedkeys.ErrNameTaken) {
			t.Errorf("Create(%q) = %v, want ErrNameTaken", dup.Name, err)
		}
		id, err := f.create(t, radarr, t0)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.write(t, func(tx *store.Tx) error { return f.fk.Rename(tx, id, "sonarr") }); !errors.Is(err, feedkeys.ErrNameTaken) {
			t.Errorf("Rename to sonarr = %v, want ErrNameTaken", err)
		}
	})
	t.Run("a key keeps its own name through a rename", func(t *testing.T) {
		f := openKeys(t)
		id, _ := f.create(t, sonarrKey(), t0)
		if err := f.write(t, func(tx *store.Tx) error { return f.fk.Rename(tx, id, "sonarr") }); err != nil {
			t.Errorf("Rename to its own name in another case = %v", err)
		}
	})
	t.Run("a revoked key's name is free", func(t *testing.T) {
		f := openKeys(t)
		id, _ := f.create(t, sonarrKey(), t0)
		if err := f.write(t, func(tx *store.Tx) error { return f.fk.Revoke(tx, id, t0) }); err != nil {
			t.Fatal(err)
		}
		if _, err := f.create(t, feedkeys.New{Name: "Sonarr", Hash: []byte("hash-2")}, t0); err != nil {
			t.Errorf("Create after the revoke = %v", err)
		}
	})
}

func TestRenameRevoke(t *testing.T) {
	t.Run("rename changes only the name", func(t *testing.T) {
		f := openKeys(t)
		id, _ := f.create(t, sonarrKey(), t0)
		if err := f.write(t, func(tx *store.Tx) error { return f.fk.Rename(tx, id, "Prowlarr") }); err != nil {
			t.Fatal(err)
		}
		if k, _ := f.get(t, id); k.Name != "Prowlarr" || k.Prefix != "sx_ab" || !k.CreatedAt.Equal(t0) {
			t.Errorf("Get = %+v", k)
		}
	})

	t.Run("revoke keeps the first revocation time and the hash still finds the key", func(t *testing.T) {
		f := openKeys(t)
		id, _ := f.create(t, sonarrKey(), t0)
		for _, at := range []time.Time{t0.Add(time.Hour), t0.Add(2 * time.Hour)} {
			if err := f.write(t, func(tx *store.Tx) error { return f.fk.Revoke(tx, id, at) }); err != nil {
				t.Fatal(err)
			}
		}
		var k feedkeys.Key
		var found bool
		if err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
			var err error
			k, found, err = f.fk.ByHash(r, []byte("hash-1"))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !found || k.ID != id || !k.RevokedAt.Equal(t0.Add(time.Hour)) {
			t.Errorf("ByHash = %+v, %v, want key %d revoked at %v", k, found, id, t0.Add(time.Hour))
		}
	})

	t.Run("an absent key is refused", func(t *testing.T) {
		f := openKeys(t)
		if err := f.write(t, func(tx *store.Tx) error { return f.fk.Rename(tx, 7, "x") }); !errors.Is(err, feedkeys.ErrNoKey) {
			t.Errorf("Rename = %v, want ErrNoKey", err)
		}
		if err := f.write(t, func(tx *store.Tx) error { return f.fk.Revoke(tx, 7, t0) }); !errors.Is(err, feedkeys.ErrNoKey) {
			t.Errorf("Revoke = %v, want ErrNoKey", err)
		}
	})

	t.Run("List answers every key oldest first", func(t *testing.T) {
		f := openKeys(t)
		a, _ := f.create(t, sonarrKey(), t0)
		second := sonarrKey()
		second.Name, second.Hash = "Radarr", []byte("hash-2")
		b, _ := f.create(t, second, t0.Add(time.Minute))
		var keys []feedkeys.Key
		if err := f.st.View(t.Context(), func(r *bolttable.ReadTx) error {
			var err error
			keys, err = f.fk.List(r)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(keys) != 2 || keys[0].ID != a || keys[1].ID != b {
			t.Errorf("List = %+v, want %d then %d", keys, a, b)
		}
	})
}

func TestKeyNames(t *testing.T) {
	f := openKeys(t)
	kept, _ := f.create(t, feedkeys.New{Name: "Sonarr", Hash: storedHash("sonarr-key")}, t0)
	revoked, _ := f.create(t, feedkeys.New{Name: "Radarr", Hash: storedHash("radarr-key")}, t0.Add(time.Hour))
	f.revoke(t, revoked)
	var names []store.RestoredKey
	if err := f.write(t, func(tx *store.Tx) (err error) {
		names, err = f.fk.KeyNames(tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := []store.RestoredKey{{Kind: "feed", Name: "Sonarr", CreatedAt: t0}}
	if !slices.Equal(names, want) {
		t.Errorf("KeyNames = %v, want %v: only key %d reads the feed", names, want, kept)
	}
}
