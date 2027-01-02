package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/slogx"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestASecretInsideAnotherValueStaysHidden: in JSON a struct or a list shows its fields, so each type
// that holds a secret hides it by itself, in both forms of the log.
func TestASecretInsideAnotherValueStaysHidden(t *testing.T) {
	const made = "made-up-sentinel"
	var key settings.Key
	if err := json.Unmarshal([]byte(`"`+made+`"`), &key); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	l := slog.New(linesInBothForms(&out))
	for name, v := range map[string]any{
		"a stored secret": settings.Secret{Value: masked.NewSecret(made)}, "the key of an arr": settings.ArrSecrets{APIKey: key},
		"those of the indexer": settings.IndexerSecrets{ProwlarrKey: key, ABPasskey: key}, "a key": key,
		"a save": settingsapi.Save[settings.ArrConnection, settings.ArrSecrets]{Secrets: settings.ArrSecrets{APIKey: key}},
	} {
		out.Reset()
		l.Info("probe", "value", v, "inside", struct{ In any }{v}, "list", []any{v}, slog.Group("group", "value", v))
		if strings.Contains(out.String(), made) {
			t.Errorf("%s is in the log: %s", name, out.String())
		}
	}
}

// TestErrorAttrIsKind: through the composition root's
// handler, an error-valued attribute names its kind and none of the error's
// text. Serial: mutates slog.Default.
func TestErrorAttrIsKind(t *testing.T) {
	refused := &url.Error{Op: "Get", URL: "https://h/api?apikey=SECRET", Err: &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 8989}, Err: syscall.ECONNREFUSED,
	}}
	pathErr := &fs.PathError{Op: "open", Path: "/data/seadex-scout.db", Err: syscall.EACCES}
	var syntaxErr error
	if err := json.Unmarshal([]byte(`{"apikey": SECRET}`), new(any)); err != nil {
		syntaxErr = fmt.Errorf("decode /data/x.json: %w", err)
	}
	cases := []struct {
		name string
		log  func(*slog.Logger)
		key  string
		kind string
	}{
		{"an upstream URL error names its cause", func(l *slog.Logger) { l.Warn("probe", "error", refused) }, "error_type", "upstream_refused"},
		{"a failed call has its cause beside it", func(l *slog.Logger) { l.Warn("probe", "error", refused) }, "cause", "refused"},
		{"a cause of the line's own stands", func(l *slog.Logger) { l.Warn("probe", "error", refused, "cause", "own") }, "cause", "own"},
		{"an error that is no failed call has none", func(l *slog.Logger) { l.Error("probe", "error", pathErr) }, "cause", ""},
		{"a path error names its op and errno", func(l *slog.Logger) { l.Error("probe", "error", pathErr) }, "error_type", "open: permission denied"},
		{"stored bytes around ErrFull name the store's sentinel", func(l *slog.Logger) {
			l.Error("probe", "error", fmt.Errorf("put row %q at /data/seadex-scout.db: %w", "stored-bytes-SECRET", store.ErrFull))
		}, "error_type", "store.ErrFull"},
		{"a wrapped deadline", func(l *slog.Logger) {
			l.Warn("probe", "error", fmt.Errorf("GET https://h/api?apikey=SECRET: %w", context.DeadlineExceeded))
		}, "error_type", "deadline_exceeded"},
		{"an error inside a group", func(l *slog.Logger) { l.Error("probe", slog.Group("call", "error", pathErr)) }, "call.error_type", "open: permission denied"},
		{"an error in a logger's own attrs", func(l *slog.Logger) { l.With("error", pathErr).Error("probe") }, "error_type", "open: permission denied"},
		{"an error under a logger's group", func(l *slog.Logger) { l.WithGroup("call").Error("probe", "error", pathErr) }, "call.error_type", "open: permission denied"},
		{"an owner sentinel comes before the context", func(l *slog.Logger) {
			l.Warn("probe", "error", fmt.Errorf("save SECRET: %w: %w", libsettings.ErrInvalid, context.Canceled))
		}, "error_type", "settings.ErrInvalid"},
		{"a canceled context", func(l *slog.Logger) { l.Info("probe", "error", fmt.Errorf("SECRET: %w", context.Canceled)) }, "error_type", "canceled"},
		{"an httpclient status", func(l *slog.Logger) { l.Warn("probe", "error", &httpclient.StatusError{Code: 503}) }, "error_type", "upstream_status_503"},
		{"a wrapped httpclient status", func(l *slog.Logger) {
			l.Warn("probe", "error", fmt.Errorf("SECRET: %w", httpclient.NewStatusError(401, 0)))
		}, "error_type", "upstream_status_401"},
		{"an httpclient cause", func(l *slog.Logger) {
			l.Warn("probe", "error", fmt.Errorf("SECRET: %w", httpclient.NewResponseTooLargeError(1)))
		}, "error_type", "upstream_too_large"},
		{"a filesafe owner refusal comes before its permission error", func(l *slog.Logger) {
			l.Error("probe", "error", refusal(filesafe.ErrNotOwned, pathErr))
		}, "error_type", "filesafe.ErrNotOwned"},
		{"a raced symlink names the symlink, not the race", func(l *slog.Logger) {
			l.Error("probe", "error", refusal(filesafe.ErrSymlinkTarget, errors.Join(filesafe.ErrRaced, pathErr)))
		}, "error_type", "filesafe.ErrSymlinkTarget"},
		{"a raced occupant names what it found, not the race", func(l *slog.Logger) {
			l.Error("probe", "error", refusal(filesafe.ErrNotDirectory, errors.Join(filesafe.ErrRaced, pathErr)))
		}, "error_type", "filesafe.ErrNotDirectory"},
		{"filesafe.ErrEmptyPath", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrEmptyPath, nil)) }, "error_type", "filesafe.ErrEmptyPath"},
		{"filesafe.ErrUnsafePath", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrUnsafePath, nil)) }, "error_type", "filesafe.ErrUnsafePath"},
		{"filesafe.ErrInvalidArgument", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrInvalidArgument, nil)) }, "error_type", "filesafe.ErrInvalidArgument"},
		{"filesafe.ErrFileTooLarge", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrFileTooLarge, nil)) }, "error_type", "filesafe.ErrFileTooLarge"},
		{"filesafe.ErrSymlinkTarget", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrSymlinkTarget, nil)) }, "error_type", "filesafe.ErrSymlinkTarget"},
		{"filesafe.ErrRaced", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrRaced, nil)) }, "error_type", "filesafe.ErrRaced"},
		{"filesafe.ErrNotRegular", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrNotRegular, nil)) }, "error_type", "filesafe.ErrNotRegular"},
		{"filesafe.ErrNotDirectory", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrNotDirectory, nil)) }, "error_type", "filesafe.ErrNotDirectory"},
		{"filesafe.ErrNotOwned", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrNotOwned, nil)) }, "error_type", "filesafe.ErrNotOwned"},
		{"filesafe.ErrLeaseHeld", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrLeaseHeld, nil)) }, "error_type", "filesafe.ErrLeaseHeld"},
		{"filesafe.ErrModeNotStored", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrModeNotStored, nil)) }, "error_type", "filesafe.ErrModeNotStored"},
		{"filesafe.ErrParentNotSynced", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrParentNotSynced, nil)) }, "error_type", "filesafe.ErrParentNotSynced"},
		{"filesafe.ErrAborted", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrAborted, nil)) }, "error_type", "filesafe.ErrAborted"},
		{"filesafe.ErrFileBusy", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrFileBusy, nil)) }, "error_type", "filesafe.ErrFileBusy"},
		{"filesafe.ErrModeUnsupported", func(l *slog.Logger) { l.Error("probe", "error", refusal(filesafe.ErrModeUnsupported, nil)) }, "error_type", "filesafe.ErrModeUnsupported"},
		{"a backup that failed names why", func(l *slog.Logger) {
			l.Error("probe", "error", fmt.Errorf("copy SECRET: %w", sqlitestore.ErrGone))
		}, "error_type", "sqlitestore.ErrGone"},
		{"a log that stands alone comes before its missing file", func(l *slog.Logger) {
			l.Error("probe", "error", fmt.Errorf("%w: %w", sqlitestore.ErrMissing, sqlitestore.ErrLogAlone))
		}, "error_type", "sqlitestore.ErrLogAlone"},
		{"an end for a restore", func(l *slog.Logger) { l.Info("probe", "cause", errAgain) }, "cause_type", "restore_asked"},
		{"a bare errno", func(l *slog.Logger) { l.Warn("probe", "error", fmt.Errorf("SECRET: %w", syscall.ENOENT)) }, "error_type", "no such file or directory"},
		{"else the innermost type", func(l *slog.Logger) { l.Warn("probe", "error", syntaxErr) }, "error_type", "*json.SyntaxError"},
		{"an error under another key", func(l *slog.Logger) { l.Warn("probe", "cause", errors.New("SECRET")) }, "cause_type", "*errors.errorString"},
	}
	for format, name := range map[slogx.Format]string{slogx.JSON: "json", slogx.Text: "text"} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					capture.SwapDefault(t, slog.Default())
					prevLevel := logLevel
					t.Cleanup(func() { logLevel = prevLevel })
					var out bytes.Buffer
					setLogger(slogx.Options{Format: format, Output: &out, Level: slog.LevelDebug})
					tc.log(slog.Default())
					line := out.String()
					for _, leak := range []string{"SECRET", "apikey", "/data", "10.9.8.7", "stored-bytes"} {
						if strings.Contains(line, leak) {
							t.Errorf("line holds %q: %s", leak, line)
						}
					}
					if got := attrOf(t, format, line, tc.key); got != tc.kind {
						t.Errorf("%s = %q, want %q in %s", tc.key, got, tc.kind, line)
					}
				})
			}
		})
	}
}

// TestPathErrorKindIsOpAndReason: a path error's kind is its op and
// slogx.Reason's text for its errno, and the line holds no path. Serial:
// mutates slog.Default.
func TestPathErrorKindIsOpAndReason(t *testing.T) {
	file := filepath.Join(t.TempDir(), "run")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mkdirErr := os.Mkdir(filepath.Join(file, "trigger"), 0o700)
	if _, ok := errors.AsType[*fs.PathError](mkdirErr); !ok {
		t.Fatalf("mkdir under a file = %v, want a *fs.PathError", mkdirErr)
	}
	// The texts are Linux's: the app and its CI run on Linux only.
	for _, tc := range []struct {
		name string
		err  error
		kind string
	}{
		{"a socket directory that cannot be made", fmt.Errorf("listen on trigger socket: %w", mkdirErr), "mkdir: not a directory"},
		{"an errno Go has no name for", &fs.PathError{Op: "open", Path: file, Err: syscall.Errno(1000)}, "open: errno 1000"},
		{"a path error with no errno", &fs.PathError{Op: "open", Path: file, Err: fs.ErrInvalid}, "open"},
		{"a folder that takes no socket", errors.Join(fmt.Errorf("listen on trigger socket: %w", syscall.EOPNOTSUPP)), "unsupported"},
		{"a socket another process serves", fmt.Errorf("listen on trigger socket: %w", ownersock.ErrServerRunning), "ownersock.ErrServerRunning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture.SwapDefault(t, slog.Default())
			prevLevel := logLevel
			t.Cleanup(func() { logLevel = prevLevel })
			var out bytes.Buffer
			setLogger(slogx.Options{Format: slogx.JSON, Output: &out, Level: slog.LevelDebug})
			slog.Error("probe", "error", tc.err)
			line := out.String()
			if lineHolds(t, line, file) {
				t.Errorf("line holds the path: %s", line)
			}
			if got := attrOf(t, slogx.JSON, line, "error_type"); got != tc.kind {
				t.Errorf("error_type = %q, want %q in %s", got, tc.kind, line)
			}
		})
	}
}

// TestRecoveredPanicStackHoldsNoPath: a handler panic that httpserver's
// Recoverer logs through the composition root's handler carries the panic's
// type and a stack whose frames name base-name files (slogx.PanicAttrs owns
// the frame format), and never the panic's value. Serial: mutates
// slog.Default.
func TestRecoveredPanicStackHoldsNoPath(t *testing.T) {
	const value = "boom-7f3a-not-for-logs"
	capture.SwapDefault(t, slog.Default())
	prevLevel := logLevel
	t.Cleanup(func() { logLevel = prevLevel })
	var out bytes.Buffer
	setLogger(slogx.Options{Format: slogx.JSON, Output: &out, Level: slog.LevelDebug})
	panics := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(value) })
	httpserver.Recoverer(httpserver.WithRecoverLogger(slog.Default()))(panics).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	line := out.String()
	if lineHolds(t, line, value) {
		t.Errorf("line holds the panic value: %s", line)
	}
	if got := attrOf(t, slogx.JSON, line, "panic_type"); got != "string" {
		t.Errorf("panic_type = %q, want string in %s", got, line)
	}
	stack := attrOf(t, slogx.JSON, line, "stack")
	if stack == "" {
		t.Fatalf("no stack in %s", line)
	}
	if dir := regexp.MustCompile(`[ \t]\S*[/\\]\S*:\d+`).FindString(stack); dir != "" {
		t.Errorf("a stack frame names a directory: %q", dir)
	}
}

// lineHolds reports whether a key or string value of the JSON line, decoded,
// contains sub: a raw check on the encoded line misses an escaped form.
func lineHolds(t *testing.T, line, sub string) bool {
	t.Helper()
	var rec map[string]any
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("line is not JSON: %q", line)
	}
	var holds func(v any) bool
	holds = func(v any) bool {
		switch v := v.(type) {
		case string:
			return strings.Contains(v, sub)
		case map[string]any:
			for k, e := range v {
				if strings.Contains(k, sub) || holds(e) {
					return true
				}
			}
		case []any:
			return slices.ContainsFunc(v, holds)
		}
		return false
	}
	return holds(rec)
}

// refusal is class over cause in filesafe's NameError unwrap order, wrapped
// by its caller: filesafe's own error types are built only inside filesafe.
func refusal(class, cause error) error {
	return fmt.Errorf("socket directory /data/run: %w", errors.Join(class, cause))
}

// attrOf reads the dotted key from one rendered line.
func attrOf(t *testing.T, format slogx.Format, line, key string) string {
	t.Helper()
	if format == slogx.Text {
		_, v, ok := strings.Cut(line, " "+key+"=")
		if !ok {
			return ""
		}
		if q, err := strconv.QuotedPrefix(v); err == nil {
			s, _ := strconv.Unquote(q)
			return s
		}
		v, _, _ = strings.Cut(v, " ")
		return strings.TrimSpace(v)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("line is not JSON: %q", line)
	}
	path := strings.Split(key, ".")
	var v any = rec
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		v = m[p]
	}
	s, _ := v.(string)
	return s
}

// TestOwnerSentinelKindsAreNamed holds every owner sentinel to a kind of
// the <owner>.<Name> form: a store code added without a name in
// storeSentinelNames would log its position instead.
func TestOwnerSentinelKindsAreNamed(t *testing.T) {
	t.Parallel()
	for _, s := range ownerSentinels() {
		if strings.ContainsAny(s.kind, "[]") {
			t.Errorf("kind %q names a position", s.kind)
		}
	}
}
