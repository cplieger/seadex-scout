package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// closeWithin is how soon an ended credential's stream must end.
const closeWithin = time.Second

func TestEventsStreamBelowTheGate(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, p.up, p.clock.now())
	session := p.openStream(t, p.ownerSession(t, time.Now()))
	key := p.openStream(t, p.ownerKey(t, "read"))

	if got := session.resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type %q, want text/event-stream", got)
	}
	rec := p.runExecuted(t, passes.KindFull)
	golden := goldenKeys(t)
	for name, s := range map[string]*harnessStream{"session": session, "read key": key} {
		t.Run(name, func(t *testing.T) {
			c, raw := s.nextChanged(t, 5*time.Second)
			for slices.Contains(c.Kinds, wire.KindSecurityLog) {
				c, raw = s.nextChanged(t, 5*time.Second)
			}
			if c.StoreEpoch != p.c.db.db.Epoch() {
				t.Errorf("store_epoch %q, want the open store's", c.StoreEpoch)
			}
			if c.Rev == 0 || len(c.Kinds) == 0 {
				t.Errorf("frame %s, want a rev and its kinds", raw)
			}
			if !slices.IsSorted(c.Kinds) || len(slices.Compact(slices.Clone(c.Kinds))) != len(c.Kinds) {
				t.Errorf("kinds %v, want sorted and distinct", c.Kinds)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(fields)); !slices.Equal(got, golden) {
				t.Errorf("frame fields %v, want the changed golden's %v", got, golden)
			}
		})
	}
	if rec.ID == 0 {
		t.Error("the pass stored no run")
	}
}

// goldenKeys are the fields of the changed frame's wire golden, which the
// client's events.gen.ts decoder test decodes.
func goldenKeys(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "internal", "wire", "testdata", "changed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(fields))
}

func TestStreamsEndWithTheirSession(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	svc := p.c.auth.Service()
	client := account.Client{Host: "192.0.2.10:9118", Secure: true}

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
	t.Run("a step-up and a sign-in elsewhere keep the stream", func(t *testing.T) {
		c := p.ownerSession(t, time.Now())
		s := p.openStream(t, c)
		if _, err := svc.StepUpCode(t.Context(), client, p.principal(t, c), p.nextCode(t)); err != nil {
			t.Fatalf("StepUpCode: %v", err)
		}
		in, err := svc.PasswordLogin(t.Context(), client, account.Credentials{Username: "owner", Password: access.NewSecret(harnessOwnerPassword)})
		if err != nil || in.Pending == nil {
			t.Fatalf("PasswordLogin = %+v, %v; want the code step", in.Pending, err)
		}
		if _, err := svc.SignInWithCode(t.Context(), client, in.Pending.Ticket, p.nextCode(t)); err != nil {
			t.Fatalf("SignInWithCode: %v", err)
		}
		if s.endedWithin(closeWithin) {
			t.Error("the stream ended on a step-up or another sign-in")
		}
	})
	t.Run("revoking a key ends its stream and no session's", func(t *testing.T) {
		actor := p.ownerSession(t, time.Now())
		key := p.ownerKey(t, "read")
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
		as := p.principal(t, p.ownerSession(t, time.Now()))
		k, err := svc.CreateAPIKey(t.Context(), account.As(as), as.User.ID, account.NewKey{Label: "short", Scopes: []string{"read"}, ExpiresIn: closeWithin})
		if err != nil {
			t.Fatalf("CreateAPIKey: %v", err)
		}
		s := p.openStream(t, credential{key: k.Plaintext})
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
