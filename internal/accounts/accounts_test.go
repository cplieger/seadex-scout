package accounts_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

var t0 = time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)

func owner(name string) *access.User {
	return &access.User{
		CreatedAt: t0, UpdatedAt: t0, Username: name, Role: access.RoleAdmin, Enabled: true,
		PasswordHash: access.NewHash("$argon2id$owner"), WebAuthnHandle: access.GenerateWebAuthnHandle(),
	}
}

func userCount(t *testing.T, s *accounts.Store) int {
	t.Helper()
	n, err := s.UserCount(t.Context())
	if err != nil {
		t.Fatalf("UserCount: %v", err)
	}
	return n
}

func TestCreateInitialUser(t *testing.T) {
	t.Run("the creation writes no seen mark", func(t *testing.T) {
		o := openFresh(t)
		if err := o.s.CreateInitialUser(t.Context(), owner("owner")); err != nil {
			t.Fatalf("CreateInitialUser: %v", err)
		}
		if n := userCount(t, o.s); n != 1 {
			t.Errorf("users = %d, want 1", n)
		}
		if n := o.markCount(t); n != 0 {
			t.Errorf("marks = %d, want 0: the mark is the creation hook's own write", n)
		}
	})

	t.Run("a failed commit leaves no account", func(t *testing.T) {
		o := openAt(t, filepath.Join(t.TempDir(), "accounts.db"), store.Options{CommitFault: accounts.ArmedFault})
		accounts.Arm(o.s)()
		if err := o.s.CreateInitialUser(t.Context(), owner("owner")); !errors.Is(err, bolttable.ErrCommit) {
			t.Fatalf("CreateInitialUser = %v, want ErrCommit", err)
		}
		if n := userCount(t, o.s); n != 0 {
			t.Errorf("users = %d, want 0", n)
		}
	})

	t.Run("inside Update, a rolled-back callback leaves no account", func(t *testing.T) {
		o := openFresh(t)
		errLater := errors.New("a later step failed")
		err := o.s.Update(t.Context(), func(tx account.Tx) error {
			if err := tx.CreateInitialUser(t.Context(), owner("owner")); err != nil {
				return err
			}
			return errLater
		})
		if !errors.Is(err, errLater) {
			t.Fatalf("Update = %v, want the callback's error", err)
		}
		if n := userCount(t, o.s); n != 0 {
			t.Errorf("users = %d, want 0", n)
		}
	})

	t.Run("a second owner is refused", func(t *testing.T) {
		o := openFresh(t)
		if err := o.s.CreateInitialUser(t.Context(), owner("owner")); err != nil {
			t.Fatal(err)
		}
		if err := o.s.CreateInitialUser(t.Context(), owner("second")); !errors.Is(err, account.ErrSetupComplete) {
			t.Errorf("second CreateInitialUser = %v, want ErrSetupComplete", err)
		}
		if n := userCount(t, o.s); n != 1 {
			t.Errorf("users = %d, want 1", n)
		}
	})
}

// keyFile is the Sealer the secrets tests seal under, standing in for the
// key file's.
var keyFile = sealed.NewEphemeral()

func readSecrets(t *testing.T, o *opened) (accounts.Secrets, bool) {
	t.Helper()
	var got accounts.Secrets
	var found bool
	err := o.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		got, found, err = o.t.Secrets(r, keyFile)
		return err
	})
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	return got, found
}

var opEnsure = store.Op{Name: "test.secrets", Kind: store.KindAction}

func ensureSecretsUnder(t *testing.T, o *opened, keys *sealed.Sealer) error {
	t.Helper()
	return o.st.Write(t.Context(), opEnsure, func(tx *store.Tx) error { return o.t.EnsureSecrets(tx, keys) })
}

func ensureSecrets(t *testing.T, o *opened) {
	t.Helper()
	if err := ensureSecretsUnder(t, o, keyFile); err != nil {
		t.Fatalf("EnsureSecrets: %v", err)
	}
}

// TestSecrets: the row holds the failure key sealed by the key file and a
// generation, no stored byte is a key, and the pair is created once and kept
// across a reopen.
func TestSecrets(t *testing.T) {
	o := openFresh(t)
	if _, found := readSecrets(t, o); found {
		t.Fatal("a fresh file holds a key pair")
	}
	ensureSecrets(t, o)
	first, found := readSecrets(t, o)
	if !found {
		t.Fatal("EnsureSecrets wrote no key pair")
	}
	if len(first.FailureKey) != access.SealerKeySize || len(first.DeviceKey) != access.SealerKeySize {
		t.Errorf("key sizes = %d and %d, want %d each", len(first.FailureKey), len(first.DeviceKey), access.SealerKeySize)
	}
	if bytes.Equal(first.FailureKey, first.DeviceKey) {
		t.Error("the failure key and the device key are the same bytes")
	}
	raw := readRawSecrets(t, o)
	opened, _, err := keyFile.OpenAtRest(accounts.FailureKeyPurpose, raw.failure)
	if err != nil || !bytes.Equal(opened, first.FailureKey) {
		t.Errorf("the stored failure key opens under the key file to %x, %v; want the failure key", opened, err)
	}
	if _, err := hex.DecodeString(raw.generation); err != nil || len(raw.generation) != 32 {
		t.Errorf("the stored generation = %q, want 32 hex characters", raw.generation)
	}
	device, err := keyFile.Subkey(accounts.DeviceLabel(raw.generation))
	if err != nil || !bytes.Equal(device[:], first.DeviceKey) {
		t.Errorf("the device key is not the key file's subkey under the stored generation (%v)", err)
	}
	ensureSecrets(t, o)
	o.close(t)
	data, err := os.ReadFile(o.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, first.DeviceKey) || bytes.Contains(data, first.FailureKey) {
		t.Error("the store file holds a byte-for-byte copy of the device key or the failure key")
	}
	o = openAt(t, o.path, store.Options{})
	ensureSecrets(t, o)
	again, _ := readSecrets(t, o)
	if !bytes.Equal(again.FailureKey, first.FailureKey) || !bytes.Equal(again.DeviceKey, first.DeviceKey) {
		t.Error("a second EnsureSecrets, across a reopen, rewrote the key pair")
	}
}

// TestSecretsNeedTheKeyFile: a Sealer holding no key creates no row and opens
// none, and a Sealer over another key opens no stored row.
func TestSecretsNeedTheKeyFile(t *testing.T) {
	o := openFresh(t)
	if err := ensureSecretsUnder(t, o, nil); !errors.Is(err, sealed.ErrNoKey) {
		t.Errorf("EnsureSecrets with no key = %v, want ErrNoKey", err)
	}
	if raw := readRawSecrets(t, o); raw.found {
		t.Fatal("EnsureSecrets with no key wrote a row")
	}
	ensureSecrets(t, o)
	for _, c := range []struct {
		keys *sealed.Sealer
		want error
		name string
	}{
		{nil, sealed.ErrNoKey, "no key"},
		{sealed.NewEphemeral(), sealed.ErrInvalid, "another key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := o.st.View(t.Context(), func(r *bolttable.ReadTx) error {
				_, _, err := o.t.Secrets(r, c.keys)
				return err
			})
			if !errors.Is(err, c.want) || errors.Is(err, bolttable.ErrCorrupt) {
				t.Errorf("Secrets = %v, want %v and no ErrCorrupt", err, c.want)
			}
		})
	}
}

// rawSecrets is the stored row as the file holds it, its read error as text.
type rawSecrets struct {
	failure, generation string
	err                 string
	found               bool
}

func readRawSecrets(t *testing.T, o *opened) rawSecrets {
	t.Helper()
	var raw rawSecrets
	err := o.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		var err error
		raw.failure, raw.generation, raw.found, err = accounts.RawSecrets(r, o.t)
		if err != nil {
			raw.err = err.Error()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func putSecrets(failure, generation string) func(t *testing.T, o *opened) *opened {
	return func(t *testing.T, o *opened) *opened {
		t.Helper()
		if err := o.st.Write(t.Context(), opEnsure, func(tx *store.Tx) error { return accounts.PutSecrets(tx, o.t, failure, generation) }); err != nil {
			t.Fatal(err)
		}
		return o
	}
}

// undecodableSecrets stores a row, then overwrites the byte after
// "device_generation": in every copy in the closed file, so the row no
// longer decodes.
func undecodableSecrets(t *testing.T, o *opened) *opened {
	t.Helper()
	putSecrets(sealedFailure(t, access.SealerKeySize), generation)(t, o)
	o.close(t)
	data, err := os.ReadFile(o.path)
	if err != nil {
		t.Fatal(err)
	}
	marker := []byte(`"device_generation":`)
	n := 0
	for off := 0; ; {
		i := bytes.Index(data[off:], marker)
		if i < 0 {
			break
		}
		data[off+i+len(marker)] = '!'
		n++
		off += i + len(marker)
	}
	if n == 0 {
		t.Fatal("the file holds no device_generation")
	}
	if err := os.WriteFile(o.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return openAt(t, o.path, store.Options{})
}

// generation is a well-formed stored generation.
const generation = "0123456789abcdef0123456789abcdef"

// sealedFailure is an n-byte failure key sealed as EnsureSecrets seals one.
func sealedFailure(t *testing.T, n int) string {
	t.Helper()
	v, err := keyFile.SealAtRest(accounts.FailureKeyPurpose, bytes.Repeat([]byte{7}, n))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestCorruptSecrets: a stored row that does not decode, or holds no sealed
// failure key, a failure key of the wrong size or a malformed generation, is
// a corrupt row. Secrets answers ErrCorrupt naming accounts.secrets, and
// EnsureSecrets leaves the row as stored.
func TestCorruptSecrets(t *testing.T) {
	for _, c := range []struct {
		store func(t *testing.T, o *opened) *opened
		name  string
	}{
		{func(t *testing.T, o *opened) *opened { return putSecrets(sealedFailure(t, 5), generation)(t, o) }, "a short failure key"},
		{func(t *testing.T, o *opened) *opened { return putSecrets(sealedFailure(t, 32), "short")(t, o) }, "a short generation"},
		{func(t *testing.T, o *opened) *opened {
			return putSecrets(sealedFailure(t, 32), strings.ToUpper(generation))(t, o)
		}, "an upper-case generation"},
		{putSecrets("", ""), "no keys"},
		{undecodableSecrets, "a row that does not decode"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := c.store(t, openFresh(t))
			stored := readRawSecrets(t, o)
			var found bool
			err := o.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
				_, found, err = o.t.Secrets(r, keyFile)
				return err
			})
			if !errors.Is(err, bolttable.ErrCorrupt) || !strings.Contains(err.Error(), "accounts.secrets") {
				t.Errorf("Secrets = found %t, %v; want ErrCorrupt naming accounts.secrets", found, err)
			}
			if err := ensureSecretsUnder(t, o, keyFile); err != nil && !errors.Is(err, bolttable.ErrCorrupt) {
				t.Errorf("EnsureSecrets = %v, want nil or ErrCorrupt", err)
			}
			if after := readRawSecrets(t, o); after != stored {
				t.Errorf("after EnsureSecrets the row reads %+v, want it as stored, %+v", after, stored)
			}
		})
	}
}

var opRestore = store.Op{Name: "test.restore", Kind: store.KindAction}

func TestRestoreSteps(t *testing.T) {
	o := openFresh(t)
	ctx := t.Context()
	u := owner("owner")
	if err := o.s.CreateInitialUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		sess := &access.Session{
			CreatedAt: t0, LastActivity: t0, AuthTime: t0, ID: "session-" + strconv.Itoa(i),
			TokenHash: access.NewHash("token-" + strconv.Itoa(i)), AuthMethod: access.MethodPassword, UserID: u.ID, MultiFactor: true,
		}
		if err := o.s.CreateSession(ctx, sess); err != nil {
			t.Fatal(err)
		}
	}
	keys := []*access.Key{
		{CreatedAt: t0, KeyHash: access.NewHash("key-a"), Label: "sonarr script", Scopes: []string{"read"}, UserID: u.ID},
		{CreatedAt: t0.Add(time.Hour), KeyHash: access.NewHash("key-b"), Label: "backup", Scopes: []string{"admin"}, UserID: u.ID},
	}
	for _, k := range keys {
		if err := o.s.CreateAPIKey(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	var names []store.RestoredKey
	err := o.st.Write(ctx, opRestore, func(tx *store.Tx) error {
		if err := o.t.DeleteSessions(tx); err != nil {
			return err
		}
		var err error
		names, err = o.t.KeyNames(tx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := o.s.SessionsByUserID(ctx, u.ID); err != nil || len(got) != 0 {
		t.Errorf("sessions after DeleteSessions = %d, %v; want none", len(got), err)
	}
	if n := userCount(t, o.s); n != 1 {
		t.Errorf("users after DeleteSessions = %d, want the owner kept", n)
	}
	want := []store.RestoredKey{
		{Kind: "api", Name: "sonarr script", CreatedAt: t0},
		{Kind: "api", Name: "backup", CreatedAt: t0.Add(time.Hour)},
	}
	if !slices.EqualFunc(names, want, func(a, b store.RestoredKey) bool {
		return a.Kind == b.Kind && a.Name == b.Name && a.CreatedAt.Equal(b.CreatedAt)
	}) {
		t.Errorf("KeyNames = %v, want %v", names, want)
	}
	if got, err := o.s.ListAPIKeys(ctx); err != nil || len(got) != 2 {
		t.Errorf("keys after the restore steps = %d, %v; want both kept", len(got), err)
	}
}

var opHeldPublish = store.Op{Name: "test.publish", Kind: store.KindPublish}

// TestReadsDuringPublish holds the writer in a large publish for 500 ms and
// requires every account read to answer well inside it.
func TestReadsDuringPublish(t *testing.T) {
	const hold, bound = 500 * time.Millisecond, 100 * time.Millisecond
	o := openFresh(t)
	ctx := t.Context()
	u := owner("owner")
	if err := o.s.CreateInitialUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	sess := &access.Session{CreatedAt: t0, LastActivity: t0, AuthTime: t0, ID: "held", TokenHash: access.NewHash("held-token"), UserID: u.ID, MultiFactor: true}
	key := &access.Key{CreatedAt: t0, KeyHash: access.NewHash("held-key"), UserID: u.ID}
	if err := o.s.CreateSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if err := o.s.CreateAPIKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	holding, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- o.st.Write(context.WithoutCancel(ctx), opHeldPublish, func(*store.Tx) error {
			close(holding)
			timer := time.NewTimer(hold)
			defer timer.Stop()
			<-timer.C
			return nil
		})
	}()
	<-holding
	start := time.Now()
	reads := map[string]func() error{
		"UserByID":        func() error { _, _, err := o.s.UserByID(ctx, u.ID); return err },
		"UserByUsername":  func() error { _, _, err := o.s.UserByUsername(ctx, u.Username); return err },
		"SessionByHash":   func() error { _, _, err := o.s.SessionByHash(ctx, sess.TokenHash); return err },
		"APIKeyByHash":    func() error { _, _, err := o.s.APIKeyByHash(ctx, key.KeyHash); return err },
		"ListAPIKeys":     func() error { _, err := o.s.ListAPIKeys(ctx); return err },
		"UserCount":       func() error { _, err := o.s.UserCount(ctx); return err },
		"UnreportedLocks": func() error { _, err := o.s.UnreportedLocks(ctx); return err },
	}
	for _, name := range slices.Sorted(maps.Keys(reads)) {
		before := time.Now()
		if err := reads[name](); err != nil {
			t.Errorf("%s during the publish: %v", name, err)
		}
		if d := time.Since(before); d > bound {
			t.Errorf("%s took %v while a publish held the writer, want under %v", name, d, bound)
		}
	}
	if d := time.Since(start); d >= hold {
		t.Errorf("the reads took %v, not inside the %v publish", d, hold)
	}
	if err := <-done; err != nil {
		t.Fatalf("the held publish: %v", err)
	}
}
