package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/cplieger/access/accessadmin"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
)

// keyFileWait is how long a start waits for another process's key file
// lease before it runs without a key, so a second holder costs sign-in, not
// the whole start.
const keyFileWait = 10 * time.Second

// keyFile is the key file as the store was found with it at the start.
type keyFile struct {
	// sealer holds no key while err or lost is set: nothing stored opens then, and nothing new
	// is sealed, which would leave values of two keys in the store.
	sealer *sealed.Sealer
	// err is why a first start could make none.
	err error
	// set are the open files of the store, nil while none is open.
	set *sqlitestore.Set
	// path is where it lies.
	path string
	// lost is the code of what stands since then, health's for a key file that is missing, of
	// another installation or of no use, "" for the right one. useless is why it is of no use.
	lost, useless string
	since         time.Time
}

// useless is what each reason of health.KeyFileUnusable means and what helps.
func useless(reason string) string {
	const so, restart = ", so no stored key opens and no authenticator app is accepted; ", ", then start the container again"
	switch reason {
	case "damaged":
		return "there is no key in the key file" + so + "stop the container and put your copy back at this path" + restart + ". " +
			"If no copy is left, move the file away, and `docker exec <container> /seadex-scout admin new-key` makes a new one"
	case "wrong_owner":
		return "the key file, its folder or the lock file beside it belongs to another user than seadex-scout's" + so +
			fmt.Sprintf("run `chown -R %d:%d` as root on that folder of the server", os.Getuid(), os.Getgid()) + restart
	case "no_access":
		return fmt.Sprintf("user %d may not read the key file, or not write in its folder", os.Getuid()) + so + "give it these rights" + restart
	}
	return "the key file cannot be used" + so + "error_kind says why: repair that" + restart
}

// settleKeys finds out what the key file kf at path is to set, and makes one on a first start
// alone: a new key opens none of the stored values. openErr is why kf did not open.
func settleKeys(ctx context.Context, set *sqlitestore.Set, path string, kf *sealed.KeyFile, openErr error, now time.Time) *keyFile {
	k := &keyFile{sealer: kf.Sealer(), set: set, path: path, since: now}
	if openErr != nil {
		k.lost, k.useless = health.KeyFileUnusable().Name, sealed.UnusableReason(openErr)
		slog.Error("store.key.unread", "detail", useless(k.useless), "path", path, "reason", k.useless, "error", openErr)
		return k
	}
	is, err := k.fits(ctx, k.sealer)
	switch {
	case is.Foreign:
		closeKeyFile(kf) // which takes the key out of each sealer of it
		k.lost = health.KeyFileForeign().Name
		slog.Error("store.key.foreign", "detail", "the key file belongs to another installation, so no stored key opens and no authenticator app is accepted; stop the container, put the right one back at this path and start it", "path", path)
	case k.sealer.KeyIDs().Current != "":
	case err != nil:
		k.lost = health.KeyFileMissing().Name
		slog.Error("store.key.unchecked", "detail", "key file missing, and nobody can tell what was sealed with it; no new one is made", "path", path, "error", err)
	case is.Sealed > 0:
		k.lost = health.KeyFileMissing().Name
		slog.Error("store.key.missing", "detail", "the key file is missing beside sealed values, so no stored key opens and no authenticator app is accepted; stop the container, put your copy back at this path and start it. "+
			"If it is lost for good, `docker exec <container> /seadex-scout admin new-key` makes a new one", "path", path)
	default:
		k.create(ctx, kf)
	}
	return k
}

// fits counts what is sealed and says whether it was with the key of s.
func (k *keyFile) fits(ctx context.Context, s *sealed.Sealer) (sqlitestore.Key, error) {
	if k.set == nil {
		return sqlitestore.Key{}, errors.New("no file of the store is open")
	}
	return k.set.CheckKey(ctx, s)
}

// create makes the key file of a first start, and tells the store its name: else the file of
// another installation that comes before the next start would pass for the right one.
func (k *keyFile) create(ctx context.Context, kf *sealed.KeyFile) {
	if k.err = kf.Create(ctx); k.err != nil {
		slog.Error("store.key.create_failed", "detail", "key file not created; sign-in is unavailable until it is", "path", k.path, "error", k.err)
		return
	}
	slog.Info("store.key.created", "detail", "key file created; copy it to a separate place now, because losing every copy loses every stored secret", "path", k.path)
	if err := k.set.NewKey(ctx, k.sealer); err != nil {
		slog.Warn("store.key.unnoted", "detail", "the store could not note the name of the new key file; the next start does", "error", err)
	}
}

// renew makes a key file in place of one that is lost for good, for the next start, and
// answers how many stored values open no more.
func (k *keyFile) renew(ctx context.Context) (gone int, err error) {
	if _, err = os.Lstat(k.path); !errors.Is(err, fs.ErrNotExist) {
		return 0, errors.Join(accessadmin.ErrKeyThere, err)
	}
	is, err := k.fits(ctx, &sealed.Sealer{})
	if err != nil {
		return 0, err
	}
	kf, err := sealed.OpenKeyFile(ctx, k.path)
	if err != nil {
		return 0, err
	}
	defer closeKeyFile(kf)
	if err := kf.Create(ctx); err != nil {
		if errors.Is(err, sealed.ErrKeyExists) {
			err = accessadmin.ErrKeyThere
		}
		return 0, err
	}
	return is.Sealed, k.set.NewKey(ctx, kf.Sealer())
}

// cursors seals the places in lists, which need no key that outlives the process.
func (k *keyFile) cursors() *sealed.Sealer {
	if k.sealer.KeyIDs().Current == "" {
		return sealed.NewEphemeral()
	}
	return k.sealer
}

// conditions say that the key file is missing, another one or of no use.
func (k *keyFile) conditions() []health.Condition {
	if k.lost == "" {
		return nil
	}
	c := health.Condition{Code: k.lost, Level: health.LevelProblem, Since: k.since.UTC().Truncate(time.Second)}
	c.Facts.SetText("path", health.Text(k.path))
	if k.useless != "" {
		c.Facts.SetText("reason", health.Text(k.useless))
	}
	return []health.Condition{c}
}

// closeKeyFile closes kf, nil when it did not open. Call it after the
// stores that use its Sealer.
func closeKeyFile(kf *sealed.KeyFile) {
	if kf == nil {
		return
	}
	if err := kf.Close(); err != nil {
		slog.Error("store.key.close_failed", "error", err)
	}
}
