package accounts_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/access/totp"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// composition is one composed Auth over a fresh store holding the accounts
// and settings tables.
type composition struct {
	auth      *accounts.Auth
	st        *store.Store
	store     *accounts.Store
	tables    *accounts.Tables
	settings  *settings.Tables
	marks     *bolttable.Table[uint64, markRow]
	logs      *syncBuffer
	deps      accounts.Deps
	cfg       composeConfig
	setupPath string
	// totpKey is the owner's authenticator key complete bound, zero while
	// none; totpStep is the step of its last code spent.
	totpKey  access.Secret
	totpStep int64
}

// composeConfig is what a test changes in the composition.
type composeConfig struct {
	// handler wraps the text handler writing to the composition's logs.
	handler func(slog.Handler) slog.Handler
	opts    accounts.TestOptions
	closers []accounts.Closer
	store   store.Options
	// debug writes DEBUG lines to the logs too.
	debug bool
	// oidc carries the OIDC builder's calls; nil refuses every one, so no
	// test reaches the network.
	oidc http.RoundTripper
	// deps changes the composition's Deps before it starts.
	deps func(*accounts.Deps)
	// unsaved hands Compose the part without storing it, as a part an
	// older build stored arrives.
	unsaved bool
	// seen runs in each run of the seen mark's write, before it writes.
	seen func(userID string)
}

// errNoNetwork is every OIDC call of a composition given no IdP.
var errNoNetwork = errors.New("test: no network")

type refuseTransport struct{}

// testKeys stands in for the key file's Sealer.
var testKeys = sealed.NewEphemeral()

func (refuseTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, errNoNetwork }

type syncBuffer struct {
	b  bytes.Buffer
	mu sync.Mutex
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// compose builds the composition over sec as the stored Security part.
func compose(t *testing.T, sec settings.Security) *composition {
	t.Helper()
	return composeWith(t, sec, composeConfig{})
}

func composeWith(t *testing.T, sec settings.Security, cfg composeConfig) *composition {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := accounts.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := settings.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	marks, err := store.Define[uint64, markRow](s, markTable, bolttable.Uint64Key{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	parts.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
	})
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "accounts.db"), s, cfg.store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := st.Write(t.Context(), accounts.OpSecrets, func(tx *store.Tx) error { return tables.EnsureSecrets(tx, testKeys) }); err != nil {
		t.Fatal(err)
	}
	var keys accounts.Secrets
	if err := st.View(t.Context(), func(r *store.ReadTx) error {
		keys, _, err = tables.Secrets(r, testKeys)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c := &composition{st: st, settings: parts, marks: marks, logs: &syncBuffer{}, cfg: cfg, setupPath: filepath.Join(dir, "run", "setup-token")}
	c.store, c.tables = accounts.New(st, tables, markWriter(marks, cfg.seen)), tables
	if !cfg.unsaved {
		c.savePart(t, &sec)
	}
	level := slog.LevelInfo
	if cfg.debug {
		level = slog.LevelDebug
	}
	var h slog.Handler = slog.NewTextHandler(c.logs, &slog.HandlerOptions{Level: level})
	if cfg.handler != nil {
		h = cfg.handler(h)
	}
	transport := cfg.oidc
	if transport == nil {
		transport = refuseTransport{}
	}
	c.deps = accounts.Deps{
		OIDCClient: &http.Client{Transport: transport, Timeout: 10 * time.Second},
		Store:      c.store, Settings: parts, Errors: recordErrors, Security: sec, Secrets: keys,
		ClientFrom: func(context.Context) (httpserver.ClientResolution, bool) { return httpserver.ClientResolution{}, false },
		Logger:     slog.New(h),
		SignInPath: "/login", Scopes: wirespec.Scopes, Closers: cfg.closers, SetupTokenPath: c.setupPath,
	}
	if cfg.deps != nil {
		cfg.deps(&c.deps)
	}
	c.start(t)
	return c
}

// start composes over the composition's store, shutting the composition
// down at the test's end.
func (c *composition) start(t *testing.T) {
	t.Helper()
	auth, err := accounts.ComposeWith(t.Context(), &c.deps, c.cfg.opts)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	c.auth = auth
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := auth.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})
}

// seenMarks are the committed seen marks.
func (c *composition) seenMarks(t *testing.T) []markRow {
	t.Helper()
	var out []markRow
	err := c.st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return c.marks.Scan(r, bolttable.Range{}, func(_ uint64, m *markRow) (bool, error) {
			out = append(out, *m)
			return true, nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// recordErrors writes a refusal's code as the body, for tests that read the
// composed routes' answers.
func recordErrors(w http.ResponseWriter, _ *http.Request, e access.Error) {
	w.WriteHeader(e.Status)
	_, _ = w.Write([]byte(e.Code))
}

// savePart stores sec as the Security part, over whatever version is stored.
func (c *composition) savePart(t *testing.T, sec *settings.Security) {
	t.Helper()
	err := c.st.Write(t.Context(), settings.OpSave, func(tx *store.Tx) error { return c.applyPart(tx, sec) })
	if err != nil {
		t.Fatalf("save Security: %v", err)
	}
}

func (c *composition) applyPart(tx *store.Tx, sec *settings.Security) error {
	meta, err := c.settings.Meta(tx.Read(), settings.PartSecurity)
	if err != nil {
		return err
	}
	part := *sec
	_, err = c.settings.Apply(tx, &part, meta.Version, time.Now())
	return err
}

const ownerPassword = "a long owner passphrase for tests"

// setUp creates the owner through a setup token, binding an authenticator
// app when the setup asks for a second factor, and returns its signed-in
// principal.
func (c *composition) setUp(t *testing.T) access.Principal {
	t.Helper()
	svc := c.auth.Service()
	token, err := svc.IssueSetupToken(t.Context(), account.OutOfBand("test"), 0)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	in, err := svc.SetupWithPassword(t.Context(), secure,
		account.SetupPassword{Token: token, Username: "owner", Password: access.NewSecret(ownerPassword)})
	if err != nil {
		t.Fatalf("SetupWithPassword: %v", err)
	}
	return c.principal(t, c.complete(t, in).SignedIn.Token)
}

// complete finishes in's second-factor step with the owner's next code, or
// its enrolment by binding a new authenticator app; any other answer comes
// back as it is.
func (c *composition) complete(t *testing.T, in account.LoginResult) account.LoginResult {
	t.Helper()
	if in.Pending == nil {
		return in
	}
	svc := c.auth.Service()
	switch in.Pending.Next {
	case account.NextSecondFactor:
		out, err := svc.SignInWithCode(t.Context(), secure, in.Pending.Ticket, c.nextCode(t))
		if err != nil {
			t.Fatalf("SignInWithCode: %v", err)
		}
		return out
	case account.NextEnrol:
		enrol, err := svc.PendingTOTPBegin(t.Context(), secure, in.Pending.Ticket)
		if err != nil {
			t.Fatalf("PendingTOTPBegin: %v", err)
		}
		c.totpKey, c.totpStep = enrol.Text, totp.Step(time.Now())-totp.Skew
		done, err := svc.PendingTOTPFinish(t.Context(), secure, in.Pending.Ticket, totpCode(t, enrol.Text, c.totpStep))
		if err != nil {
			t.Fatalf("PendingTOTPFinish: %v", err)
		}
		return account.LoginResult{SignedIn: done.SignedIn, CredentialSet: done.CredentialSet}
	default:
	}
	return in
}

// nextCode is the owner's oldest unspent code still in the window. The
// enrolment spends the window's oldest step, so a test has two more codes
// per 30 s; it fails when the window holds none.
func (c *composition) nextCode(t *testing.T) string {
	t.Helper()
	now := totp.Step(time.Now())
	c.totpStep = max(c.totpStep+1, now-totp.Skew)
	if c.totpStep > now+totp.Skew {
		t.Fatal("every authenticator code in the window is spent")
	}
	return totpCode(t, c.totpKey, c.totpStep)
}

// proof is a second-factor proof by nextCode, none when setUp bound no
// authenticator app.
func (c *composition) proof(t *testing.T) account.SecondFactorProof {
	t.Helper()
	if c.totpKey.Reveal() == "" {
		return account.SecondFactorProof{}
	}
	return account.ProofCode(c.nextCode(t))
}

// principal authenticates a request carrying the session token.
func (c *composition) principal(t *testing.T, token access.Secret) access.Principal {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "https://seadex.example.com/api/v1/auth/me", nil)
	r.AddCookie(&http.Cookie{Name: "__Host-ssc_session", Value: token.Reveal()})
	p, err := c.auth.Authenticator().Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	return p
}
