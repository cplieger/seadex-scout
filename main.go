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
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/cplieger/go/health/v2/probe"
	"github.com/cplieger/go/scheduler/trigger"
	"github.com/cplieger/seadex-scout/internal/admin"
	"github.com/cplieger/seadex-scout/internal/healthmark"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/shutdown"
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
const validArgsHint = "valid invocations are health, daemon, poll [--full | --reevaluate], " +
	"admin temporary-password [--keep-keys], admin setup-token, " +
	"store restore <backup>, store reset, or no argument"

// modeStore is the separate-process store subcommand: `store restore
// <backup>` and `store reset`.
const modeStore = "store"

func main() {
	installLogger()
	if err := applyTestHooks(); err != nil {
		slog.Error("test hooks refused", "error", err)
		os.Exit(2)
	}
	if code, ok := runTestCommand(os.Args[1:]); ok {
		os.Exit(code)
	}

	args := os.Args[1:]
	if err := validateInvocation(args); err != nil {
		logInvalidInvocation(err)
		os.Exit(2)
	}

	if code, ok := runHealthProbe(args); ok {
		os.Exit(code)
	}

	// poll is only a client of the daemon: it opens nothing under /config, so
	// it cannot become a second writer.
	if len(args) > 0 && args[0] == modePoll {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := runPollClient(ctx, args[1:], defaultTriggerSocketPath)
		stop()
		os.Exit(code)
	}

	// admin, like poll, is only a client of the daemon.
	if len(args) > 0 && args[0] == modeAdmin {
		os.Exit(runAdminClient(args[1:], defaultAdminSocketPath))
	}

	// The store commands open no store of the daemon's: the file they repair
	// may be what keeps the daemon from starting.
	if len(args) > 0 && args[0] == modeStore {
		os.Exit(runStoreCommand(args[1:], defaultDataDir))
	}

	setupLogging(os.Stdout)
	if err := run(); err != nil {
		level, msg := dispatchOutcome(err)
		slog.Log(context.Background(), level, msg, "error", err)
		os.Exit(1)
	}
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
	if len(args) > 0 && args[0] == modeStore {
		_, err := parseStoreArgs(args[1:])
		return err
	}
	if len(args) > 0 && args[0] == modeAdmin {
		_, err := admin.ParseArgs(args[1:])
		return err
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
	slog.Error("invalid invocation", "error", err, "valid", validArgsHint)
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
	url, err := probe.LocalURL(healthProbeAddr(), "/healthz")
	if err != nil {
		fmt.Fprintf(os.Stderr, "unhealthy: no probe address: %v\n", err)
		return 1, true
	}
	return probe.Check(os.Stderr, healthProbeTimeout, url), true
}

// healthProbeTimeout stays under the Dockerfile HEALTHCHECK's --timeout=5s,
// so a hung /healthz fails with its reason written instead of a kill.
const healthProbeTimeout = 4 * time.Second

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
		slog.Info("poll "+string(ev.Kind), "kind", kind)
	})
	switch {
	case err == nil && final.OK:
		slog.Info("poll pass finished", "kind", kind, "reason", final.Reason, "duration_ms", final.DurationMs)
		return 0
	case err == nil:
		slog.Warn("poll pass failed", "kind", kind, "reason", final.Reason, "duration_ms", final.DurationMs)
	// Submit wraps the dial error, and an owner-only socket refuses another
	// uid with EACCES under the same ErrUnreachable a missing daemon gives.
	case errors.Is(err, syscall.EACCES):
		slog.Error("the trigger socket "+socket+" refused this user: run `docker exec --user <PUID>:<PGID> <container> seadex-scout poll`; with Ofelia, set the job's `user` (`ofelia.job-exec.<job>.user`)", //nolint:gosec,nolintlint // G706: socket is the fixed trigger path or a test's temp path
			"error", err)
	case errors.Is(err, trigger.ErrUnreachable):
		slog.Error("no seadex-scout daemon is listening on "+socket+": start the container, then run `docker exec <container> seadex-scout poll`", //nolint:gosec,nolintlint // G706: socket is the fixed trigger path or a test's temp path
			"error", err)
	case errors.Is(err, trigger.ErrConnectionLost):
		slog.Error("lost the connection to the seadex-scout daemon before the pass finished; the daemon's log says how it ended",
			"error", err)
	case ctx.Err() != nil:
		slog.Warn("poll interrupted before the pass finished", "error", err)
	default:
		slog.Error("poll could not send its request to the daemon", "error", err)
	}
	return 1
}

// runAdminClient sends the admin command args name to the daemon listening
// on socket and returns its exit code.
func runAdminClient(args []string, socket string) int {
	req, err := admin.ParseArgs(args)
	if err != nil {
		logInvalidInvocation(err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return admin.Run(ctx, socket, req, admin.Stdio())
}

// dispatchOutcome classifies the daemon's error, on which main exits 1, into
// the line's slog level and message: context.Canceled is shutdown (WARN), an
// unknown commit is WARN because the store logged its ERROR, while a
// DeadlineExceeded is a genuine operation timeout and falls through to ERROR.
func dispatchOutcome(err error) (level slog.Level, msg string) {
	switch {
	case errors.Is(err, context.Canceled):
		return slog.LevelWarn, "seadex-scout interrupted by shutdown"
	case errors.Is(err, errUnknownCommit):
		return slog.LevelWarn, "seadex-scout exiting after an unknown store commit"
	default:
		return slog.LevelError, "seadex-scout failed"
	}
}

// --- Daemon mode: passes, the trigger socket and the listener ---

// run wires up the daemon and runs passes until a signal or an unknown
// commit ends it. It returns a startup failure, or errUnknownCommit after the
// shutdown's drain wrote the answers in flight.
func run() error {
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
			slog.Info("shutdown complete", "cause", context.Cause(ctx))
		}
	}()

	// Bound before anything starts a goroutine: trigger.Listen swaps the
	// process umask while it binds.
	sockets := listenSockets()

	marks := healthmark.New()

	deps, err := daemonDeps(marks, daemonClock())
	if err != nil {
		sockets.close()
		return err
	}
	stopOnUnknownCommit(&deps, cancel)
	c, held, err := compose(ctx, &deps)
	if err != nil {
		sockets.close()
		return err
	}
	ownHealth(ctx, marks)
	if held != nil {
		err = runHold(ctx, &deps, held, sockets)
		normalShutdown = err == nil
		return err
	}
	triggerLn, adminLn := sockets.trigger, sockets.admin
	defer closeKeyFile(c.keyFile)
	// Registered before every cleanup below, so the store closes last but for
	// the key file, after the executor stopped writing.
	defer func() {
		if cerr := c.db.Close(); cerr != nil {
			slog.Error("store close failed", "error", cerr)
		}
	}()
	defer c.cleanup()
	listeners, err := c.server.Listen(ctx)
	if err != nil {
		sockets.close()
		c.indexer.cleanup()
		return err
	}
	// Waited before the cleanup above stops the account service, so no
	// admin command still calls it.
	adminDone := serveAdmin(ctx, adminLn, adminCommands{c: &c})
	defer func() { <-adminDone }()

	stopListener := startListener(ctx, listeners)
	defer func() {
		stopListener()
		c.indexer.cleanup()
	}()

	cadence, ex := c.cadence, c.ex
	defer startTestControl(ctx, ex)()
	triggerDone := serveTrigger(ctx, ex, triggerLn)
	first := passes.FirstPass(startFacts(ctx, c.db.db, &c.schema, c.clock.Now(), ex.LastCompletedFull(), deps.open.Build))

	// Healthy on boot: the first pass runs as the timer's first wake, so a slow
	// first pass never gates startup health.
	marks.Ready()
	slog.Info("seadex-scout started", "cadence", cadenceLabel(cadence.Load()), "indexer", c.indexer.indexer != nil)

	executorDone := make(chan struct{})
	go func() {
		defer close(executorDone)
		ex.Run(ctx)
	}()
	var loops sync.WaitGroup
	loops.Go(func() {
		passes.RunTimer(ctx, cadence, ex, func(now time.Time) bool {
			return passes.FullCheckDue(ex.LastFullFinished(), now)
		}, first)
	})
	loops.Go(func() { runCare(ctx, &c) })
	loops.Go(func() { runWatch(ctx, &c) })
	loops.Go(func() { runFeedWatch(ctx, &c) })

	<-ctx.Done()
	loops.Wait()
	ex.Close()
	<-executorDone
	<-triggerDone
	if cause := context.Cause(ctx); errors.Is(cause, errUnknownCommit) {
		return cause
	}
	normalShutdown = true
	return nil
}

// serveTrigger runs ex.Serve on ln in a goroutine; the returned channel closes
// when it returns, at once when ln is nil.
func serveTrigger(ctx context.Context, ex *passes.Executor, ln net.Listener) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if ln == nil {
			return
		}
		if err := ex.Serve(ctx, ln); err != nil {
			slog.Error("the trigger socket stopped before shutdown", "error", err)
		}
	}()
	return done
}

// daemonSockets are the daemon's unix listeners; each is nil when it could not
// be bound, and the daemon runs on without it.
type daemonSockets struct {
	trigger, admin net.Listener
}

// listenSockets binds the trigger socket, which creates the run directory
// owner-only, then the admin socket in it, logging an ERROR for each it
// cannot bind.
func listenSockets() daemonSockets {
	var s daemonSockets
	var err error
	if s.trigger, err = passes.ListenTrigger(defaultTriggerSocketPath); err != nil {
		slog.Error("the trigger socket is unavailable, so poll cannot reach this daemon; passes still run on the timer",
			"path", defaultTriggerSocketPath, "error", err)
	}
	if s.admin, err = admin.Listen(defaultAdminSocketPath); err != nil {
		slog.Error("the admin socket is unavailable, so seadex-scout admin cannot reach this daemon",
			"path", defaultAdminSocketPath, "error", err)
	}
	return s
}

func (s daemonSockets) close() {
	for _, ln := range []net.Listener{s.trigger, s.admin} {
		if ln != nil {
			_ = ln.Close()
		}
	}
}

// runHold serves the hold state until ctx ends: the fixed answer, and the
// admin socket refusing every command with the reason. No pass runs, so the
// trigger socket closes at once. It releases held's lock when it returns.
func runHold(ctx context.Context, deps *composeDeps, held *store.OpenError, sockets daemonSockets) error {
	defer func() { _ = held.Release() }()
	srv, err := holdServer(deps, held)
	if err != nil {
		sockets.close()
		return err
	}
	if sockets.trigger != nil {
		_ = sockets.trigger.Close()
	}
	listeners, err := srv.Listen(ctx)
	if err != nil {
		sockets.close()
		return err
	}
	adminDone := serveAdmin(ctx, sockets.admin, admin.Hold(string(held.Reason)))
	stopListener := startListener(ctx, listeners)
	serveHold(ctx, held, deps.open.BackupDir, deps.marks)
	stopListener()
	<-adminDone
	return nil
}

// serveAdmin answers cmds on ln in a goroutine until ctx ends; the returned
// channel closes when it returns, at once when ln is nil.
func serveAdmin(ctx context.Context, ln net.Listener, cmds admin.Commands) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if ln == nil {
			return
		}
		if err := admin.Serve(ctx, ln, admin.NewHandler(cmds, slog.Default())); err != nil {
			slog.Error("the admin socket stopped before shutdown", "error", err)
		}
	}()
	return done
}

func cadenceLabel(c passes.Cadence) string {
	if interval, ok := c.Interval(); ok {
		return interval.String()
	}
	return "trigger-only"
}

// installStartSnapshot serves the stored feed from the first request, read in
// one View before the listener accepts. A read failure never fails boot: the
// feed answers a Torznab error until the next publish swaps a snapshot in.
func installStartSnapshot(ctx context.Context, abPasskey string, db openedStore, served *indexer.Feed) {
	if served == nil {
		return
	}
	snap, err := (&indexer.Tables{}).LoadSnapshot(ctx, db.db, abPasskey, slog.Default())
	if err != nil {
		slog.Error("stored feed unreadable; the Torznab feed answers an error until the next pass publishes", "error", err)
		return
	}
	served.Swap(snap)
}

// stopWait bounds how long shutdown waits on the listener's drain. The
// listener's own grace is the whole Docker stop grace, and a search in
// flight against a slow Prowlarr holds its connection for minutes, so
// waiting it out would leave no margin for client cleanup and the shutdown
// record. A var so a test can shorten it.
var stopWait = 3 * time.Second

// ownHealth runs marks' owner in a goroutine until ctx ends, which starts
// the drain, so /healthz answers 503 "starting or stopping" from then;
// [server.Listeners.Serve] owns how long it keeps answering. Call it once
// every work loop is registered.
func ownHealth(ctx context.Context, marks *healthmark.Status) {
	go func() {
		if err := marks.Run(ctx); ctx.Err() == nil {
			slog.Error("the health status owner stopped; /healthz reads unhealthy", "error", err)
		}
	}()
}

// startListener serves ls in a goroutine, returning the func that stops both
// listeners and waits up to stopWait for their drain.
func startListener(ctx context.Context, ls *server.Listeners) func() {
	listenCtx, stopServer := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := ls.Serve(listenCtx); err != nil {
			logListenerStop(listenCtx, err)
		}
	}()
	return func() {
		stopServer()
		t := time.NewTimer(stopWait)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
			slog.Warn("the listener did not drain within the shutdown budget; continuing shutdown", "wait", stopWait)
		}
	}
}

// logListenerStop classifies the listener's Run error. An expired shutdown
// grace means in-flight requests were cut off, which a redeploy does
// routinely, so it is a WARN like any shutdown; anything else is a fault.
func logListenerStop(ctx context.Context, err error) {
	switch {
	case ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded):
		slog.Warn("listener shutdown budget expired; in-flight requests aborted", "error", err, "cause", context.Cause(ctx))
	case shutdown.Is(ctx, err):
		slog.Warn("listener stopped during shutdown", "error", err, "cause", context.Cause(ctx))
	default:
		slog.Error("listener stopped", "error", err)
	}
}

// The store subcommands.
const (
	storeRestore = "restore"
	storeReset   = "reset"
)

// withoutTodayFlag lets a restore go on where the store of today cannot be
// read.
const withoutTodayFlag = "--without-today"

// storeArgs is a parsed store subcommand; backup and withoutToday are set
// for restore only.
type storeArgs struct {
	cmd          string
	backup       string
	withoutToday bool
}

// parseStoreArgs is the one rule for the arguments after `store`:
// `restore <backup> [--without-today]` or `reset`.
func parseStoreArgs(args []string) (storeArgs, error) {
	switch {
	case len(args) == 3 && args[0] == storeRestore && args[2] == withoutTodayFlag:
		return storeArgs{cmd: storeRestore, backup: args[1], withoutToday: true}, nil
	case len(args) == 2 && args[0] == storeRestore && args[1] != withoutTodayFlag:
		return storeArgs{cmd: storeRestore, backup: args[1]}, nil
	case len(args) == 1 && args[0] == storeReset:
		return storeArgs{cmd: storeReset}, nil
	}
	return storeArgs{}, fmt.Errorf("unknown store arguments %q", args)
}

// moveAccounts moves the accounts' file of dir into aside, where the store
// it belongs to lies now.
func moveAccounts(dir, aside string) error {
	err := os.Rename(filepath.Join(dir, accountsFile), filepath.Join(aside, accountsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// runStoreCommand runs `store restore <backup>` or `store reset` on the
// store in dir and returns the exit code: 0 with one INFO line, or 1 with one
// ERROR line.
func runStoreCommand(args []string, dir string) int {
	a, err := parseStoreArgs(args)
	if err != nil {
		logInvalidInvocation(err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	opts := store.Options{Build: buildName(), BackupDir: defaultBackupDir}
	name := modeStore + " " + a.cmd
	attrs := []any{"command", name}
	if a.cmd == storeReset {
		var aside string
		aside, err = store.Reset(ctx, dir, opts)
		attrs = append(attrs, "aside", aside)
		if err == nil && aside != "" {
			err = moveAccounts(dir, aside)
		}
	} else {
		err = store.Restore(ctx, dir, a.backup, a.withoutToday, opts)
	}
	switch {
	case errors.Is(err, store.ErrLocked):
		slog.Error("the daemon is running: stop the container first", append(attrs, "error", err)...)
	case errors.Is(err, store.ErrToday):
		slog.Error("the store of today cannot be read, so its feed keys and secrets would be lost; run it again with "+withoutTodayFlag+" to go on without them", append(attrs, "error", err)...)
	case err != nil:
		slog.Error("the store command failed", append(attrs, "error", err)...)
	default:
		slog.Info(name+" done; restart the container", attrs[2:]...)
		return 0
	}
	return 1
}
