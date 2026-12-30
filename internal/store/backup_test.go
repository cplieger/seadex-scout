package store_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

const plainURL = "http://sonarr:8989"

// sections are the settings a test saves by itself.
var sections = settings.New(sealed.NewEphemeral())

// sealedKey is Sonarr's key as st keeps it, sealed; "" for none.
func sealedKey(t *testing.T, st *store.Store) (text string) {
	t.Helper()
	storetest.Read(t, st, func(r *store.ReadTx) (err error) {
		text, _, err = store.One(r, store.Column[string], "select text from settings_secrets where text is not null")
		return err
	})
	return text
}

// fill gives st one row of each kind a restore treats in its own way.
func fill(t *testing.T, st *store.Store) {
	t.Helper()
	storetest.Save(t, st, sections.Sonarr, settings.ArrConnection{URL: plainURL}, "api_key", "sentinel-key")
	storetest.Write(t, st, func(tx *store.Tx) error {
		for _, q := range []string{
			`insert into catalogue (al_id, body) values (1, '{}')`,
			`update catalogue_fetch set fetched_at = 5`,
			`update map_release set tag = 'v1'`,
			`insert into map_entries (al_id, record) values (1, '{}')`,
			`insert into health (component, facts, since_at) values ('seadex', '{}', 1)`,
			`insert into overrides (al_id, record, version, saved_at, tag, from_tag, attempt) values (1, '{}', 1, 1, 'tag-1', '', '')`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return saveKey("before")(tx)
	})
}

// TestBackupHoldsNoSecret: neither a backup nor a download carries a sealed
// key or what a check finds again.
func TestBackupHoldsNoSecret(t *testing.T) {
	st := storetest.Open(t)
	fill(t, st)
	key := sealedKey(t, st)
	name := storetest.Backup(t, st)
	folder, err := st.Backups().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	kept, err := os.Open(filepath.Join(folder.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	download, err := st.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for what, f := range map[string]*os.File{"the backup": kept, "the download": download} {
		data, err := io.ReadAll(f)
		if err := errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		if key == "" || bytes.Contains(data, []byte(key)) || !bytes.Contains(data, []byte(plainURL)) {
			t.Errorf("%s: a secret %t, the settings %t", what, bytes.Contains(data, []byte(key)), bytes.Contains(data, []byte(plainURL)))
		}
	}
	if left, err := os.ReadDir(folder.Dir); err != nil || len(left) != 2 {
		t.Errorf("the folder holds %v after a backup and a download, %v; want the backup of both files alone", left, err)
	}
}
