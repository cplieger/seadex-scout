package accounts_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// signInClient is a browser on the LAN over HTTPS carrying device.
func signInClient(device access.Secret) account.Client {
	return account.Client{
		Host: "seadex.example.com", Device: device,
		Peer: netip.MustParseAddr("192.0.2.20"), Via: access.ViaDirect, Secure: true,
	}
}

// failOnce is one wrong-password sign-in of the owner from device.
func (c *composition) failOnce(t *testing.T, device access.Secret) {
	t.Helper()
	_, err := c.auth.Service().PasswordLogin(t.Context(), signInClient(device),
		account.Credentials{Username: "owner", Password: access.NewSecret("not the owner's passphrase")})
	if !errors.Is(err, account.ErrInvalidCredentials) {
		t.Fatalf("a wrong password = %v, want ErrInvalidCredentials", err)
	}
}

func (c *composition) failures(t *testing.T) []account.FailureCount {
	t.Helper()
	got, err := accounts.Failures(t.Context(), c.store)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// restart shuts the composition down and composes it again over the same
// store, with the key pair read again under the same key file.
func (c *composition) restart(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
	defer cancel()
	if err := c.auth.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	err := c.st.View(t.Context(), func(r *store.ReadTx) (err error) {
		c.deps.Secrets, _, err = c.tables.Secrets(r, testKeys)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	c.start(t)
}

// TestKeysSurviveARestart: with the same key file, a restart keeps a trusted
// device trusted and a failure count counted; a new store's generation under
// the same key file untrusts the old device cookie.
func TestKeysSurviveARestart(t *testing.T) {
	c := compose(t, defaultSecurity())
	c.setUp(t)
	in, err := c.auth.Service().PasswordLogin(t.Context(), signInClient(access.Secret{}),
		account.Credentials{Username: "owner", Password: access.NewSecret(ownerPassword)})
	if err == nil {
		in = c.complete(t, in)
	}
	if err != nil || in.SignedIn.DeviceCookie.Reveal() == "" {
		t.Fatalf("PasswordLogin = device cookie %t, %v; want one", in.SignedIn.DeviceCookie.Reveal() != "", err)
	}
	device := in.SignedIn.DeviceCookie
	c.failOnce(t, device)
	c.restart(t)
	c.failOnce(t, device)
	got := c.failures(t)
	if len(got) != 1 || !got[0].Trusted || got[0].Count != 2 {
		t.Errorf("after a restart the failure records are %+v, want one trusted record counting 2", got)
	}

	fresh := compose(t, defaultSecurity())
	fresh.setUp(t)
	fresh.failOnce(t, device)
	if got := fresh.failures(t); len(got) != 1 || got[0].Trusted {
		t.Errorf("under a new generation the failure records are %+v, want one untrusted record", got)
	}
}
