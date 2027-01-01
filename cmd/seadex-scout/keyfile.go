package main

import (
	"context"
	"errors"
	"fmt"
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
	// another installation, from before or of no use, "" for the right one. useless is why it
	// is of no use, and later since when the store has had another key.
	lost, useless string
	since, later  time.Time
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
	case !is.Newer.IsZero():
		closeKeyFile(kf)
		k.lost, k.later = health.KeyFileOlder().Name, is.Newer
		slog.Error("store.key.older", "detail", "the key file is one from before, and since later_key_at the store has had another, so no stored key opens and no authenticator app is accepted; stop the container, put the later one back at this path and start it. "+
			"If that is lost for good, `docker exec <container> /seadex-scout admin new-key` goes on with this one", "path", path, "later_key_at", is.Newer)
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

// renew makes a key file in place of one that is lost for good, for the next start, and answers
// how many stored values open no more. Where one from before is there, it goes on with that.
func (k *keyFile) renew(ctx context.Context) (gone int, err error) {
	if k.sealer.KeyIDs().Current != "" {
		return 0, accessadmin.ErrKeyThere
	}
	kf, err := sealed.OpenKeyFile(ctx, k.path)
	if err != nil { // a file is there, and of no use
		return 0, errors.Join(accessadmin.ErrKeyThere, err)
	}
	defer closeKeyFile(kf)
	is, err := k.fits(ctx, kf.Sealer())
	switch {
	case err != nil:
		return 0, err
	case kf.Sealer().KeyIDs().Current == "":
		if err := kf.Create(ctx); errors.Is(err, sealed.ErrKeyExists) {
			return 0, accessadmin.ErrKeyThere
		} else if err != nil {
			return 0, err
		}
	case is.Newer.IsZero():
		return 0, accessadmin.ErrKeyThere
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

// conditions say that the key file is missing, another one, from before or of no use.
func (k *keyFile) conditions() []health.Condition {
	if k.lost == "" {
		return nil
	}
	c := health.Condition{Code: k.lost, Level: health.LevelProblem, Since: k.since.UTC().Truncate(time.Second)}
	c.Facts.SetText("path", health.Text(k.path))
	if k.useless != "" {
		c.Facts.SetText("reason", health.Text(k.useless))
	}
	if !k.later.IsZero() {
		c.Facts.SetInstant("later_key_at", k.later)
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
