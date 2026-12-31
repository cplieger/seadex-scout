package signin

import (
	"context"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
)

// Part is what the app itself keeps beside the people, in their file: the one
// key their second factors are sealed with, itself sealed with the key file.
var Part = sqlitestore.Part{
	Name:     "scout_signin",
	Steps:    []sqlitestore.Step{{SQL: `create table scout_signin (name text not null primary key check (name = 'key'), sealed_key text not null) strict, without rowid`}},
	NoBackup: []string{"scout_signin"},
	Sealed:   []string{"scout_signin.sealed_key"},
	// The people of today stay, and so does what opens their second factors.
	Restored: keepKey,
	WentBack: keepKey,
}

func keepKey(ctx context.Context, today, tx *sqlitestore.Tx) error {
	if today == nil {
		return nil
	}
	key, err := readKey(ctx, today)
	if err != nil || key == "" {
		return err
	}
	return writeKey(ctx, tx, key)
}

func readKey(ctx context.Context, q sqlitestore.Queryer) (string, error) {
	key, _, err := sqlitestore.One(ctx, q, func(r *sql.Rows) (k string, err error) {
		err = r.Scan(&k)
		return k, err
	}, "select sealed_key from scout_signin")
	return key, err
}

func writeKey(ctx context.Context, tx *sqlitestore.Tx, key string) error {
	_, err := tx.ExecContext(ctx, "insert into scout_signin (name, sealed_key) values ('key', ?) on conflict (name) do update set sealed_key = excluded.sealed_key", key)
	return err
}

// SealedKey is the key as db keeps it, "" before the first start.
func SealedKey(ctx context.Context, db *sqlitestore.DB) (key string, err error) {
	err = db.Read(ctx, func(ctx context.Context, t *sqlitestore.Tx) error {
		key, err = readKey(ctx, t)
		return err
	})
	return key, err
}

const (
	keyLen     = 32
	keyPurpose = sealed.Purpose("seadex-scout/signin/key/v1")
)

// keys are what the sign-in counts failures and seals with.
type keys struct{ failures, devices, codes []byte }

// keysOf are the keys made of the one db keeps sealed, which the first start
// makes. One that does not open is no reason for a new one: the second factors
// of the people were sealed with it.
func keysOf(ctx context.Context, db *sqlitestore.DB, file *sealed.Sealer) (*keys, error) {
	from, err := firstKey(ctx, db, file)
	if err != nil {
		return nil, err
	}
	k := &keys{}
	for info, into := range map[string]*[]byte{"failures": &k.failures, "devices": &k.devices, "codes": &k.codes} {
		if *into, err = hkdf.Expand(sha256.New, from, "seadex-scout "+info, keyLen); err != nil {
			return nil, fmt.Errorf("signin: %w", err)
		}
	}
	return k, nil
}

func firstKey(ctx context.Context, db *sqlitestore.DB, file *sealed.Sealer) ([]byte, error) {
	kept, err := SealedKey(ctx, db)
	if err != nil {
		return nil, err
	}
	if kept != "" {
		text, _, openErr := file.OpenAtRest(keyPurpose, kept)
		if openErr != nil {
			return nil, openErr
		}
		key, decodeErr := base64.StdEncoding.DecodeString(string(text))
		if decodeErr != nil || len(key) != keyLen {
			return nil, errors.New("signin: the sealed key of the sign-in is no key")
		}
		return key, nil
	}
	key := make([]byte, keyLen)
	_, _ = rand.Read(key) // it never fails
	kept, err = file.SealAtRest(keyPurpose, []byte(base64.StdEncoding.EncodeToString(key)))
	if err != nil {
		return nil, err
	}
	return key, db.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error { return writeKey(ctx, tx, kept) })
}
