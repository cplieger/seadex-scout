package signin_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accessdb"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/signin"
)

func newDB(t *testing.T) *sqlitestore.DB {
	t.Helper()
	return storetest.DB(t, accessdb.Part(), signin.Part)
}

// open answers the people of db, closed with the test.
func open(t *testing.T, o *signin.Options) (*signin.Service, error) {
	t.Helper()
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	s, err := signin.Open(t.Context(), o)
	if err == nil {
		t.Cleanup(func() { _ = s.Close(context.WithoutCancel(t.Context())) })
	}
	return s, err
}

func TestTheTableAndItsQueries(t *testing.T) {
	storetest.Rules(t, signin.Part)
	storetest.Queries(t, newDB(t), ".")
}

// The second factors of the people are sealed with the key the first start made,
// so a start under another key file lets nobody in and makes no new one.
func TestTheKeyIsMadeOnceAndNeverAnew(t *testing.T) {
	db, file := newDB(t), sealed.NewEphemeral()
	if _, err := open(t, &signin.Options{DB: db, Keys: file}); err != nil {
		t.Fatal(err)
	}
	made, err := signin.SealedKey(t.Context(), db)
	if err != nil || made == "" {
		t.Fatalf("the first start kept the key %q, %v", made, err)
	}
	if _, err := open(t, &signin.Options{DB: db, Keys: file}); err != nil {
		t.Errorf("a second start: %v", err)
	}
	if _, err := open(t, &signin.Options{DB: db, Keys: sealed.NewEphemeral()}); !errors.Is(err, sealed.ErrInvalid) {
		t.Errorf("opened under another key file: %v, want ErrInvalid", err)
	}
	if now, err := signin.SealedKey(t.Context(), db); err != nil || now != made {
		t.Errorf("the key changed, %v", err)
	}
}

const password = "a long enough made-up passphrase"

func setUp(t *testing.T, s *signin.Service, host, peer string) error {
	t.Helper()
	_, err := s.SetupWithPassword(t.Context(), account.Client{
		Host: host, Peer: netip.MustParseAddr(peer), Direct: true, Secure: true,
	}, account.SetupPassword{Username: "alice@home.example", Password: access.NewSecret(password)})
	return err
}

// Who opens the app from the home network at an address in numbers, or on the
// machine itself, sets it up without a code. Everybody else gives one, and so
// does everybody once an empty app has found a backup.
func TestWhoNeedsTheCodeForTheFirstSetup(t *testing.T) {
	found := func(context.Context) bool { return true }
	gateway := func(a netip.Addr) bool { return a == netip.MustParseAddr("192.168.177.1") }
	for name, c := range map[string]struct {
		copy       func(context.Context) bool
		host, peer string
		code       bool
	}{
		"at home":                       {host: "192.0.2.2:9119", peer: "192.168.177.20"},
		"on the machine itself":         {host: "localhost:9119", peer: "127.0.0.1"},
		"at home, by a name":            {host: "scout.home.example:9119", peer: "192.168.177.20", code: true},
		"behind Docker's gateway":       {host: "192.0.2.2:9119", peer: "192.168.177.1", code: true},
		"from outside":                  {host: "192.0.2.2:9119", peer: "203.0.113.7", code: true},
		"at home, with a backup around": {host: "192.0.2.2:9119", peer: "192.168.177.20", copy: found, code: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := open(t, &signin.Options{DB: newDB(t), Keys: sealed.NewEphemeral(), Copy: c.copy, Forwarder: gateway})
			if err != nil {
				t.Fatal(err)
			}
			if err := setUp(t, s, c.host, c.peer); errors.Is(err, account.ErrSetupTokenRequired) != c.code || err != nil && !c.code {
				t.Errorf("a setup without a code: %v, want it refused for the code: %v", err, c.code)
			}
		})
	}
}

// The line about a refused sign-in never says what stood in the name's place: a
// person types a password there by mistake.
func TestTheAuditSaysNoTypedName(t *testing.T) {
	log, rec := capture.New()
	signin.Audit(log)(httptest.NewRequest(http.MethodPost, "/api/auth/login/password", nil),
		access.AuditEvent{Kind: "login.failure", Username: "sentinel-typed-password", IP: "192.0.2.9", Reason: "invalid_credentials"})
	lines := rec.Records()
	if len(lines) != 1 {
		t.Fatalf("%d lines, want one", len(lines))
	}
	var all strings.Builder
	lines[0].Attrs(func(a slog.Attr) bool { all.WriteString(a.String() + " "); return true })
	if got := all.String(); strings.Contains(got, "sentinel") || !strings.Contains(got, "client=192.0.2.9") || !strings.Contains(got, "kind=login.failure") {
		t.Errorf("the line says %q, want the kind and the address and no name", got)
	}
}
