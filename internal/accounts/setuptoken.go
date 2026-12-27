package accounts

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/filesafe"
)

const (
	// setupTokenEvery is the setup token's default life in access, so a
	// token is reissued as the one in the file expires.
	setupTokenEvery = 24 * time.Hour
	setupFileMode   = 0o600
)

// unclaimedWindow is the INFO line at start and at each reissue while no
// account exists. It never carries the token.
const unclaimedWindow = "no account exists yet: run `docker exec <container> seadex-scout admin setup-token` " +
	"on the host and enter the token it prints on the setup page"

// setupToken owns the setup-token file: it writes the token access issues
// while setup is required and removes the file once an account exists. mu
// serialises every write and removal, so a reissue racing the owner's
// sign-in never leaves a file behind the removal.
type setupToken struct {
	svc   *account.Service
	log   *slog.Logger
	ticks <-chan time.Time
	stop  context.CancelFunc
	done  chan struct{}
	path  string
	mu    sync.Mutex
}

// start refreshes the file once, then on every tick until Shutdown. A nil
// ticks channel is a 24-hour ticker.
func (s *setupToken) start(ctx context.Context) {
	s.refresh(ctx)
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.stop, s.done = cancel, make(chan struct{})
	ticks := s.ticks
	var ticker *time.Ticker
	if ticks == nil {
		ticker = time.NewTicker(setupTokenEvery)
		ticks = ticker.C
	}
	go func() {
		defer close(s.done)
		if ticker != nil {
			defer ticker.Stop()
		}
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticks:
				s.refresh(runCtx)
			}
		}
	}()
}

// shutdown stops the reissue loop and waits for a refresh in progress.
func (s *setupToken) shutdown(ctx context.Context) error {
	if s == nil || s.stop == nil {
		return nil
	}
	s.stop()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// refresh issues a token into the file while setup is required, and removes
// a leftover file once it is not. A failure is logged and retried at the
// next tick; `admin setup-token` issues one meanwhile.
func (s *setupToken) refresh(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.issue(ctx, account.OutOfBand("startup"))
	fe, isFile := errors.AsType[*tokenFileError](err)
	switch {
	case errors.Is(err, account.ErrSetupComplete):
	case isFile:
		// The issue voided the file's token, so a file left in place
		// would hand the owner a token setup refuses.
		remedy := "run `docker exec <container> seadex-scout admin setup-token` for a token"
		if errors.Is(fe.err, filesafe.ErrModeTooOpen) || errors.Is(fe.err, filesafe.ErrNotOwned) {
			// The admin socket shares this folder, so `admin setup-token` fails too.
			remedy = "its folder must be owned by this container's user and open to it alone: run `chmod 700` or `chown` on it, then restart"
		}
		s.log.Error("could not write the setup token file; "+remedy, "setup_token_file", s.path, "error", fe.err)
		if rmErr := os.Remove(s.path); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			s.log.Error("could not remove the setup token file", "setup_token_file", s.path, "error", rmErr)
		}
	case err != nil:
		s.log.Error("could not issue a setup token; retrying in 24 hours", "setup_token_file", s.path, "error", err)
	default:
		s.log.Info(unclaimedWindow, "setup_token_file", s.path)
	}
}

// reissue is refresh for the admin socket: the token is returned to its
// caller, and a file that cannot be written leaves the returned token the
// only one that works.
func (s *setupToken) reissue(ctx context.Context) (access.Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, err := s.issue(ctx, account.OutOfBand(AdminActor))
	if fe, ok := errors.AsType[*tokenFileError](err); ok {
		s.log.Error("could not write the setup token file; the token the admin socket printed is the one that works",
			"setup_token_file", s.path, "error", fe.err)
		return token, nil
	}
	return token, err
}

// tokenFileError is a token that was issued but not written to the file.
type tokenFileError struct{ err error }

func (e *tokenFileError) Error() string { return "write the setup token file: " + e.err.Error() }
func (e *tokenFileError) Unwrap() error { return e.err }

// issue issues a token as actor and writes it to the file while setup is
// required, voiding every earlier token; once an account exists it removes
// a leftover file and answers account.ErrSetupComplete. The caller holds mu.
func (s *setupToken) issue(ctx context.Context, actor account.Actor) (access.Secret, error) { //nolint:gocritic // hugeParam: account's Actor is passed by value
	state, err := s.svc.State(ctx, account.Client{})
	if err != nil {
		return access.Secret{}, fmt.Errorf("read whether an account exists: %w", err)
	}
	if !state.SetupRequired {
		s.remove()
		return access.Secret{}, account.ErrSetupComplete
	}
	token, err := s.svc.IssueSetupToken(ctx, actor, 0)
	switch {
	case errors.Is(err, account.ErrSetupComplete):
		s.remove()
		return access.Secret{}, err
	case err != nil:
		return access.Secret{}, err
	}
	// WriteFile's own mkdir never judges a directory that exists, and another
	// uid can replace the token's name in one it can write.
	if _, err = filesafe.EnsurePrivateDir(filepath.Dir(s.path)); err != nil {
		return token, &tokenFileError{err: err}
	}
	_, err = filesafe.WriteFile(ctx, s.path, []byte(token.Reveal()+"\n"), filesafe.WithMode(setupFileMode))
	if err != nil {
		return token, &tokenFileError{err: err}
	}
	return token, nil
}

// signedIn removes the file on a sign-in, which setup's own sign-in is.
func (s *setupToken) signedIn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove()
}

func (s *setupToken) remove() {
	err := os.Remove(s.path)
	switch {
	case err == nil:
		s.log.Info("the owner account exists, so the setup token file was removed", "setup_token_file", s.path)
	case !errors.Is(err, fs.ErrNotExist):
		s.log.Error("could not remove the setup token file", "setup_token_file", s.path, "error", err)
	}
}
