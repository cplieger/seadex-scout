package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/access/door"
	"github.com/cplieger/access/rights"
	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/bolttable/v2/copies"
	"github.com/cplieger/go/api"
	"github.com/cplieger/go/api/serve"
	"github.com/cplieger/go/core/sealed"
	copycalls "github.com/cplieger/go/parts/copies"
	"github.com/cplieger/go/parts/jobs"
	"github.com/cplieger/go/parts/messages"
	"github.com/cplieger/go/parts/problems"
	settingcalls "github.com/cplieger/go/parts/settings"
	"github.com/cplieger/go/process/command"
	"github.com/cplieger/go/process/health"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/go/process/measure"
	"github.com/cplieger/go/process/problem"
)

// apiVersion is the version of the calls: the first number changes when one
// is removed or means something else, the second when one is added.
const apiVersion = "0.1"

// The app's own permissions.
const (
	libraryRead = "library.read"
	libraryHide = "library.hide"
	checksRun   = "checks.run"
	feedManage  = "feed.manage"

	correctionsEdit = "corrections.edit"
	releasesSend    = "releases.send"
)

const (
	appName     = "seadex-scout"
	kindLibrary = "library"

	kindCorrections = "corrections"
	kindSent        = "sent"
)

func permissions() []rights.Permission {
	all := []rights.Permission{
		{Name: libraryRead, About: "See the library and how it stands against SeaDex."},
		{Name: libraryHide, About: "Hide lines of the library until SeaDex recommends something else, show them again, and mark them as seen."},
		{Name: checksRun, About: "Start a check."},
		{Name: correctionsEdit, About: "Say where an entry of SeaDex stands in Sonarr and Radarr, in place of the ID map."},
		{Name: releasesSend, About: "Let Sonarr and Radarr fetch a release."},
		{Name: feedManage, About: "See the feeds' API keys and change them.", Grave: true},
		{Name: "settings.read", About: "See the settings, never their secrets."},
		{Name: "settings.edit", About: "Change when it checks and what is left out."},
		{Name: "connections.edit", About: "Change the library servers, Prowlarr and the AnimeBytes account.", Grave: true},
	}
	brought := [...]api.Permission{jobs.Read, jobs.Stop, problems.Read, copycalls.Read, copycalls.Make, copycalls.Restore}
	all = slices.Grow(all, len(brought))
	for _, p := range brought {
		all = append(all, rights.Permission{Name: p.Name, About: p.About, Grave: p.Grave, Fresh: p.Fresh})
	}
	return all
}

// Config is what must be known before the store can be read. Everything else
// is a setting.
type Config struct {
	Files
	Version     string
	Description []byte // openapi.json as it was built
	Log         *slog.Logger
	// Where the ports listen.
	Plain, HTTPS, Ops string
	// How people reach the app from outside, such as https://scout.example.org.
	URL         string
	Proxies     []string
	ProxySecret string
	Home        []string
}

// App is the program with its files open.
type App struct {
	conf    Config
	log     *slog.Logger
	db      *bolttable.DB
	door    *door.Door
	runner  *job.Runner
	open    *problem.List
	told    *messages.Messages
	numbers *measure.Registry
	counts  counts
	calls   *api.API
	feed    *feedDoor
	outside *sources
	// changed hears of every save of the settings, outside of the save.
	changed chan struct{}
	// followed is the tag of the settings the feed and the list go by.
	followed string
	restart  context.CancelFunc
	// judging lets one correction at a time compare the library.
	judging sync.Mutex
}

// Open opens the files and builds the calls. Nothing runs yet.
func Open(ctx context.Context, conf Config) (*App, error) {
	if err := conf.writable(); err != nil {
		return nil, err
	}
	a := &App{conf: conf, log: conf.Log, changed: make(chan struct{}, 1), restart: func() {}, outside: newSources(conf.Log, conf.Version)}
	key, err := sealed.KeyFileFor(conf.key(), conf.accounts(), conf.store())
	if err != nil {
		return nil, err
	}
	changes := api.NewChanges(apiVersion)
	if a.door, err = door.Open(ctx, door.Options{
		Path: conf.accounts(), App: "seadexscout", Site: conf.URL, Sealer: key.Sealer(), Changes: changes, Permissions: permissions(), Log: conf.Log,
		Ended: a.ended, SignedOut: a.signedOut,
	}); errors.Is(err, bolttable.ErrLocked) {
		return nil, fmt.Errorf("the app runs already with this data folder; add a command such as calls, which lists them all: %w", err)
	} else if err != nil {
		return nil, err
	}
	heard := kinds{library: changes.Kind(kindLibrary, libraryRead), corrections: changes.Kind(kindCorrections, libraryRead), sent: changes.Kind(kindSent, libraryRead)}
	a.db, err = bolttable.Open(ctx, conf.store(), schema, bolttable.Options{
		Name: "app", App: conf.Version, Logger: conf.Log, OnCommit: func(_ context.Context, all []bolttable.Change) { a.heard(&heard, all) },
	})
	if err != nil {
		return nil, errors.Join(err, a.door.Close())
	}
	a.feed = &feedDoor{log: conf.Log, db: a.db}
	if err := a.build(ctx, changes, key.Sealer()); err != nil {
		return nil, errors.Join(err, a.Close())
	}
	return a, nil
}

// kinds are what a page or an agent can wait for.
type kinds struct{ library, corrections, sent *api.Kind }

// heard passes on what a save changed. It runs right after the save, so it
// only leaves a note.
func (a *App) heard(k *kinds, all []bolttable.Change) {
	table := func(is func(string) bool) bool {
		return slices.ContainsFunc(all, func(c bolttable.Change) bool { return is(c.Table) })
	}
	if table(func(id string) bool { return id == titles.ID() || id == hidden.ID() || id == newPicks.ID() }) {
		k.library.Changed()
	}
	if table(func(id string) bool { return id == corrections.ID() }) {
		k.corrections.Changed()
	}
	if table(func(id string) bool { return id == sendings.ID() }) {
		k.sent.Changed()
	}
	if table(func(id string) bool { return strings.HasPrefix(id, "scout.settings.") }) {
		select {
		case a.changed <- struct{}{}:
		default:
		}
	}
}

func (a *App) build(ctx context.Context, changes *api.Changes, sealer *sealed.Sealer) error {
	set := &copies.Set{App: appName, Version: a.conf.Version, Folder: a.conf.copies(), Stores: []copies.Store{{DB: a.db, Name: "app.db"}, a.door.Store()}}
	runner, jobCalls, err := jobs.New(ctx, job.Config{Store: jobRecords.In(a.db), Log: a.log, Kinds: []job.Kind{
		{Name: jobFullCheck, Lane: func(string) string { return laneChecks }, Second: job.Wait, Limit: checkLimit, Work: a.fullCheck},
		{Name: jobQuick, Lane: func(string) string { return laneChecks }, Limit: quickLimit, Work: a.quickCheck},
		{Name: jobSend, Lane: func(line string) string { return "send " + line[:strings.IndexByte(line+":", ':')] }, Limit: sendLimit, Keep: 50, Work: a.sendRelease},
		{Name: "copy", Cadence: job.Daily(3, 30, time.Local).Retry(time.Hour), Limit: copyLimit, Work: func(ctx context.Context, _ *job.Run) error {
			_, err := set.Make(ctx)
			return err
		}},
	}}, changes)
	if err != nil {
		return err
	}
	a.runner = runner
	last, err := a.lastProblems(ctx)
	if err != nil {
		return err
	}
	list, problemCalls := problems.New(problem.Config{Log: a.log, Kinds: troubles(), State: last, Save: a.saveProblems}, changes)
	a.open = list
	messageCalls, err := a.openMessages(ctx, changes, sealer)
	if err != nil {
		return err
	}
	a.numbers = measure.New("seadex_scout", a.conf.Version, a.log)
	a.open.Numbers(a.numbers)
	a.counts = newCounts(a.numbers)

	copying := copycalls.Config{Set: set, DB: a.db, Restart: func() { a.restart() }, Log: a.log}
	nothing := func(context.Context, struct{}) (string, any, error) { return "", nil, nil }
	words := map[string]string{}
	maps.Copy(words, settingcalls.FieldCodes)
	maps.Copy(words, door.FieldCodes())
	maps.Copy(words, fieldCodes)
	a.calls, err = api.New(api.Config{
		Title: appName, Version: apiVersion, Description: a.conf.Description, Log: a.log, Changes: changes,
		Permissions: a.door.Permissions(), Guard: a.door.Guard, GuardCodes: door.GuardCodes(), FieldCodes: words,
		Calls: slices.Concat(a.door.Calls(), a.titleCalls(), a.hideCalls(), a.pickCalls(), a.correctionCalls(), a.sendCalls(), a.feedCalls(), jobCalls, problemCalls, messageCalls, copycalls.Calls(copying),
			settingcalls.Calls(settingcalls.Config{All: allSettings, DB: a.db, Changes: changes, Copies: &copying},
				settingcalls.Of(connections, "connections.edit"), settingcalls.Of(checkTimes, ""), settingcalls.Of(filters, "")),
			[]api.Call{
				jobs.Start(runner, jobFullCheck, "/api/checks/full", checksRun, "Compares the whole library with SeaDex now.", nothing),
				jobs.Start(runner, jobQuick, "/api/checks/quick", checksRun, "Asks SeaDex for what changed and compares that with the library as it was last read.", nothing),
				jobs.Start(runner, "copy", "/api/copies", copycalls.Make.Name, "Makes a copy of all data now.", nothing),
			}),
	})
	return err
}

// Generate writes the description of the calls.
func (a *App) Generate() ([]byte, error) {
	description, _, err := a.calls.Generate()
	return description, err
}

// Commands answers the calls for the server's own commands.
func (a *App) Commands() http.Handler { return a.calls.For(a.door.ServerGuard) }

// Work runs the jobs and follows the settings until ctx ends.
func (a *App) Work(ctx context.Context) error {
	if err := errors.Join(a.feed.makeSecrets(ctx), a.follow(ctx)); err != nil {
		return err
	}
	var side sync.WaitGroup
	side.Go(func() { a.runner.Run(ctx) })
	side.Go(func() {
		if err := a.told.Run(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("messages reach no browser any more", "error", err)
		}
	})
	side.Go(func() {
		if err := a.settleSendings(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("what was sent before the start could not be looked after", "error", err)
		}
	})
	side.Go(func() { a.followChanges(ctx) })
	side.Wait()
	return nil
}

// followChanges takes up every change of the settings until ctx ends.
func (a *App) followChanges(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.changed:
			if err := a.follow(ctx); err != nil && ctx.Err() == nil {
				a.log.Error("the settings were not taken up", "error", err)
			}
		}
	}
}

// follow brings the timetable, the feed and the library list in line with the
// settings.
func (a *App) follow(ctx context.Context) error {
	p, err := a.policy(ctx)
	if err != nil {
		return err
	}
	when, err := checkTimes.Read(ctx, a.db)
	if err != nil {
		return err
	}
	if first := a.followed == ""; a.followed != p.tag {
		if err := a.feed.open(ctx, &p); err != nil {
			return err
		}
		if err := a.forget(ctx, p.conn.ids()); err != nil {
			return err
		}
		if err := a.tellState(ctx, p.conn.Servers); err != nil {
			return err
		}
		if err := a.checkNow(ctx, &p, first); err != nil {
			return err
		}
		a.followed = p.tag
	}
	var full, quick job.Cadence // nothing to compare yet
	if len(p.conn.Servers) > 0 {
		full = job.Every(time.Duration(when.Value.FullHours) * time.Hour).Retry(checkRetry)
		if m := when.Value.QuickMinutes; m > 0 {
			quick = job.Every(time.Duration(m) * time.Minute)
		}
	}
	// After checkNow, or the first check would run twice.
	return errors.Join(a.runner.SetCadence(jobFullCheck, full), a.runner.SetCadence(jobQuick, quick))
}

// checkNow starts a full check when the list goes by other settings than p,
// and at the start of the app when there is no list of these settings: after a
// restore the history of the jobs knows a check of today, but nothing is there.
func (a *App) checkNow(ctx context.Context, p *policy, first bool) error {
	if len(p.conn.Servers) == 0 {
		return nil
	}
	if first {
		if there, err := a.compared(ctx, p.tag); err != nil || there {
			return err
		}
	}
	_, _, err := a.runner.Start(ctx, jobFullCheck, "", "settings", nil)
	return err
}

// listForm changes when a line of the list is written in another form: the next
// start then compares at once.
const listForm = " 2"

// compared reports whether the library list and the feed go by the settings tag
// names.
func (a *App) compared(ctx context.Context, tag string) (there bool, err error) {
	err = a.db.View(ctx, func(r *bolttable.ReadTx) error {
		last, _, gone := readings.Get(r, comparison)
		there = last.Settings == tag+listForm
		return gone
	})
	return there, err
}

// forget takes the servers that are gone from the settings out of the list.
func (a *App) forget(ctx context.Context, stay []string) error {
	gone := func(line string) bool { // a line begins with its server
		server, _, _ := strings.Cut(line, ":")
		return !slices.Contains(stay, server)
	}
	return a.db.Update(ctx, func(tx *bolttable.Tx) error {
		if err := cmp.Or(
			drop(tx, titles, func(id string, _ *Title) bool { return gone(id) }),
			drop(tx, hidden, func(id string, _ *hide) bool { return gone(id) }),
			drop(tx, newPicks, func(id string, _ *newPick) bool { return gone(id) }),
			a.untell(tx),
		); err != nil {
			return err
		}
		var left []string
		err := each(tx.Read(), readings, func(source string, _ *Reading) {
			if gone(source) {
				left = append(left, source)
			}
		})
		for _, source := range left {
			err = cmp.Or(err, a.told.Settle(tx, tellRefused, source))
		}
		return err
	})
}

// Serve is the whole running program: ports, commands, jobs. It returns when
// ctx ends or the app has to start again.
func (a *App) Serve(ctx context.Context) error {
	ctx, a.restart = context.WithCancel(ctx)
	defer a.restart()
	conf := serve.Config{
		Name: appName, Data: a.conf.Data, HTTPS: a.conf.HTTPS, Plain: a.conf.Plain, Ops: a.conf.Ops,
		Cookies: a.door.Cookies(), Count: a.numbers.Requests(), Metrics: a.numbers, Log: a.log,
		Proxies: a.conf.Proxies, ProxySecret: a.conf.ProxySecret, Home: a.conf.Home, Foreign: a.feed.foreign(),
		Blind: func() { a.open.Set(serve.CallersUnseen, "", nil) },
		// Only a new start ends a job that hangs. Docker shows the container as
		// unhealthy then, and whoever watches it can start it again.
		Health: health.Handler(health.Check{Name: "a job does not end", OK: a.runner.OK}),
		Help:   map[string]string{"host_not_allowed": "Set SEADEX_SCOUT_URL to this address."},
	}
	if a.conf.URL != "" {
		conf.PublicURLs = []string{a.conf.URL}
	}
	server, err := serve.Open(ctx, a.calls, conf)
	if err != nil {
		return err
	}
	a.log.Info("seadex-scout listens", "https", port(server.HTTPS), "plain", port(server.Plain), "health", port(server.Ops))
	failed := make([]error, 2)
	var side sync.WaitGroup
	for i, part := range []func(context.Context) error{
		a.Work,
		func(ctx context.Context) error { return command.Serve(ctx, a.conf.socket(), a.Commands(), a.log) },
	} {
		side.Go(func() {
			if failed[i] = part(ctx); failed[i] != nil {
				a.restart() // an app without its jobs or its commands is not running
			}
		})
	}
	err = server.Run()
	a.restart()
	side.Wait()
	return errors.Join(err, errors.Join(failed...))
}

func port(at net.Addr) string {
	if at == nil {
		return ""
	}
	return at.String()
}

// Close closes the files.
func (a *App) Close() error {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	return errors.Join(a.db.Close(ctx), a.door.Close())
}
