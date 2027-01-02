package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/cplieger/access/accessadmin"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// keyFileWait is how long a start waits for another process's key file
// lease before it runs without a key, so a second holder costs sign-in, not
// the whole start.
const keyFileWait = 10 * time.Second

// keyLookLimit is the longest one look at the key file takes, whose folder can be a share that
// does not answer, and keyLookEvery the time between two of them.
const (
	keyLookLimit = 10 * time.Second
	keyLookEvery = time.Minute
)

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
	now           func() time.Time
	// gone is that the key file at path is not the one whose key the app has in memory,
	// nil while it is (look), and turn is held by the one look that runs.
	gone atomic.Pointer[absence]
	turn chan struct{}
	// withData reports that the folder of the data is gone now and the key file was in it, for
	// which the condition store_gone speaks. nil is never.
	withData func() bool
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
	return "the key file cannot be used" + so + "error_type says why: repair that" + restart
}

// settleKeys finds out what the key file kf at path is to set, and makes one on a first start
// alone: a new key opens none of the stored values. openErr is why kf did not open.
func settleKeys(ctx context.Context, set *sqlitestore.Set, path string, kf *sealed.KeyFile, openErr error, now func() time.Time) *keyFile {
	k := &keyFile{sealer: kf.Sealer(), set: set, path: path, since: now(), now: now, turn: make(chan struct{}, 1)}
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
		slog.Error("store.key.foreign", "detail", "the key file belongs to another installation, so no stored key opens and no authenticator app is accepted; stop the container, put the right one back at this path and start it. "+
			"If it is lost for good, move this file away, and `docker exec <container> /seadex-scout admin new-key` makes a new one", "path", path)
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

// absence is that the key file is not in its place: since when, goneReason's word for what lies
// there, and whether the log has a line of it.
type absence struct {
	since  time.Time
	reason string
	told   bool
}

// look finds out whether the key file is no longer in its place, or another one lies there, while
// the app has its key in memory. A look without an answer in keyLookLimit counts as that, since a
// start could not read the file either. Without a key in memory there is none to lose.
func (k *keyFile) look(ctx context.Context) (gone bool) {
	want := k.sealer.KeyIDs().Current
	if want == "" {
		return false
	}
	is, err := k.inFile(ctx)
	was := k.gone.Load()
	switch {
	case ctx.Err() != nil:
		return was != nil
	case is == want:
		if was != nil && k.gone.CompareAndSwap(was, nil) && was.told {
			slog.InfoContext(ctx, "store.key.back", "detail", "the key file is in its place again", "path", k.path)
		}
		return false
	}
	k.noteGone(ctx, was, err)
	return true
}

// noteGone notes the absence that a look has found after was, and tells the log of it, once for each
// reason. err is why the key could not be read there.
func (k *keyFile) noteGone(ctx context.Context, was *absence, err error) {
	found := &absence{since: k.now(), reason: goneReason(err)}
	if was != nil {
		found.since, found.told = was.since, was.told && was.reason == found.reason
	}
	// Whoever has put a file back that is not the right one learns it from the next line.
	tell := !found.told && !k.goneWithData()
	found.told = found.told || tell
	if (was == nil || *was != *found) && k.gone.CompareAndSwap(was, found) && tell {
		args := []any{"detail", goneWords(found.reason) + ", and seadex-scout alone still has its key. " + wirespec.PutKeyFileBack, "path", k.path, "reason", found.reason}
		if err != nil {
			args = append(args, "error", err)
		}
		slog.ErrorContext(ctx, "store.key.gone", args...)
	}
}

// liesIn has gone, which reports that the folder dir of the data is gone, speak for the key file too
// when that lies in it.
func (k *keyFile) liesIn(dir string, gone func() bool) {
	if in, err := filepath.Rel(dir, k.path); err == nil && filepath.IsLocal(in) {
		k.withData = gone
	}
}

func (k *keyFile) goneWithData() bool { return k.withData != nil && k.withData() }

// goneReason is one word for what lies in the place of the key file, from the error of inFile.
func goneReason(err error) string {
	switch {
	case err == nil:
		return "another_key"
	case errors.Is(err, sealed.ErrNoKey):
		return "missing"
	case errors.Is(err, context.DeadlineExceeded):
		return "no_answer"
	}
	return sealed.UnusableReason(err)
}

// goneWords is what is the matter at the path of the key file, for each word of goneReason.
func goneWords(reason string) string {
	switch reason {
	case "missing":
		return "the key file is no longer in its place"
	case "another_key":
		return "the file in the place of the key file has the key of another installation"
	case "no_answer":
		return "the folder of the key file does not answer"
	case "damaged":
		return "there is no key in the file in the place of the key file"
	case "wrong_owner":
		return fmt.Sprintf("the key file, its folder or the lock file beside it belongs to another user than seadex-scout's, so run `chown -R %d:%d` as root on that folder of the server", os.Getuid(), os.Getgid())
	case "no_access":
		return fmt.Sprintf("user %d may not read the key file", os.Getuid())
	}
	return "the file in the place of the key file cannot be used, for what error_type says"
}

// inFile is the name of the key in the file at path, or why it has none.
func (k *keyFile) inFile(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, keyLookLimit)
	defer cancel()
	select {
	case k.turn <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	type found struct {
		err error
		id  string
	}
	answer := make(chan found, 1)
	go func() { // a folder that hangs holds it, and no more than one
		defer func() { <-k.turn }()
		o, err := sealed.OpenKeyFileReadOnly(ctx, k.path, sealed.WithLogger(slog.New(slog.DiscardHandler)))
		answer <- found{id: o.KeyIDs().Current, err: err}
	}()
	select {
	case f := <-answer:
		return f.id, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ending is how the app ends its own process, which then starts again.
type ending struct {
	cancel context.CancelCauseFunc
	// key is the key file, nil until the start has looked at it.
	key atomic.Pointer[keyFile]
}

// begin ends the process for cause at once, or as soon as the key file is back while only the
// process has its key. It returns when it has, or when ctx ends.
func (e *ending) begin(ctx context.Context, cause error) {
	k := e.key.Load()
	if k != nil && k.look(ctx) {
		slog.WarnContext(ctx, "app.restart.postponed", "detail", "seadex-scout has to start again, and waits with that for its key file. "+wirespec.PutKeyFileBack, "cause", cause)
		t := time.NewTicker(keyLookEvery)
		defer t.Stop()
		for k.look(ctx) {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}
	e.cancel(cause)
}

// refusesNew is why the app makes no new key file now, nil where renew tells it or makes one. It
// says what comes first where a file lies at the path and is not the one the app runs with.
func (k *keyFile) refusesNew(ctx context.Context) *keyRefusal {
	if k.look(ctx) {
		return &keyRefusal{Code: health.KeyFileGone().Name, Say: wirespec.PutKeyFileBack}
	}
	if k.sealer.KeyIDs().Current != "" {
		return nil
	}
	kf, err := sealed.OpenKeyFile(ctx, k.path)
	if err != nil {
		return &keyRefusal{Code: health.KeyFileUnusable().Name, Say: useless(sealed.UnusableReason(err))}
	}
	defer closeKeyFile(kf)
	is, err := k.fits(ctx, kf.Sealer())
	switch {
	case err != nil || kf.Sealer().KeyIDs().Current == "" || !is.Newer.IsZero():
		return nil
	case is.Foreign:
		return &keyRefusal{
			Code: health.KeyFileForeign().Name,
			Say:  "the key file belongs to another installation. Put the right one back in its place and start seadex-scout again. If that one is lost for good, move this file away first, then run this command again",
		}
	}
	return &keyRefusal{Code: keyThere, Say: "the right key file is in its place, so it needs no new one. Start seadex-scout again, and it goes by that file"}
}

// keyThere is the library's code for a key file that is there.
const keyThere = "key_there"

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

// conditions say that the key file is missing, another one, from before, of no use or taken away.
func (k *keyFile) conditions(ctx context.Context) []health.Condition {
	code, since := k.lost, k.since
	at := k.gone.Load()
	if at != nil && !at.told && !k.goneWithData() { // the data is back, and nobody has looked since
		k.look(ctx)
		at = k.gone.Load()
	}
	if at != nil && at.told {
		code, since = health.KeyFileGone().Name, at.since
	}
	if code == "" {
		return nil
	}
	c := health.Condition{Code: code, Level: health.LevelProblem, Since: since.UTC().Truncate(time.Second)}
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
