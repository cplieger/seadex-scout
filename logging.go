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

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/httpclient"
	httpclientv2 "github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/slogx"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// The log variables, read once at start.
const (
	envLogLevel  envx.Key = "LOG_LEVEL"
	envLogFormat envx.Key = "LOG_FORMAT"
)

// logLevel is the installed default logger's level, which
// settings.logLevel sets until restart. Like slog's default logger it is
// process state: installLogger and configureLogger replace it.
var logLevel = new(slog.LevelVar)

// installLogger installs the initial JSON handler on stdout before the log
// variables are read, so even their warnings emit as structured JSON. The
// level starts at Info until configureLogger applies LOG_LEVEL and
// LOG_FORMAT.
func installLogger() {
	setLogger(slogx.Options{Format: slogx.JSON, Output: os.Stdout})
}

// configureLogger installs the final handler on out. Both formats render the
// record time in UTC (via slogx.UTCTime).
func configureLogger(out io.Writer, level slog.Level, format slogx.Format) {
	setLogger(slogx.Options{Format: format, Output: out, Level: level})
}

// setLogger installs slogx's handler under errorKindHandler as the default
// logger; every logger v3 builds or hands a library derives from it.
func setLogger(opts slogx.Options) {
	h, level := slogx.NewHandler(opts)
	logLevel = level
	slog.SetDefault(slog.New(errorKindHandler{h}))
}

// setupLogging installs the handler on out that LOG_LEVEL and LOG_FORMAT
// name: info and JSON while unset or unrecognized. An unrecognized value is
// warned of, through the installed handler, by its variable's name only.
func setupLogging(out io.Writer) {
	level, levelOK := slogx.ParseLevel(envx.String(envLogLevel), slog.LevelInfo)
	format, formatOK := slogx.ParseFormat(envx.String(envLogFormat), slogx.JSON)
	configureLogger(out, level, format)
	if !levelOK {
		slog.Warn("unrecognized LOG_LEVEL; defaulting to info", "variable", string(envLogLevel))
	}
	if !formatOK {
		slog.Warn("unrecognized LOG_FORMAT; defaulting to json", "variable", string(envLogFormat))
	}
}

// errorKindHandler replaces every error-valued attribute, inside a group
// too, with <key>_kind naming the error by errorKind, so no line carries an
// error's text: that text holds operands such as a path, a URL
// with its query or stored bytes.
type errorKindHandler struct{ inner slog.Handler }

func (h errorKindHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h errorKindHandler) Handle(ctx context.Context, r slog.Record) error { //nolint:gocritic // hugeParam: slog.Handler's signature
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(kindAttr(a))
		return true
	})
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

// storeSentinelNames names the store's sentinels, which wirespec's store
// owner keys by position, by their variable.
var storeSentinelNames = map[error]string{bolttable.ErrCommit: "ErrCommit", store.ErrStopping: "ErrStopping", bolttable.ErrCorrupt: "ErrCorrupt"}

// ownerSentinels is every sentinel the product table's owners declare, as
// <owner>.<name>, in a fixed order so one error always logs one kind.
var ownerSentinels = sync.OnceValue(func() []namedSentinel {
	t := wirespec.Product()
	owners := slices.Clone(t.Owners)
	for _, ep := range t.Endpoints {
		owners = append(owners, ep.Owners...)
	}
	var out []namedSentinel
	seen := map[string]bool{}
	for _, o := range owners {
		for name, err := range o.Sentinels {
			if n, ok := storeSentinelNames[err]; ok && o.Name == "store" {
				name = n
			}
			kind := o.Name + "." + name
			if !seen[kind] {
				seen[kind] = true
				out = append(out, namedSentinel{err: err, kind: kind})
			}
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
	{filesafe.ErrModeTooOpen, "filesafe.ErrModeTooOpen"},
	{filesafe.ErrLeaseHeld, "filesafe.ErrLeaseHeld"},
	{filesafe.ErrModeNotStored, "filesafe.ErrModeNotStored"},
	{filesafe.ErrParentNotSynced, "filesafe.ErrParentNotSynced"},
	{filesafe.ErrAborted, "filesafe.ErrAborted"},
	{filesafe.ErrFileBusy, "filesafe.ErrFileBusy"},
	{filesafe.ErrModeUnsupported, "filesafe.ErrModeUnsupported"},
	{filesafe.ErrRaced, "filesafe.ErrRaced"},
}

// errorKind names err by the first kind its chain holds: an
// owner's sentinel, a filesafe sentinel, the context's end, an httpclient
// cause or status, a path error's op and its errno's text (slogx.Reason),
// else the innermost error's Go type.
func errorKind(err error) string {
	for _, s := range ownerSentinels() {
		if errors.Is(err, s.err) {
			return s.kind
		}
	}
	for _, s := range filesafeSentinels {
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
	if c := httpclientv2.CauseOf(err); c != httpclientv2.CauseUnknown {
		return "upstream_" + c.String()
	}
	if se, ok := errors.AsType[*httpclient.StatusError](err); ok {
		return "upstream_status_" + strconv.Itoa(se.Code)
	}
	if se, ok := errors.AsType[*httpclientv2.StatusError](err); ok {
		return "upstream_status_" + strconv.Itoa(se.Code)
	}
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		if reason := slogx.Reason(pe.Err); reason != "" {
			return pe.Op + ": " + reason
		}
		return pe.Op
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
