package accounts_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
)

const chosenPassword = "a different owner passphrase after the reset"

var secure = account.Client{Host: "seadex.example.com", Secure: true}

func passwordLogin(c *composition, t *testing.T, password string) (account.LoginResult, error) {
	in, err := c.auth.Service().PasswordLogin(t.Context(), secure,
		account.Credentials{Username: "owner", Password: access.NewSecret(password)})
	if err != nil || in.Pending == nil || in.Pending.Next != account.NextSecondFactor {
		return in, err
	}
	return c.complete(t, in), nil
}

// authenticates reports whether a request carrying the session token is a
// principal.
func authenticates(c *composition, token access.Secret) bool {
	r := httptest.NewRequest(http.MethodGet, "https://seadex.example.com/api/v1/auth/me", nil)
	r.AddCookie(&http.Cookie{Name: "__Host-ssc_session", Value: token.Reveal()})
	_, err := c.auth.Authenticator().Authenticate(r)
	return err == nil
}

func TestIssueTemporaryPassword(t *testing.T) {
	t.Run("with no account it is ErrNoOwner", func(t *testing.T) {
		c := compose(t, settings.DefaultOf[settings.Security]())
		_, err := c.auth.IssueTemporaryPassword(t.Context(), false)
		if !errors.Is(err, accounts.ErrNoOwner) {
			t.Fatalf("IssueTemporaryPassword = %v, want ErrNoOwner", err)
		}
		if users, err := c.store.ListUsers(t.Context()); err != nil || len(users) != 0 {
			t.Errorf("users after the refusal = %d (%v), want none", len(users), err)
		}
	})

	for _, keepKeys := range []bool{false, true} {
		name := "it ends the sessions and deletes the keys"
		if keepKeys {
			name = "with keepKeys it ends the sessions and keeps the keys"
		}
		t.Run(name, func(t *testing.T) {
			c := compose(t, settings.DefaultOf[settings.Security]())
			owner := c.setUp(t)
			in, err := passwordLogin(c, t, ownerPassword)
			if err != nil {
				t.Fatalf("PasswordLogin: %v", err)
			}
			if _, err := c.auth.Service().CreateAPIKey(t.Context(), account.As(owner), owner.User.ID,
				account.NewKey{Label: "script", Scopes: []string{"read"}}); err != nil {
				t.Fatalf("CreateAPIKey: %v", err)
			}

			issued, err := c.auth.IssueTemporaryPassword(t.Context(), keepKeys)
			if err != nil {
				t.Fatalf("IssueTemporaryPassword: %v", err)
			}
			if issued.Password.IsZero() || issued.ExpiresAt.IsZero() {
				t.Fatalf("issued %+v, want a password and an expiry", issued)
			}
			if authenticates(c, in.SignedIn.Token) {
				t.Error("a session from before the issue still authenticates")
			}
			keys, err := c.store.ListAPIKeys(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{false: 0, true: 1}[keepKeys]; len(keys) != want {
				t.Errorf("%d API keys after the issue, want %d", len(keys), want)
			}

			temp, err := passwordLogin(c, t, issued.Password.Reveal())
			if err != nil || temp.Pending == nil || temp.Pending.Next != account.NextSetCredential {
				t.Fatalf("sign-in with the temporary password = %+v, %v; want a set_credential step", temp.Pending, err)
			}
			set, err := c.auth.Service().SetCredentialPassword(t.Context(), secure, temp.Pending.Ticket, access.NewSecret(chosenPassword))
			if err == nil {
				set = c.complete(t, set)
			}
			if err != nil || set.Pending != nil || set.CredentialSet == nil || !set.SignedIn.Token.IsZero() {
				t.Fatalf("SetCredentialPassword = %+v, %v; want the credential set with no session", set, err)
			}
			if _, err := passwordLogin(c, t, issued.Password.Reveal()); err == nil {
				t.Error("the temporary password signs in a second time")
			}
			if _, err := passwordLogin(c, t, chosenPassword); err != nil {
				t.Errorf("the chosen password does not sign in: %v", err)
			}
			logs := c.logs.String()
			if strings.Contains(logs, issued.Password.Reveal()) || strings.Contains(logs, chosenPassword) {
				t.Error("a password reached the log")
			}
		})
	}
}

func TestIssueSetupToken(t *testing.T) {
	c := composeWith(t, settings.DefaultOf[settings.Security](), composeConfig{debug: true})
	startup := readToken(t, c.setupPath)

	token, err := c.auth.IssueSetupToken(t.Context())
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	if got := readToken(t, c.setupPath); got != token.Reveal() {
		t.Error("the file does not hold the token the command issued")
	}
	eventually(t, "the issue's event line names the admin socket", func() bool {
		line := grepLines(c.logs.String(), "kind=setup_token_issued")
		return strings.Contains(line, "actor=out_of_band:admin-socket")
	})
	if err := setupWith(c, t, startup); err == nil {
		t.Fatal("the token issued at start still set up the owner after the command's")
	}
	if err := setupWith(c, t, token.Reveal()); err != nil {
		t.Fatalf("setup with the command's token: %v", err)
	}
	waitFile(t, c.setupPath, "", true)

	if _, err := c.auth.IssueSetupToken(t.Context()); !errors.Is(err, account.ErrSetupComplete) {
		t.Errorf("IssueSetupToken after setup = %v, want account.ErrSetupComplete", err)
	}
	if _, err := os.Stat(c.setupPath); !os.IsNotExist(err) {
		t.Errorf("the refused command left a setup token file (%v)", err)
	}
	logs := c.logs.String()
	for _, secret := range []string{startup, token.Reveal()} {
		if strings.Contains(logs, secret) {
			t.Error("a setup token reached the log")
		}
	}
}
