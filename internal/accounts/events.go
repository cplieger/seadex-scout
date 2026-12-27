package accounts

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/textsafe"
)

// Closer closes what a credential holds open, such as its streams and its
// running batches. The hooks call it in the committing goroutine, so it
// must not block.
type Closer interface {
	CloseSessions(ids []string)
	CloseKeys(ids []int64)
}

// endsSessions classifies every account.EventKind: true for a kind whose
// SessionIDs name ended sessions. The kind decides, never the presence of
// SessionIDs: a signed_in or stepped_up event names a live session.
var endsSessions = map[account.EventKind]bool{
	account.EventSignedIn:                   false,
	account.EventSessionRevoked:             true,
	account.EventUserSessionsRevoked:        true,
	account.EventSessionsExpired:            true,
	account.EventPasswordSet:                false,
	account.EventPasswordChanged:            false,
	account.EventPasswordRemoved:            false,
	account.EventPasskeyAdded:               false,
	account.EventPasskeyRemoved:             false,
	account.EventOIDCLinked:                 false,
	account.EventOIDCUnlinked:               false,
	account.EventSetupTokenIssued:           false,
	account.EventKeyMinted:                  false,
	account.EventKeyRevoked:                 false,
	account.EventKeyRotated:                 false,
	account.EventSteppedUp:                  false,
	account.EventUserDisabled:               true,
	account.EventUserEnabled:                false,
	account.EventUserDeleted:                true,
	account.EventRoleChanged:                true,
	account.EventUserCreated:                false,
	account.EventInviteIssued:               false,
	account.EventMethodLocked:               false,
	account.EventMethodReenabled:            false,
	account.EventOwnerSet:                   false,
	account.EventOwnerRemoved:               false,
	account.EventSSOModeChanged:             false,
	account.EventTemporaryPasswordWithdrawn: false,
	account.EventTemporaryPasswordSet:       false,
	account.EventTemporaryPasswordUsed:      false,
	account.EventOIDCNotAdmitted:            false,
	account.EventRoleSynced:                 true,
	account.EventTOTPAdded:                  false,
	account.EventTOTPReplaced:               false,
	account.EventTOTPRemoved:                false,
	account.EventRecoveryCodeIssued:         false,
	account.EventRecoveryCodeUsed:           false,
	account.EventRecoveryCodeReplaced:       false,
	account.EventSecondFactorFailed:         false,
	account.EventSecondFactorReset:          false,
	account.EventUserApproved:               false,
	account.EventRegistrationExpired:        false,
}

func (a *Auth) eventLine(ev *account.Event) {
	level := slog.LevelInfo
	if ev.Kind == account.EventMethodLocked {
		level = slog.LevelWarn
	}
	attrs := []slog.Attr{slog.String("kind", textsafe.SanitizeSingleLine(string(ev.Kind)))}
	if ev.Method != "" {
		attrs = append(attrs, slog.String("method", textsafe.SanitizeSingleLine(string(ev.Method))))
	}
	if ev.UserID != 0 {
		attrs = append(attrs, slog.Int64("user_id", ev.UserID))
	}
	if actor := actorOf(&ev.Actor); actor != "" {
		attrs = append(attrs, slog.String("actor", actor))
	}
	if ev.KeyID != 0 {
		attrs = append(attrs, slog.Int64("key_id", ev.KeyID))
	}
	if ev.PasskeyID != 0 {
		attrs = append(attrs, slog.Int64("passkey_id", ev.PasskeyID))
	}
	if len(ev.SessionIDs) > 0 {
		attrs = append(attrs, slog.Int("sessions", len(ev.SessionIDs)))
	}
	a.log.LogAttrs(context.Background(), level, "auth event", attrs...)
}

func (a *Auth) auditLine(e *access.AuditEvent) {
	level := slog.LevelInfo
	if !e.Success {
		level = slog.LevelWarn
	}
	attrs := []slog.Attr{slog.String("kind", textsafe.SanitizeSingleLine(e.Kind))}
	for _, f := range []struct{ name, value string }{
		{"client", e.IP}, {"method", string(e.Method)}, {"username", e.Username}, {"reason", e.Reason},
	} {
		if f.value != "" {
			attrs = append(attrs, slog.String(f.name, textsafe.SanitizeSingleLine(f.value)))
		}
	}
	if e.UserID != 0 {
		attrs = append(attrs, slog.Int64("user_id", e.UserID))
	}
	if e.KeyID != 0 {
		attrs = append(attrs, slog.Int64("key_id", e.KeyID))
	}
	a.log.LogAttrs(context.Background(), level, "auth request", attrs...)
}

// signedInFromOutside reports whether a is a committed sign-in, a step-up
// aside, of a named account from an address neither private nor loopback,
// so 100.64.0.0/10 counts as outside.
func signedInFromOutside(a *access.AuditEvent) bool {
	if !a.Success || a.Username == "" || !strings.HasSuffix(a.Kind, ".success") || strings.HasPrefix(a.Kind, "stepup.") {
		return false
	}
	ip, err := netip.ParseAddr(a.IP)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return !ip.IsPrivate() && !ip.IsLoopback()
}

// actorOf names who caused an event without a session id: the out-of-band
// channel, the key, or the signed-in user.
func actorOf(a *account.EventActor) string {
	switch {
	case a.OutOfBand != "":
		return "out_of_band:" + textsafe.SanitizeSingleLine(a.OutOfBand)
	case a.KeyID != 0:
		return "key:" + strconv.FormatInt(a.KeyID, 10)
	case a.SessionID != "":
		return "session"
	}
	return ""
}

// onEvent is account.Config.OnEvent. It writes the event's line, ends what
// an ended session or a revoked key held, removes the setup token file on a
// sign-in and starts a created account's seen mark write. Once Shutdown has
// stopped the hooks it writes the line only.
func (a *Auth) onEvent(ev account.Event) { //nolint:gocritic // hugeParam: OnEvent's signature
	a.eventLine(&ev)
	if a.stopped.Load() {
		return
	}
	if endsSessions[ev.Kind] && len(ev.SessionIDs) > 0 {
		for _, c := range a.closers {
			c.CloseSessions(ev.SessionIDs)
		}
	}
	if ev.Kind == account.EventKeyRevoked && ev.KeyID != 0 {
		for _, c := range a.closers {
			c.CloseKeys([]int64{ev.KeyID})
		}
	}
	switch ev.Kind {
	case account.EventSignedIn:
		a.setup.signedIn()
	case account.EventUserCreated:
		a.startSeen(ev.UserID)
	default:
	}
}

// onAudit is accesshttp.Config.Audit. It keeps nothing of r.
func (a *Auth) onAudit(_ *http.Request, e access.AuditEvent) { //nolint:gocritic // hugeParam: Audit's signature
	a.Audit(&e)
}

// Audit writes e's WARN or INFO auth request line, the one audit writer of
// both trees: accesshttp's routes and the server's guard over the app's own
// rows.
func (a *Auth) Audit(e *access.AuditEvent) {
	a.auditLine(e)
	if a.outside != nil && !a.stopped.Load() && signedInFromOutside(e) {
		a.outside(e.Username)
	}
}

// startSeen writes the account's seen mark on its own goroutine, which
// Shutdown waits for. Holding seenMu from the stopped check to the Add keeps
// a write from starting after Shutdown's wait began.
func (a *Auth) startSeen(userID int64) {
	a.seenMu.Lock()
	defer a.seenMu.Unlock()
	if a.stopped.Load() {
		return
	}
	a.seen.Go(func() {
		if err := a.store.writeSeen(context.Background(), userID); err != nil {
			a.log.Error("could not write the new account's seen mark", "user_id", userID, "error", err)
		}
	})
}

// stopHooks stops the hooks' work but their lines, then waits for a running
// seen mark write.
func (a *Auth) stopHooks(ctx context.Context) error {
	a.seenMu.Lock()
	a.stopped.Store(true)
	a.seenMu.Unlock()
	done := make(chan struct{})
	go func() {
		a.seen.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
