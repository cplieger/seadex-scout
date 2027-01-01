package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/lifecycle"
	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// envLogFormat is the log's format, read once at start.
var envLogFormat = envx.K("LOG_FORMAT")

// logLevel is the installed default logger's level, info until the store is open and
// the settings say another. Like slog's default logger it is process state:
// setLogger replaces it.
var logLevel = new(slog.LevelVar)

// installLogger installs the initial JSON handler on stdout before LOG_FORMAT
// is read, so even its warning is structured JSON.
func installLogger() {
	setLogger(slogx.Options{Format: slogx.JSON, Output: os.Stdout})
}

// setLogger installs slogx's handler under errorKindHandler as the default
// logger; every logger v3 builds or hands a library derives from it. Both formats
// render the record time in UTC (slogx.UTCTime).
func setLogger(opts slogx.Options) {
	h, level := slogx.NewHandler(opts)
	logLevel = level
	slog.SetDefault(slog.New(errorKindHandler{h}))
}

// setupLogging installs the handler on out that LOG_FORMAT names, JSON while it
// is unset or unrecognized, and writes the first line of a start. An unrecognized value is
// warned of, through the installed handler, by the variable's name only.
func setupLogging(out io.Writer) {
	format, formatOK := slogx.ParseFormat(envx.String(envLogFormat), slogx.JSON)
	setLogger(slogx.Options{Format: format, Output: out})
	lifecycle.Begin(nil, program, buildName())
	if !formatOK {
		slog.Warn("app.log_format.unknown", "detail", "it is json or text, so the log is json", "variable", envLogFormat.String())
	}
}

// errorKindHandler replaces every error-valued attribute, inside a group
// too, with <key>_kind naming the error by errorKind, so no line carries an
// error's text: that text holds operands such as a path, a URL
// with its query or stored bytes. A failed call's "error" also gives the line its
// cause, as slogx.Options.Cause would, which can only stand behind this handler, where
// no error is left.
type errorKindHandler struct{ inner slog.Handler }

func (h errorKindHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h errorKindHandler) Handle(ctx context.Context, r slog.Record) error { //nolint:gocritic // hugeParam: slog.Handler's signature
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	cause, told := "", false
	r.Attrs(func(a slog.Attr) bool {
		if err, ok := a.Value.Resolve().Any().(error); ok && a.Key == "error" {
			cause = httpclient.CauseWord(err)
		}
		told = told || a.Key == "cause"
		out.AddAttrs(kindAttr(a))
		return true
	})
	if cause != "" && !told {
		out.AddAttrs(slog.String("cause", cause))
	}
	return h.inner.Handle(ctx, out)
}

func (h errorKindHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return errorKindHandler{h.inner.WithAttrs(kindAttrs(attrs))}
}

func (h errorKindHandler) WithGroup(name string) slog.Handler {
	return errorKindHandler{h.inner.WithGroup(name)}
}

func kindAttrs(attrs []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		out[i] = kindAttr(a)
	}
	return out
}

// kindAttr resolves a's value first, so a LogValuer that answers an error
// or a group holding one is held to the rule too.
func kindAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindGroup:
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(kindAttrs(v.Group())...)}
	case slog.KindAny:
		if err, ok := v.Any().(error); ok && err != nil {
			return slog.String(a.Key+"_kind", errorKind(err))
		}
	default:
	}
	return slog.Attr{Key: a.Key, Value: v}
}

type namedSentinel struct {
	err  error
	kind string
}

// ownerSentinels is every sentinel the product table's owners declare, as
// <owner>.<name>, in a fixed order so one error always logs one kind.
var ownerSentinels = sync.OnceValue(func() []namedSentinel {
	var out []namedSentinel
	for _, o := range wirespec.Owners() {
		for name, err := range o.Sentinels {
			out = append(out, namedSentinel{err: err, kind: o.Name + "." + name})
		}
	}
	slices.SortFunc(out, func(a, b namedSentinel) int { return strings.Compare(a.kind, b.kind) })
	return out
})

// filesafeSentinels is every sentinel filesafe exports at the pinned tag.
// ErrRaced comes after the verdicts: filesafe joins it under the
// ErrSymlinkTarget or ErrNotDirectory it found once the name changed.
var filesafeSentinels = []namedSentinel{
	{filesafe.ErrEmptyPath, "filesafe.ErrEmptyPath"},
	{filesafe.ErrUnsafePath, "filesafe.ErrUnsafePath"},
	{filesafe.ErrInvalidArgument, "filesafe.ErrInvalidArgument"},
	{filesafe.ErrFileTooLarge, "filesafe.ErrFileTooLarge"},
	{filesafe.ErrSymlinkTarget, "filesafe.ErrSymlinkTarget"},
	{filesafe.ErrNotRegular, "filesafe.ErrNotRegular"},
	{filesafe.ErrNotDirectory, "filesafe.ErrNotDirectory"},
	{filesafe.ErrNotOwned, "filesafe.ErrNotOwned"},
	{filesafe.ErrLeaseHeld, "filesafe.ErrLeaseHeld"},
	{filesafe.ErrModeNotStored, "filesafe.ErrModeNotStored"},
	{filesafe.ErrParentNotSynced, "filesafe.ErrParentNotSynced"},
	{filesafe.ErrAborted, "filesafe.ErrAborted"},
	{filesafe.ErrFileBusy, "filesafe.ErrFileBusy"},
	{filesafe.ErrModeUnsupported, "filesafe.ErrModeUnsupported"},
	{filesafe.ErrRaced, "filesafe.ErrRaced"},
}

// socketSentinels are why a socket of the app's own commands does not open. A
// folder that takes no socket, as one shared by Docker Desktop, is the last.
var socketSentinels = []namedSentinel{
	{ownersock.ErrPathTooLong, "ownersock.ErrPathTooLong"},
	{ownersock.ErrBadPath, "ownersock.ErrBadPath"},
	{ownersock.ErrServerRunning, "ownersock.ErrServerRunning"},
	{ownersock.ErrNotSocket, "ownersock.ErrNotSocket"},
	{errors.ErrUnsupported, "unsupported"},
}

// fileSentinels are why the stored files or a backup of them cannot be opened, saved, made
// or brought back, beyond what a route answers. ErrLogAlone comes with ErrMissing, so it stands
// before it.
var fileSentinels = []namedSentinel{
	{errAgain, "restore_asked"},
	{backup.ErrRunning, "backup.ErrRunning"},
	{backup.ErrNotKept, "backup.ErrNotKept"},
	{backup.ErrFolderGone, "backup.ErrFolderGone"},
	{backup.ErrNotOurs, "backup.ErrNotOurs"},
	{sqlitestore.ErrGone, "sqlitestore.ErrGone"},
	{sqlitestore.ErrNoRoom, "sqlitestore.ErrNoRoom"},
	{sqlitestore.ErrSilent, "sqlitestore.ErrSilent"},
	{sqlitestore.ErrLocked, "sqlitestore.ErrLocked"},
	{sqlitestore.ErrNotMounted, "sqlitestore.ErrNotMounted"},
	{sqlitestore.ErrNetworkFolder, "sqlitestore.ErrNetworkFolder"},
	{sqlitestore.ErrLost, "sqlitestore.ErrLost"},
	{sqlitestore.ErrLogAlone, "sqlitestore.ErrLogAlone"},
	{sqlitestore.ErrMissing, "sqlitestore.ErrMissing"},
	{sqlitestore.ErrCopied, "sqlitestore.ErrCopied"},
	{sqlitestore.ErrLogMissing, "sqlitestore.ErrLogMissing"},
	{sqlitestore.ErrNewer, "sqlitestore.ErrNewer"},
	{sqlitestore.ErrOlder, "sqlitestore.ErrOlder"},
	{sqlitestore.ErrEdited, "sqlitestore.ErrEdited"},
	{sqlitestore.ErrRule, "sqlitestore.ErrRule"},
	{sqlitestore.ErrOther, "sqlitestore.ErrOther"},
	{sqlitestore.ErrForeign, "sqlitestore.ErrForeign"},
	{sqlitestore.ErrToday, "sqlitestore.ErrToday"},
}

// settingsSentinels are why a section of the settings is not in force.
var settingsSentinels = []namedSentinel{{libsettings.ErrInvalid, "settings.ErrInvalid"}}

// errorKind names err by the first kind its chain holds: an
// owner's sentinel, a file's, filesafe's or a socket's, the context's end, an httpclient
// cause or status, a path error's op and its errno's text (slogx.Reason), an errno's text,
// else the innermost error's Go type.
func errorKind(err error) string {
	for _, s := range ownerSentinels() {
		if errors.Is(err, s.err) {
			return s.kind
		}
	}
	for _, s := range slices.Concat(settingsSentinels, fileSentinels, filesafeSentinels, socketSentinels) {
		if errors.Is(err, s.err) {
			return s.kind
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	}
	if c := httpclient.CauseOf(err); c != httpclient.CauseUnknown {
		return "upstream_" + c.String()
	}
	if se, ok := errors.AsType[*httpclient.StatusError](err); ok {
		return "upstream_status_" + strconv.Itoa(se.Code)
	}
	if re, ok := errors.AsType[*httpserver.RootRefusalError](err); ok {
		return re.Error() // its fixed text, which names no path
	}
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		if reason := slogx.Reason(pe.Err); reason != "" {
			return pe.Op + ": " + reason
		}
		return pe.Op
	}
	if reason := slogx.Reason(err); reason != "" {
		return reason
	}
	return fmt.Sprintf("%T", innermost(err))
}

// innermost follows err's chain to its end, taking a joined error's first.
func innermost(err error) error {
	for {
		var next error
		switch u := err.(type) {
		case interface{ Unwrap() error }:
			next = u.Unwrap()
		case interface{ Unwrap() []error }:
			if errs := u.Unwrap(); len(errs) > 0 {
				next = errs[0]
			}
		}
		if next == nil {
			return err
		}
		err = next
	}
}
