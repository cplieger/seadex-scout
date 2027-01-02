// Package main is seadex-scout: a watcher that compares a Sonarr/Radarr anime
// library against SeaDex (seadex.moe) and emits a structured slog line
// whenever SeaDex recommends a better release than the one on disk. It never
// downloads or touches a torrent client; it tells the operator what to go get.
//
// main.go is the composition root: it installs logging, handles the distroless
// `health` subcommand, the poll and admin clients and the store commands, reads the log
// level and format from the environment, builds the daemon (build.go), and
// maps the result to a slog level and an exit code.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cplieger/go/core/lifecycle"
	"github.com/cplieger/go/core/memlimit"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/health/v2/probe"
	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storecmd"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The subcommands. poll asks the running daemon for one pass over the
// trigger socket, admin runs an owner command over the admin socket.
const (
	modeHealth = "health"
	modeDaemon = "daemon"
	modePoll   = "poll"
	modeAdmin  = "admin"
)

// validArgsHint lists the accepted invocations. Every invalid-invocation
// line carries it as its valid attribute, since the line names its error by
// kind only.
const validArgsHint = "valid invocations are health, version, help [<command>], poll [--full | --reevaluate], " +
	"admin <command>, which admin help lists, " +
	"store <command>, which store help lists, or no argument"

// modeStore is the command for the store of a stopped daemon.
const modeStore = "store"

// storeFiles is how many files the store has open: the app's and the people's.
const storeFiles = 2

func main() {
	memlimit.Set(memlimit.Config{Beside: storeFiles * sqlitestore.MemoryPerFile})
	installLogger()
	if err := applyTestHooks(); err != nil {
		slog.Error("app.test_hooks.refused", "error", err)
		os.Exit(2)
	}
	if code, ok := runTestCommand(os.Args[1:]); ok {
		os.Exit(code)
	}

	args := os.Args[1:]
	if told(args, os.Stdout) {
		return
	}
	if len(args) == 0 || slices.Equal(args, []string{modeDaemon}) {
		lifecycle.Begin(nil, program, buildName())
	}
	dir, err := readDataDir()
	if err != nil {
		logFailure(err, "")
		os.Exit(1)
	}
	if len(args) > 0 && args[0] == modeStore {
		// Its answers are for a person, so no JSON line stands between them.
		setLogger(slogx.Options{Format: slogx.Text, Output: os.Stderr, Level: slog.LevelWarn})
		os.Exit(runStoreCommand(args[1:], dir, os.Stdout, os.Stderr))
	}
	if err := validateInvocation(args); err != nil {
		logInvalidInvocation(err)
		os.Exit(2)
	}

	if code, ok := runHealthProbe(args); ok {
		os.Exit(code)
	}

	if code, ok := runClient(args, dir); ok {
		os.Exit(code)
	}

	if err := runDaemon(dir); err != nil {
		logFailure(err, dir)
		os.Exit(1)
	}
}

// errOpensNow ends a run whose store could not be opened, and now can.
var errOpensNow = errors.New("the store can be opened now")

// holds are the runs of this process whose store could not be opened: how many, and what they have
// told, nil before the first, so that the log hears from whoever told it that the trouble is over.
type holds struct {
	said  *health.ConditionLog
	count int
}

// runDaemon is run, and once more each time the store can be opened that could not be before.
func runDaemon(dir string) error {
	var before holds
	for {
		if err := run(dir, &before); !errors.Is(err, errOpensNow) {
			return err
		}
		before.count++
	}
}

// logFailure writes the one line of an err that run ended with, on which main exits 1, with
// what helps when a person has to change the container for it. dir is the data folder. Only a
// start that failed is an ERROR: the store has logged its own of a save whose end nobody knows.
func logFailure(err error, dir string) {
	attrs := []slog.Attr{slog.Any("error", err)}
	if errors.Is(err, sqlitestore.ErrNotMounted) {
		attrs = append(attrs, slog.String("fix", storecmd.Explain("seadex-scout", err)))
	}
	if e, ok := errors.AsType[*relativePathError](err); ok {
		attrs = append(attrs, slog.String("fix", e.Error()))
	}
	if e, ok := errors.AsType[*portError](err); ok {
		fix := e.Error()
		if errors.Is(err, syscall.EADDRINUSE) {
			fix += "; stop the program that has it, or give seadex-scout another one with this variable"
		}
		attrs = append(attrs, slog.String("fix", fix))
	}
	attrs = append(attrs, folderFix(err, dir)...)
	ctx := context.Background()
	_, failed := errors.AsType[*portsFailedError](err)
	switch {
	case errors.Is(err, context.Canceled):
		slog.LogAttrs(ctx, slog.LevelWarn, "app.start.cancelled", attrs...)
	case errors.Is(err, errUnknownCommit):
		slog.LogAttrs(ctx, slog.LevelWarn, "app.run.failed", append(attrs, slog.String("stage", "store"), slog.String("detail", "nobody knows whether the last save is on the disk; the next start reads what is there"))...)
	case failed:
		slog.LogAttrs(ctx, slog.LevelError, "app.run.failed", append(attrs, slog.String("stage", "ports"), slog.String("detail", "a port failed while seadex-scout ran, so it ended; the next start opens the ports again"))...)
	default:
		slog.LogAttrs(ctx, slog.LevelError, "app.start.failed", append(attrs, slog.String("stage", stageOf(err)))...)
	}
}

// stageOf says at what a start failed.
func stageOf(err error) string {
	_, relative := errors.AsType[*relativePathError](err)
	_, port := errors.AsType[*portError](err)
	_, file := errors.AsType[*fs.PathError](err)
	switch {
	case relative:
		return "variables"
	case port:
		return "ports"
	case errors.Is(err, sqlitestore.ErrLocked), errors.Is(err, sqlitestore.ErrNetworkFolder):
		return "store"
	case file, errors.Is(err, sqlitestore.ErrNotMounted):
		return "data_folder"
	}
	return "start"
}

// folderFix is what a person can do about err, one of a file below dir that this user may
// not write or that nobody can, as attributes of its line, none for another error.
func folderFix(err error, dir string) []slog.Attr {
	if _, ok := errors.AsType[*fs.PathError](err); !ok {
		return nil // a port can be forbidden, too
	}
	switch {
	case errors.Is(err, syscall.EROFS):
		return []slog.Attr{slog.String("fix", dir+" can only be read: mount it without :ro, or repair the disk, then start seadex-scout again")}
	case errors.Is(err, fs.ErrPermission):
		return []slog.Attr{slog.String("fix", fmt.Sprintf("user %d may not write in %s: %s, then start seadex-scout again", os.Getuid(), dir, store.GiveBack(dir)))}
	}
	return nil
}

// --- Startup: invocation validation ---

// validateInvocation rejects a malformed invocation, an unknown subcommand or
// trailing arguments, so a typo can never run a real poll or report healthy.
// main maps the error to exit 2.
func validateInvocation(args []string) error {
	if len(args) > 0 && args[0] == modePoll {
		_, err := pollKind(args[1:])
		return err
	}
	if len(args) > 0 && args[0] == modeAdmin {
		return nil // runAdminClient says what is wrong with one
	}
	if len(args) > 1 {
		return fmt.Errorf("too many arguments %q", args)
	}
	if len(args) == 1 && !slices.Contains([]string{modeHealth, modeDaemon}, args[0]) {
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
	return nil
}

// logInvalidInvocation writes the one ERROR line of an invocation main
// exits 2 on.
func logInvalidInvocation(err error) {
	slog.Error("app.command.refused", "error", err, "valid", validArgsHint)
}

// pollKind is the pass a poll's flags ask for: a quick check with none,
// --full or --reevaluate for the other kinds, one flag at most.
func pollKind(flags []string) (passes.Kind, error) {
	switch {
	case len(flags) == 0:
		return passes.KindQuick, nil
	case len(flags) == 1 && flags[0] == "--full":
		return passes.KindFull, nil
	case len(flags) == 1 && flags[0] == "--reevaluate":
		return passes.KindReevaluate, nil
	default:
		return "", fmt.Errorf("unknown poll arguments %q", flags)
	}
}

// runHealthProbe handles the health subcommand, which backs the Docker
// healthcheck: exit 0 when GET /healthz on the ops listener answers 2xx, 1
// otherwise, with the failure on stderr. It reads OPS_LISTEN_ADDR through
// the daemon's own parse and no store or settings, so it asks the address
// the daemon bound. ok is false for any other invocation.
func runHealthProbe(args []string) (code int, ok bool) {
	if len(args) != 1 || args[0] != modeHealth {
		return 0, false
	}
	return probe.CheckSetting(os.Stderr, probe.Budget, server.OpsListenVar, healthProbeAddr(), "/healthz"), true
}

// runClient handles poll and admin. Both only ask the running app and open nothing of the
// store, so neither can become a second writer.
func runClient(args []string, dir string) (code int, ok bool) {
	if len(args) == 0 || args[0] != modePoll && args[0] != modeAdmin {
		return 0, false
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == modePoll {
		return runPollClient(ctx, args[1:], pollSocketPath(dir)), true
	}
	return runAdminClient(ctx, args[1:], adminSocketPath(dir), os.Stdout, os.Stderr), true
}

// runPollClient asks the daemon listening on socket for the pass flags name
// and waits for its result: exit 0 when the pass finished OK, 1 otherwise. It
// never runs a pass itself.
func runPollClient(ctx context.Context, flags []string, socket string) int {
	kind, err := pollKind(flags)
	if err != nil {
		logInvalidInvocation(err)
		return 2
	}
	final, err := trigger.Submit(ctx, socket, passes.Request{Kind: kind}, func(ev trigger.Event) {
		slog.Info("poll.pass.progressed", "event", string(ev.Kind), "kind", kind)
	})
	switch {
	case err == nil && final.OK:
		slog.Info("poll.pass.finished", "kind", kind, "reason", final.Reason, "duration_ms", final.DurationMs)
		return 0
	case err == nil:
		attrs := []any{"kind", kind, "reason", final.Reason, "duration_ms", final.DurationMs}
		if says := noPassSays(final.Reason); says != "" {
			attrs = append(attrs, "detail", says)
		}
		slog.Warn("poll.pass.failed", attrs...)
	case wrongUser(err): // under the same ErrUnreachable that a missing daemon gives
		slog.Error("poll.socket.refused", "detail", "the trigger socket refused this user: run `docker exec --user <PUID>:<PGID> <container> /seadex-scout poll`; with Ofelia, set the job's `user` (`ofelia.job-exec.<job>.user`)", "socket", socket, //nolint:gosec,nolintlint // G706: socket is the operator's own setting
			"error", err)
	case errors.Is(err, trigger.ErrUnreachable):
		slog.Error("poll.socket.unanswered", "detail", "no seadex-scout is listening: start the container, then run `docker exec <container> /seadex-scout poll`", "socket", socket, //nolint:gosec,nolintlint // G706: socket is the operator's own setting
			"error", err)
	case errors.Is(err, trigger.ErrConnectionLost):
		slog.Error("poll.connection.lost", "detail", "the connection to seadex-scout was lost before the pass finished; the container's log says how it ended",
			"error", err)
	case ctx.Err() != nil:
		slog.Warn("poll.wait.interrupted", "error", err)
	default:
		slog.Error("poll.request.unsent", "error", err)
	}
	return 1
}

// wrongUser reports that err of a dial comes from running as another user than the daemon: its
// folder keeps that user out, or for root the daemon at the socket is not root's own.
func wrongUser(err error) bool {
	of, is := errors.AsType[*ownersock.Error](err)
	return errors.Is(err, syscall.EACCES) || is && of.Code == ownersock.CodePeerRefused
}

// noPassSays is what somebody does who asked for a check that did not run for reason, "" for one
// that ran.
func noPassSays(reason string) string {
	switch reason {
	case sqlitestore.CondUnreadable:
		return "the store cannot be opened, so no check runs; the line store.file.open_failed in the container's log says what helps"
	case passes.LostStore:
		return "the data is gone, and no check runs before somebody has brought a backup back or set seadex-scout up anew; the line store.data.missing in the container's log says how"
	case passes.NotSaving:
		return "nothing can be saved, so no check runs; the container's log says why"
	}
	return ""
}

// --- Daemon mode: passes, the trigger socket and the listener ---

// run wires up the daemon over the data folder dir and runs passes until a signal, a port that
// fails or an unknown commit ends it. It returns a startup failure, the port's, or
// errUnknownCommit after the shutdown's drain wrote the answers in flight. before are the runs before this one whose store did
// not open; this one answers errOpensNow when it was so again and the cause is gone.
func run(dir string, before *holds) (err error) {
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancelCause(sig)
	defer cancel(nil)

	// Registered before the cleanup defers below, so (LIFO) it logs after the
	// listener drain wait and the client cleanup.
	// normalShutdown guards it so a startup error does not log a clean shutdown.
	normalShutdown := false
	defer func() {
		if normalShutdown {
			slog.Info("app.stop.finished", "cause", context.Cause(ctx))
		}
	}()

	// Bound before anything starts a goroutine: trigger.Listen swaps the
	// process umask while it binds.
	sockets := listenSockets(dir)

	marks := healthmark.New()

	deps, err := daemonDeps(marks, daemonClock(), dir)
	if err != nil {
		sockets.close()
		return err
	}
	deps.end, deps.held = &ending{cancel: cancel}, before.said
	end := func(cause error) { go deps.end.begin(ctx, cause) }
	unknownCommit := stopOnUnknownCommit(&deps, end)
	deps.again = func() {
		slog.Info("app.restart.wanted", "detail", "seadex-scout ends now, and its next start brings the backup back; the container needs a restart policy for it")
		end(errAgain)
	}
	c, unopened, err := compose(ctx, &deps)
	if err != nil {
		sockets.close()
		return err
	}
	if unopened != nil {
		err = runHold(ctx, &deps, unopened, sockets, before)
		normalShutdown = err == nil
		return err
	}
	ownHealth(ctx, marks)
	sockets.tell()
	triggerLn, adminLn := sockets.trigger, sockets.admin
	defer closeKeyFile(c.keyFile)
	// Registered before every cleanup below, so the store closes last but for
	// the key file, after the executor stopped writing.
	defer func() {
		if cerr := c.db.Close(); cerr != nil {
			slog.Error("store.file.close_failed", "error", cerr)
		}
		if err == nil && unknownCommit.Load() {
			err, normalShutdown = errUnknownCommit, false
		}
	}()
	defer c.cleanup()
	srv, err := c.server()
	if err != nil {
		sockets.close()
		c.indexer.cleanup()
		return err
	}
	if err := c.reach.openPorts(ctx, &deps, srv); err != nil {
		sockets.close()
		c.indexer.cleanup()
		return err
	}
	c.serving(ctx, true)
	// Waited before the cleanup above stops the account service, so no
	// admin command still calls it.
	adminDone := serveAdmin(ctx, adminLn, c.reach)
	defer func() { <-adminDone }()

	stopPorts := servePorts(ctx, srv, c.reach, end)
	defer func() {
		stopPorts()
		c.indexer.cleanup()
	}()

	ex := c.ex
	defer startTestControl(ctx, ex)()
	triggerDone := onTrigger(triggerLn, func(ln net.Listener) error { return ex.Serve(ctx, ln) })
	first := c.firstPass(ctx, deps.open.Build)

	// Healthy on boot: the first pass runs as the timer's first wake, so a slow
	// first pass never gates startup health.
	c.tell(ctx) // the health checks go by what it sees
	marks.Ready()
	c.sayInForce(ctx)
	c.sayWhatWaits(ctx)

	executorDone := make(chan struct{})
	go func() {
		defer close(executorDone)
		ex.Run(ctx)
	}()
	var loops sync.WaitGroup
	loops.Go(func() { c.runTimer(ctx, first) })
	loops.Go(func() { runCare(ctx, c) })
	loops.Go(func() { c.runNights(ctx) })
	loops.Go(func() { runWatch(ctx, c, library.ArrSonarr) })
	loops.Go(func() { runWatch(ctx, c, library.ArrRadarr) })
	loops.Go(func() { runFeedWatch(ctx, c) })

	<-ctx.Done()
	failed := portFailure(ctx)
	if failed == nil && !unknownCommit.Load() { // else nobody has asked for this end
		c.serving(ctx, false)
	}
	loops.Wait()
	ex.Close()
	<-executorDone
	<-triggerDone
	normalShutdown = failed == nil
	return failed
}

// sayWhatWaits tells the start's log of lost data, or how the first person gets in.
func (c *composed) sayWhatWaits(ctx context.Context) {
	if c.db.db.Lost() {
		sayLost(ctx, c.db.db, c.reach.key.path)
		return
	}
	c.reach.sayHowToSetUp(ctx)
}

// servingNoted is how long a start and a stop wait for the note of Store.Serving.
const servingNoted = 2 * time.Second

// serving notes that the app serves from now on, or that somebody has asked it to end, so that
// the next start counts only an end that nobody asked for.
func (c *composed) serving(ctx context.Context, serves bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), servingNoted)
	defer cancel()
	if err := c.db.db.Serving(ctx, serves); err != nil {
		slog.Warn("app.serving.unnoted", "detail", "the next start can miscount how often seadex-scout ended though nobody had stopped it", "serves", serves, "error", err)
	}
}

// onTrigger runs serve on ln in a goroutine; the returned channel closes
// when it returns, at once when ln is nil.
func onTrigger(ln net.Listener, serve func(net.Listener) error) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if ln == nil {
			return
		}
		if err := serve(ln); err != nil {
			slog.Warn("poll.socket.stopped", "detail", "poll does not work until the next start", "error", err)
		}
	}()
	return done
}

// daemonSockets are the daemon's unix listeners; each is nil when it could not
// be bound, and the daemon runs on without it.
type daemonSockets struct {
	trigger, admin       net.Listener
	triggerErr, adminErr error
	folder               string
}

// listenSockets binds the trigger socket and the admin socket.
func listenSockets(dir string) daemonSockets {
	s := daemonSockets{folder: filepath.Dir(adminSocketPath(dir))}
	s.trigger, s.triggerErr = passes.ListenTrigger(pollSocketPath(dir))
	s.admin, s.adminErr = ownersock.Listen(ownersock.Config{Path: adminSocketPath(dir)})
	return s
}

// tell writes one WARN that names the commands without a socket. Call it once the start
// goes on: one that ends has a line of its own, for the same folder.
func (s *daemonSockets) tell() {
	var without []string
	if s.triggerErr != nil {
		without = append(without, modePoll)
	}
	if s.adminErr != nil {
		without = append(without, modeAdmin)
	}
	if len(without) == 0 {
		return
	}
	err := errors.Join(s.triggerErr, s.adminErr)
	slog.LogAttrs(context.Background(), slog.LevelWarn, "admin.socket.unavailable", append([]slog.Attr{
		slog.String("detail", "the app's own commands do not work until its next start"),
		slog.String("commands", strings.Join(without, ", ")), slog.String("folder", s.folder), slog.Any("error", err),
	}, folderFix(err, s.folder)...)...)
}

func (s daemonSockets) close() {
	for _, ln := range []net.Listener{s.trigger, s.admin} {
		if ln != nil {
			_ = ln.Close()
		}
	}
}

// longestHold is how many looks, one a minute, lie between two tries to open a store at most.
const longestHold = 60

// runHold serves the hold state until ctx ends, or until the cause is gone for which held did not
// open: then it answers errOpensNow, one minute after the start at the earliest and after twice as
// many as the last time where that did not help. People still sign in and the
// admin commands work, and what needs the store answers that it cannot be
// opened, each request for a pass too. It releases held's lock when it returns.
func runHold(ctx context.Context, deps *composeDeps, held *store.OpenError, sockets daemonSockets, before *holds) error {
	defer func() { _ = held.Release() }()
	ctx, end := context.WithCancel(ctx)
	defer end()
	loop, err := deps.marks.Loop(healthmark.LoopHold, holdLease)
	if err != nil {
		sockets.close()
		return err
	}
	ownHealth(ctx, deps.marks)
	re, kf := holdReach(ctx, deps, held)
	defer closeKeyFile(kf)
	defer func() {
		if cerr := re.close(); cerr != nil {
			slog.Error("app.sign_in.stop_failed", "detail", "the sign-in did not stop cleanly", "error", cerr)
		}
	}()
	sockets.tell()
	before.said = cmp.Or(before.said, newConditionLog())
	srv, err := holdServer(deps, held, re, before.said)
	if err != nil {
		sockets.close()
		return err
	}
	if err := re.openPorts(ctx, deps, srv); err != nil {
		sockets.close()
		return err
	}
	triggerDone := onTrigger(sockets.trigger, func(ln net.Listener) error { return passes.RefuseTrigger(ctx, ln, sqlitestore.CondUnreadable) })
	adminDone := serveAdmin(ctx, sockets.admin, re)
	var failed atomic.Pointer[portsFailedError]
	stopPorts := servePorts(ctx, srv, re, func(cause error) {
		if e, is := errors.AsType[*portsFailedError](cause); is {
			failed.Store(e)
		}
		end()
	})
	re.sayHowToSetUp(ctx)
	opens := serveHold(ctx, deps, held, before.said, loop, heldLook(held, re), func(look int) bool {
		return look >= min(1<<min(before.count, 10), longestHold) && re.key.gone.Load() == nil && held.MayOpen(deps.dir)
	})
	end()
	stopPorts()
	<-adminDone
	<-triggerDone
	if e := failed.Load(); e != nil {
		return e
	}
	if !opens {
		return nil
	}
	slog.Info("store.file.retried", "detail", "the cause for which the store could not be opened is gone, so seadex-scout opens it now", "reason", held.Why)
	return errOpensNow
}

// installStartSnapshot serves the stored feed from the first request, read in
// one View before the listener accepts. A read failure never fails boot: the
// feed answers a Torznab error until the next publish swaps a snapshot in.
func installStartSnapshot(ctx context.Context, db openedStore, served *indexer.Feed) {
	snap, err := (&indexer.Tables{}).LoadSnapshot(ctx, db.db, slog.Default())
	if err != nil {
		slog.Warn("feed.stored.unread", "detail", "stored feed unreadable; the Torznab feed answers an error until the next pass publishes", "error", err)
		return
	}
	served.Swap(snap)
}

// ownHealth runs marks' owner in a goroutine until ctx ends, which starts
// the drain, so /healthz answers 503 "starting or stopping" from then;
// [httpserver.Ports.Run] owns how long it keeps answering. Call it once
// every work loop is registered.
func ownHealth(ctx context.Context, marks *healthmark.Status) {
	go func() {
		if err := marks.Run(ctx); ctx.Err() == nil {
			slog.Error("app.health.stopped", "detail", "the health status owner stopped; /healthz reads unhealthy", "error", err)
		}
	}()
}

// portsFailedError is a port that failed while the app ran, which ends it: nobody reaches an app
// without its ports, and its next start opens them again.
type portsFailedError struct{ error }

func (e *portsFailedError) Unwrap() error { return e.error }

// portFailure is the port that failed and ended the app, nil where something else did.
func portFailure(ctx context.Context) error {
	if e, is := errors.AsType[*portsFailedError](context.Cause(ctx)); is {
		return e
	}
	return nil
}

// servePorts has srv answer on the ports of re in a goroutine, and calls end when one fails. The
// func it answers stops them and waits until no request runs.
func servePorts(ctx context.Context, srv *server.Server, re *reach, end func(cause error)) func() {
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := srv.Serve(ctx, re.ports.Load())
		switch {
		case err == nil:
		case ctx.Err() == nil:
			end(&portsFailedError{err})
		case errors.Is(err, context.DeadlineExceeded):
			slog.Warn("lifecycle.part.cut", "stage", "ports", "detail", "the time for the stop was over, so what still ran on the ports was cut off", "error", err, "cause", context.Cause(ctx))
		default:
			slog.Warn("app.stop.failed", "stage", "ports", "detail", "the ports did not stop cleanly", "error", err, "cause", context.Cause(ctx))
		}
	}()
	return func() {
		stop()
		<-done
	}
}

// runStoreCommand runs the command `store` on the stopped app's store in dir
// and returns its exit code.
func runStoreCommand(args []string, dir string, out, errs io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	o, began := offline(dir, backupPlace), time.Now()
	conf := store.BackupConfig(dir, &o)
	conf.KeyGone = func() bool { return keyAway(ctx, dir) }
	code := storecmd.Run(ctx, conf, args, out, errs)
	if code != storecmd.Done || len(args) == 0 || !slices.Contains([]string{verbRestore, verbReset, verbBack}, args[0]) {
		return code
	}
	made, err := store.MakeMissing(ctx, dir, &o)
	if err != nil {
		fmt.Fprintf(errs, "the other file of the store is missing and could not be made: %v\n", err)
		return storecmd.Failed
	}
	for _, name := range made {
		fmt.Fprintf(out, "There was no %s.db, so a new, empty one was made. If you have a backup of it, take that back as well.\n", name)
	}
	if args[0] == verbReset {
		return storecmd.Done
	}
	if err := tellRestored(ctx, dir, &o, &replaced{verb: args[0], since: began, anew: slices.Contains(made, store.FileName)}, out); err != nil {
		fmt.Fprintf(errs, "what counts now could not be read: %v\n", err)
		return storecmd.Failed
	}
	return storecmd.Done
}

// keyAway reports that the store in dir has no key file that opens, so that a seadex-scout that
// runs on it may be the only one that still has the key.
func keyAway(ctx context.Context, dir string) bool {
	path, err := readKeyPath(dir)
	if err != nil {
		return false
	}
	if _, err = os.Stat(store.LiveDir(dir)); err != nil {
		return false
	}
	_, err = sealed.OpenKeyFileReadOnly(ctx, path, sealed.WithLogger(slog.New(slog.DiscardHandler)))
	return err != nil
}

// offline is how the command opens the store in dir of a stopped app, whose backups can also lie
// below place.
func offline(dir, place string) store.Options {
	o := store.Options{Build: buildName()}
	if key, err := readKeyPath(dir); err == nil {
		o.Signs = signs(key, place)
	}
	return o
}

// The commands of modeStore that put another store in place.
const (
	verbRestore = "restore"
	verbReset   = "reset"
	verbBack    = "back"
)

// replaced is a command that is done: its verb, since when it ran, and whether the app's file
// is a new one after it.
type replaced struct {
	since time.Time
	verb  string
	anew  bool
}

// tellRestored writes what a person has to know after r into out, when the app's file is
// another now: whether their feed keys are off, and after a restore that nothing is deleted
// before they have confirmed the settings, which the library has listed.
func tellRestored(ctx context.Context, dir string, o *store.Options, r *replaced, out io.Writer) error {
	st, err := store.Open(ctx, dir, *o)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	came := !st.Restored().At.Before(r.since.Truncate(time.Millisecond))
	if came && st.Restored().FeedKeysOff {
		fmt.Fprintln(out, "\n"+store.FeedKeysOffSays)
	}
	if r.verb != verbRestore || !came && !r.anew {
		return nil
	}
	fmt.Fprintln(out, "\nLook at the settings and confirm them in Settings: until then seadex-scout deletes no old check and no old backup.\nYou change each in Settings, or with PUT /api/settings/<section>.")
	return nil
}
