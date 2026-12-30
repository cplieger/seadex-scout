package signin

import (
	"log/slog"
	"testing"

	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/slogx/capture"
)

// TestAnAccountsChangeSaysWho: the line about a change of an account names who
// made it and whose account it is, and a locked way to sign in, which is what an
// attack looks like, stands above the others.
func TestAnAccountsChangeSaysWho(t *testing.T) {
	for name, tc := range map[string]struct {
		actor string
		event account.Event
		level slog.Level
	}{
		"a person":              {event: account.Event{Kind: account.EventRightsChanged, UserID: 7, Actor: account.EventActor{UserID: 3, SessionID: "sentinel-session"}}, actor: "user:3", level: slog.LevelInfo},
		"an API key":            {event: account.Event{Kind: account.EventUserDeleted, UserID: 7, Actor: account.EventActor{UserID: 3, KeyID: 5}}, actor: "key:5", level: slog.LevelInfo},
		"a command on the host": {event: account.Event{Kind: account.EventRightsChanged, UserID: 7, Actor: account.EventActor{OutOfBand: "admin_socket"}}, actor: "out_of_band:admin_socket", level: slog.LevelInfo},
		"too many wrong ones":   {event: account.Event{Kind: account.EventMethodLocked, UserID: 7}, level: slog.LevelWarn},
	} {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			tellOf(log)(tc.event)
			if n := rec.CountLevel(tc.level, "auth event"); n != 1 {
				t.Fatalf("%d lines at %v, want one: %v", n, tc.level, rec.Messages())
			}
			who, _ := rec.AttrValue("auth event", "actor")
			if whose, _ := rec.AttrValue("auth event", "user_id"); who != tc.actor || whose != "7" {
				t.Errorf("the line says actor=%q user_id=%q, want %q and 7", who, whose, tc.actor)
			}
			if rec.AttrContains("", "", "sentinel") {
				t.Errorf("the line carries the session's id: %v", rec.Records())
			}
		})
	}
}
