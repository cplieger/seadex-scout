package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// closeWithin is how soon an ended credential's stream must end.
const closeWithin = time.Second

// TestAPassMovesWhatItChanged: a session's open line and a key's both hear of
// what a check changed.
func TestAPassMovesWhatItChanged(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, p.up, p.clock.now())
	lines := map[string]*harnessStream{
		"session": p.openStream(t, p.ownerSession(t, time.Now()), "library"), "read key": p.openStream(t, p.ownerKey(t, reading...), "library"),
	}
	p.runExecuted(t, passes.KindFull)
	for name, s := range lines {
		if got := s.resp.Header.Get("Content-Type"); got != "text/event-stream" {
			t.Errorf("%s: Content-Type %q, want text/event-stream", name, got)
		}
		if !s.moves("library", 5*time.Second) {
			t.Errorf("the %s's line did not hear of the check", name)
		}
	}
}

func TestStreamsEndWithTheirSession(t *testing.T) {
	t.Parallel()
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{noSeed: true})
	svc := p.c.reach.people
	authenticator := p.atHomeBrowser().setUp(t, "")

	t.Run("sign-out ends the session's stream", func(t *testing.T) {
		c := p.ownerSession(t, time.Now())
		s := p.openStream(t, c)
		if err := svc.Logout(t.Context(), c.hash); err != nil {
			t.Fatalf("Logout: %v", err)
		}
		if !s.endedWithin(closeWithin) {
			t.Error("the stream outlived its sign-out")
		}
	})
	t.Run("revoking a session ends only its stream", func(t *testing.T) {
		actor, target := p.ownerSession(t, time.Now()), p.ownerSession(t, time.Now())
		kept, ended := p.openStream(t, actor), p.openStream(t, target)
		if err := svc.RevokeSession(t.Context(), p.principal(t, actor), p.principal(t, target).SessionID); err != nil {
			t.Fatalf("RevokeSession: %v", err)
		}
		if !ended.endedWithin(closeWithin) {
			t.Error("the revoked session's stream stayed open")
		}
		if kept.endedWithin(closeWithin) {
			t.Error("the revoking session's stream ended")
		}
	})
	t.Run("signing out the other sessions ends their streams", func(t *testing.T) {
		actor, other := p.ownerSession(t, time.Now()), p.ownerSession(t, time.Now())
		kept, ended := p.openStream(t, actor), p.openStream(t, other)
		if err := svc.RevokeOtherSessions(t.Context(), p.principal(t, actor)); err != nil {
			t.Fatalf("RevokeOtherSessions: %v", err)
		}
		if !ended.endedWithin(closeWithin) {
			t.Error("the other session's stream stayed open")
		}
		if kept.endedWithin(closeWithin) {
			t.Error("the acting session's stream ended")
		}
	})
	t.Run("a sign-in elsewhere keeps the stream", func(t *testing.T) {
		c := p.ownerSession(t, time.Now())
		s := p.openStream(t, c)
		b := p.atHomeBrowser()
		ticket := stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/password", passwordBody(harnessOwner, madeUpPassword, ""))).Pending.Ticket
		stepOf(t, b.ask(t, http.MethodPost, "/api/auth/login/code", `{"ticket":"`+ticket+`","code":"`+totpCode(t, authenticator, 1)+`"}`))
		if s.endedWithin(closeWithin) {
			t.Error("the stream ended on another sign-in")
		}
	})
	t.Run("revoking a key ends its stream and no session's", func(t *testing.T) {
		actor := p.ownerSession(t, time.Now())
		key := p.ownerKey(t, reading...)
		session, keyed := p.openStream(t, actor), p.openStream(t, key)
		if err := svc.RevokeAPIKey(t.Context(), p.principal(t, actor), p.principal(t, key).KeyID); err != nil {
			t.Fatalf("RevokeAPIKey: %v", err)
		}
		if !keyed.endedWithin(closeWithin) {
			t.Error("the revoked key's stream stayed open")
		}
		if session.endedWithin(closeWithin) {
			t.Error("a session's stream ended on a key's revocation")
		}
	})
	t.Run("a key's stream ends at its expiry", func(t *testing.T) {
		s := p.openStream(t, p.storeKey(t, "short", reading, time.Now().Add(closeWithin)))
		if !s.endedWithin(2 * closeWithin) {
			t.Error("the stream outlived its key's expiry")
		}
	})
	// Last: it clears the owner's password and revokes every session.
	t.Run("an out-of-band temporary password ends every session's stream", func(t *testing.T) {
		s := p.openStream(t, p.ownerSession(t, time.Now()))
		if _, err := svc.SetTemporaryPassword(t.Context(), account.OutOfBand("admin"), p.owner(t).ID, account.TemporaryPasswordOptions{}); err != nil {
			t.Fatalf("SetTemporaryPassword: %v", err)
		}
		if !s.endedWithin(closeWithin) {
			t.Error("the stream outlived the temporary password")
		}
	})
}
