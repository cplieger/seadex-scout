// Package admin is the owner-only admin socket: an HTTP server on a unix
// listener that runs the daemon's owner commands, and the CLI's client of
// it. The socket's 0700 directory is its only access control.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/scheduler/trigger"
	"github.com/cplieger/seadex-scout/internal/accounts"
)

// Commands are the daemon's owner commands the socket runs.
type Commands interface {
	// TemporaryPassword issues the owner a one-time password, ending their
	// sessions and, unless keepKeys, their API keys.
	TemporaryPassword(ctx context.Context, keepKeys bool) (account.IssuedTemporaryPassword, error)
	// IssueSetupToken issues a new setup token while no account exists.
	IssueSetupToken(ctx context.Context) (access.Secret, error)
}

// ErrUnavailable is every command's refusal while the account service is
// not running.
var ErrUnavailable = errors.New("admin: the account service did not start")

// Hold is the commands of a daemon in its hold state, which holds no store:
// each answers that the store cannot be opened for reason.
func Hold(reason string) Commands { return hold(reason) }

type hold string

func (r hold) err() error { return &holdError{reason: string(r)} }

func (r hold) TemporaryPassword(context.Context, bool) (account.IssuedTemporaryPassword, error) {
	return account.IssuedTemporaryPassword{}, r.err()
}

func (r hold) IssueSetupToken(context.Context) (access.Secret, error) {
	return access.Secret{}, r.err()
}

type holdError struct{ reason string }

func (e *holdError) Error() string {
	return "the store cannot be opened (" + e.reason + "); stop the container and run " +
		"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"
}

// The subcommands, each its route's path on the socket.
const (
	TemporaryPassword = "temporary-password"
	SetupToken        = "setup-token"
)

// temporaryRequest is temporary-password's body.
type temporaryRequest struct {
	KeepKeys bool `json:"keep_keys,omitempty"`
}

// answer is every route's body. Message is for the terminal; Token is the
// secret the command prints on stdout, the only thing there.
type answer struct {
	Message string `json:"message,omitempty"`
	Token   string `json:"token,omitempty"`
}

const maxBody = 4 << 10

// NewHandler serves cmds' routes. Each command that changes something
// writes one INFO line naming it and the actor; no line carries a password
// or a token.
func NewHandler(cmds Commands, log *slog.Logger) http.Handler {
	h := &handler{cmds: cmds, log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /"+TemporaryPassword, h.temporaryPassword)
	mux.HandleFunc("POST /"+SetupToken, h.setupToken)
	return mux
}

type handler struct {
	cmds Commands
	log  *slog.Logger
}

func (h *handler) temporaryPassword(w http.ResponseWriter, r *http.Request) {
	var req temporaryRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		h.write(w, http.StatusBadRequest, &answer{Message: "the request is not a temporary-password request"})
		return
	}
	issued, err := h.cmds.TemporaryPassword(r.Context(), req.KeepKeys)
	if err != nil {
		h.refuse(w, r, TemporaryPassword, err)
		return
	}
	h.done(r, TemporaryPassword, "keep_keys", req.KeepKeys)
	h.write(w, http.StatusOK, &answer{Token: issued.Password.Reveal(), Message: temporaryWords(&issued, req.KeepKeys)})
}

// temporaryWords tells the owner what the issue did and where the password
// works: once, before it expires, at an HTTPS address only.
func temporaryWords(issued *account.IssuedTemporaryPassword, keepKeys bool) string {
	keys := "the API keys were deleted"
	if keepKeys {
		keys = "the API keys were kept"
	}
	where := "the app's HTTPS address"
	if issued.HTTPSOrigin != "" {
		where = issued.HTTPSOrigin
	}
	return "a one-time password for the owner, shown once: every session ended and " + keys +
		". Sign in with it at " + where + " before " + issued.ExpiresAt.UTC().Format(time.RFC3339) +
		", then choose a new password, then sign in with it again"
}

func (h *handler) setupToken(w http.ResponseWriter, r *http.Request) {
	token, err := h.cmds.IssueSetupToken(r.Context())
	if err != nil {
		h.refuse(w, r, SetupToken, err)
		return
	}
	h.done(r, SetupToken)
	h.write(w, http.StatusOK, &answer{Token: token.Reveal()})
}

func (h *handler) done(r *http.Request, command string, attrs ...any) {
	h.log.InfoContext(r.Context(), "admin command", append([]any{"command", command, "actor", accounts.AdminActor}, attrs...)...)
}

// refuse answers err, a command's refusal, with its words; a fault is
// logged and answered without its text.
func (h *handler) refuse(w http.ResponseWriter, r *http.Request, command string, err error) {
	he, isHold := errors.AsType[*holdError](err)
	policy, isPolicy := errors.AsType[*account.PolicyError](err)
	switch {
	case isPolicy:
		h.write(w, http.StatusForbidden, &answer{Message: "the account refused the command (" + policy.Reason + "); nothing changed"})
	case errors.Is(err, accounts.ErrNoOwner):
		h.write(w, http.StatusConflict, &answer{Message: "no account exists yet: run seadex-scout admin setup-token and enter the token it prints on the setup page"})
	case errors.Is(err, accounts.ErrManyUsers):
		h.write(w, http.StatusConflict, &answer{Message: "more than one account is stored, which seadex-scout never creates; " +
			"nothing changed, and the daemon's log names the count"})
	case errors.Is(err, account.ErrSetupComplete):
		h.write(w, http.StatusConflict, &answer{Message: "setup is complete: an account exists, so no setup token is issued"})
	case isHold:
		h.write(w, http.StatusServiceUnavailable, &answer{Message: he.Error()})
	case errors.Is(err, ErrUnavailable):
		h.write(w, http.StatusServiceUnavailable, &answer{Message: "sign-in is unavailable: the account service did not start; the daemon's log says why"})
	default:
		h.log.ErrorContext(r.Context(), "admin command failed", "command", command, "actor", accounts.AdminActor, "error", err)
		h.write(w, http.StatusInternalServerError, &answer{Message: "the command failed; the daemon's log says why"})
	}
}

func (h *handler) write(w http.ResponseWriter, status int, a *answer) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(a); err != nil {
		h.log.Warn("the admin socket's answer was not delivered", "error", err)
	}
}

// Listen binds the owner-only admin socket at path, in a directory
// filesafe.EnsurePrivateDir creates or proves owned and owner-only; a refused
// directory's error names no path. Call it during single-threaded boot:
// trigger.Listen swaps the process umask while it binds.
func Listen(path string) (net.Listener, error) {
	if _, err := filesafe.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("admin socket directory: %w", err)
	}
	ln, err := trigger.Listen(path)
	if err != nil {
		return nil, fmt.Errorf("listen on admin socket: %w", err)
	}
	return ln, nil
}

// The socket server's limits: a command is one short request.
const (
	readTimeout   = 10 * time.Second
	writeTimeout  = time.Minute
	shutdownGrace = 10 * time.Second
)

// Serve answers h on ln until ctx ends, then drains and returns; it closes
// ln. A command in flight at the end is given shutdownGrace.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := httpserver.New(h)
	srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout = readTimeout, readTimeout, writeTimeout
	if err := httpserver.Run(ctx, srv, ln, httpserver.WithShutdownGrace(shutdownGrace)); err != nil {
		return fmt.Errorf("admin socket: %w", err)
	}
	return nil
}
