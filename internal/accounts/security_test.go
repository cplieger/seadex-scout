package accounts_test

import (
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// TestPublishSecurity pins that a publish is one swap: every later
// operation reads the new values, and one holding the old ones keeps them.
func TestPublishSecurity(t *testing.T) {
	sec := withOIDC("https://localhost:9118")
	c := compose(t, sec)
	held := accounts.Held(c.auth)
	oldRules, oldRP, oldTimeouts := held()
	next := sec
	next.PublicURL = "https://seadex.example.com"
	next.SessionIdleMinutes, next.SessionAbsoluteMinutes = 90, 600
	v, err := settings.Validate(&next)
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.auth.PrepareSecurity(t.Context(), v.(*settings.Security), &sec, access.Principal{})
	if err != nil {
		t.Fatalf("PrepareSecurity: %v", err)
	}
	if r := accounts.RulesOf(c.auth); r.HTTPSOrigin != "https://localhost:9118" {
		t.Fatalf("PrepareSecurity published: HTTPSOrigin %q", r.HTTPSOrigin)
	}
	c.auth.PublishSecurity(s, masked.Secret{})
	if r := accounts.RulesOf(c.auth); r.HTTPSOrigin != "https://seadex.example.com" {
		t.Errorf("the next operation's rules keep HTTPSOrigin %q", r.HTTPSOrigin)
	}
	if id, _ := c.auth.Passkeys(); id != "seadex.example.com" {
		t.Errorf("the next ceremony's RP ID = %q", id)
	}
	if got := c.auth.Authenticator().Timeouts(); got.Idle != 90*time.Minute || got.Absolute != 10*time.Hour {
		t.Errorf("the next verification's timeouts = %+v", got)
	}
	rules, rp, timeouts := held()
	if rules.HTTPSOrigin != oldRules.HTTPSOrigin || rp != oldRP || rp.ID() != "localhost" || timeouts != oldTimeouts {
		t.Errorf("a running operation's values changed: HTTPSOrigin %q, RP %q, timeouts %+v", rules.HTTPSOrigin, rp.ID(), timeouts)
	}
}
