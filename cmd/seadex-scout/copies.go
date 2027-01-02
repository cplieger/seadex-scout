package main

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// backupPlace is where somebody mounts other folders for the backups, such as a share.
const backupPlace = "/backups"

// errAgain is the run context's cause once a person has asked for a backup back: the process
// ends, and its next start brings the backup back before it opens the store.
var errAgain = errors.New("somebody has asked for a backup back, which the next start does")

var errKeyGone = errors.New("the key file is gone, and a restart would lose its key")

// copies are the backups of the store and the calls over them, from before the store is open.
type copies struct {
	files *store.Files
	calls *backupapi.Calls
	// people keep the security log, nil while they are not open.
	people atomic.Pointer[signin.Service]
	// zone is that of the settings, nil for the clock of the container.
	zone atomic.Pointer[time.Location]
	// begun is that the start could look whether somebody has confirmed the settings.
	begun bool
	// reach is how people reach the app, nil before they can, and st the open store.
	reach atomic.Pointer[reach]
	st    *store.Store
	now   func() time.Time
}

// newCopies answers the backups of files.
func newCopies(d *composeDeps, files *store.Files) (*copies, error) {
	c := &copies{files: files, now: d.clock.Now}
	var err error
	c.calls, err = wirespec.Backups(&wirespec.BackupsBehind{
		Files: files, Section: d.schema.settings.Backups, Place: cmp.Or(d.backupPlace, backupPlace),
		Who: server.Who, Before: c.before, Restart: d.again, Zone: c.zone.Load,
	})
	return c, err
}

// signs are what an installation of before has left when its store is gone: the key file, and a
// backup of ours among those of other apps in place or in a folder there.
func signs(key, place string) []string {
	return []string{key, filepath.Join(place, store.FileName+"-*.db"), filepath.Join(place, "*", store.FileName+"-*.db")}
}

// openCopies are the backups of the store that d opens, whose changes the open pages hear of.
func openCopies(d *composeDeps) (*copies, error) {
	opts := d.open
	opts.Now, opts.Signs = d.clock.Now, signs(d.keyPath, cmp.Or(d.backupPlace, backupPlace))
	changed := opts.OnFactsChanged
	var c *copies
	opts.OnFactsChanged = func() {
		c.calls.Changed()
		if changed != nil {
			changed()
		}
	}
	opts.KeepAll = func() bool { return c.allStay() }
	files, err := store.NewFiles(d.dir, opts)
	if err != nil {
		return nil, err
	}
	c, err = newCopies(d, files)
	return c, err
}

// carryOut brings back what somebody asked for while the app ran, before the store opens.
// Where it cannot be, the app goes on with the store it finds, and the calls say why.
func (c *copies) carryOut(ctx context.Context) {
	if err := c.files.Backups.CarryOut(ctx); err != nil {
		slog.Warn("store.restore.failed", "detail", "the backup that somebody asked for was not brought back; the store is as it was, and the state of the backups says why", "error", err)
	}
}

// begin takes over what the open store st and re say, once both are there.
func (c *copies) begin(ctx context.Context, st *store.Store, re *reach, zone settingsapi.TimeZone) {
	c.people.Store(re.people)
	c.st = st
	c.reach.Store(re)
	c.noteSignIn(ctx)
	c.setZone(zone)
	if err := c.calls.Apply(ctx); err != nil {
		slog.Warn("backup.settings.unread", "detail", "the settings of the backups could not be read; no backup is removed until they can", "error", err)
	}
}

// before refuses what starts the app again while only its memory has the key of the key file, and
// notes what it lets through.
func (c *copies) before(ctx context.Context, a backupapi.Act) error { //nolint:gocritic // hugeParam: the library's own form
	if re := c.reach.Load(); (a.Does == backupapi.DeedRestore || a.Does == backupapi.DeedBack) && re != nil && re.key.look(ctx) {
		return errKeyGone // the server answers it with its code, but for a file that went away just now
	}
	return c.note(ctx, a)
}

// note writes down who is about to do what to the backups: in the log, and in the security log
// of the accounts, which a restore leaves as it is once there is an owner. An error stops the act.
func (c *copies) note(ctx context.Context, a backupapi.Act) error { //nolint:gocritic // hugeParam: the library's own form
	what := logattr.Text(cmp.Or(string(a.Run), string(a.State), string(a.Folder), "the app's own folder"))
	slog.InfoContext(ctx, "backup.act.asked", "act", string(a.Does), "by", cmp.Or(server.Who(ctx), "the code of the setup"), "what", what)
	if people := c.people.Load(); people != nil {
		p, _ := accesswire.Principal(ctx)
		return people.Note(ctx, p, "backup."+string(a.Does), what)
	}
	return nil
}

// older reports that something lies beside the store st that its settings could delete and that
// no finished check tells of: a backup, or what a restore brought back.
func (c *copies) older(ctx context.Context, st *store.Store) bool {
	if st.Lost() || st.BroughtBack() {
		return true
	}
	own, err := c.files.Backups.List(ctx)
	return err != nil || len(own.Backups) > 0 || c.calls.Found(ctx)
}

// allStay reports that nothing may go by its age, neither a backup nor a finished check: the
// start could not look whether somebody has confirmed the settings, or nobody can sign in, or
// that was so within the last day, in which nobody may have had the time to look.
func (c *copies) allStay() bool {
	re := c.reach.Load()
	if re == nil || !c.begun || re.lockedOut() {
		return true
	}
	is, ended := c.st.ShutOut()
	return is || !ended.IsZero() && c.now().Sub(ended) < settingsapi.SpareTime
}

// noteSignIn notes in the store whether nobody can sign in, for allStay after the next start.
func (c *copies) noteSignIn(ctx context.Context) {
	if err := c.st.NoteShutOut(ctx, c.reach.Load().lockedOut()); err != nil && ctx.Err() == nil && !store.NoSaves(err) {
		slog.Warn("store.sign_in.unnoted", "detail", "whether nobody can sign in could not be noted for the next start; the next try comes in a minute", "error", err)
	}
}

// setZone takes over the time zone of the settings.
func (c *copies) setZone(zone settingsapi.TimeZone) {
	at, err := zone.Location()
	if err != nil {
		slog.Warn("settings.value.refused", "setting", settings.SectionGeneral+".time_zone", "detail", "the time zone of the settings is not known here; the clock of the container counts", "time_zone", string(zone), "error", err)
	}
	c.zone.Store(at)
}

// sayLost tells the start's log what somebody does whose store is gone, with st in its place.
func sayLost(ctx context.Context, st *store.Store, key string) {
	at, err := st.Files().Left(ctx)
	if len(at) > 1 { // then this key file can be one that the app has made since
		at = slices.DeleteFunc(at, func(p string) bool { return p == key })
	}
	if err != nil {
		slog.Warn("store.signs.unread", "detail", "could not look everywhere for what the store that is gone has left", "error", err)
	}
	slog.Error("store.data.missing", "found_at", at, "detail", "the store is gone, and a backup or the key file of it is still here. To bring a backup back, stop the container, "+
		"find it with `docker compose run --rm seadex-scout store backups` and take it back with `docker compose run --rm seadex-scout store restore <backup>`. "+
		"To begin with nothing, set seadex-scout up in the web UI with the code that `docker exec <container> /seadex-scout admin setup-token` prints. "+
		"With that code the calls under /api/backups/setup/ bring a backup back too, while seadex-scout runs. No check runs before you have done one of the two")
}

// waitsForPerson looks this often whether somebody has set the app up.
const waitsForPerson = time.Minute

// runNights makes the backups of each night until ctx ends. It waits until somebody has set
// the app up, since a backup of nothing would ask the first person for the code of the setup.
func (c *composed) runNights(ctx context.Context) {
	for !c.setUp(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(waitsForPerson):
		}
	}
	c.db.db.Files().Backups.Nights(ctx, c.copies.calls.Night)
}

// setUp reports that somebody has set the app up. Beside what a lost store has left that is the
// choice to begin with nothing, and only somebody who is there can have made it.
func (c *composed) setUp(ctx context.Context) bool {
	is, err := c.reach.owned(ctx)
	if !c.db.db.Lost() {
		return is || err != nil // what there is beside lost accounts is worth a backup
	}
	if !is {
		return false
	}
	if err = c.db.db.StartFresh(ctx); err != nil {
		if !store.NoSaves(err) {
			slog.Warn("store.loss.unsettled", "detail", "somebody has set the app up anew, and the store could not note it; the next try comes in a minute", "error", err)
		}
		return false
	}
	c.ex.Weigh(ctx)     // the loss holds no check back any more
	c.observeSchedule() // from now on one has a deadline
	c.wake()            // the loss is over
	return true
}
