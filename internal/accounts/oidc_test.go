package accounts_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/oidc"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// withIdP is the default part with OIDC on against idp, behind publicURL.
func withIdP(idp *accesstest.IdP, publicURL string) settings.Security {
	sec := defaultSecurity()
	sec.PublicURL = publicURL
	sec.OIDC = settings.OIDC{Enabled: true, Issuer: idp.Issuer(), ClientID: idp.ClientID(), Label: "IdP"}
	return sec
}

// idpTransport carries the builder's calls to the test's IdPs, counting
// them, failing them while failing is set, and holding those to the host
// in hold until it is released.
type idpTransport struct {
	next    http.RoundTripper
	reached chan string
	release chan struct{}
	hold    string
	calls   atomic.Int64
	failing atomic.Bool
	// cancelled is set when a held request's context ends first.
	cancelled atomic.Bool
	// failHeld fails a held request once it is released.
	failHeld atomic.Bool
	once     sync.Once
}

func newIDPTransport(idp *accesstest.IdP) *idpTransport {
	return &idpTransport{next: idp.Client().Transport, reached: make(chan string, 64), release: make(chan struct{})}
}

func (tr *idpTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr.calls.Add(1)
	if tr.failing.Load() {
		return nil, errNoNetwork
	}
	if r.URL.Host == tr.hold {
		tr.reached <- r.URL.Host
		select {
		case <-tr.release:
			if tr.failHeld.Load() {
				return nil, errNoNetwork
			}
		case <-r.Context().Done():
			tr.cancelled.Store(true)
			return nil, r.Context().Err()
		}
	}
	return tr.next.RoundTrip(r)
}

func (tr *idpTransport) releaseHeld() { tr.once.Do(func() { close(tr.release) }) }

// eventually fails the test unless cond holds within five seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *composition) provider() *oidc.Provider { return accounts.ProviderOf(c.auth) }

// publish runs part through the parser and publishes it with no client
// secret, as a save's after-commit does.
func (c *composition) publish(t *testing.T, part settings.Security) {
	t.Helper()
	c.publishSecret(t, part, masked.Secret{})
}

// publishSecret is publish with clientSecret as the secret held after the
// save.
func (c *composition) publishSecret(t *testing.T, part settings.Security, clientSecret masked.Secret) {
	t.Helper()
	v, err := settings.Validate(&part)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	s, err := c.auth.PrepareSecurity(t.Context(), v.(*settings.Security), &part, access.Principal{})
	if err != nil {
		t.Fatalf("PrepareSecurity: %v", err)
	}
	c.auth.PublishSecurity(s, clientSecret)
}

// ticker is an injected retry timer: tick reports whether the builder was
// waiting on it within wait.
type ticker chan time.Time

func (tk ticker) arm() <-chan time.Time { return tk }

func (tk ticker) tick(wait time.Duration) bool {
	select {
	case tk <- time.Now():
		return true
	case <-time.After(wait):
		return false
	}
}

func TestOIDCCallbackIsAccessRoute(t *testing.T) {
	for _, d := range accesshttp.Descriptors(accesshttp.DescriptorConfig{Prefix: authmount.Prefix, OIDCPrefix: authmount.OIDCPrefix}) {
		if d.Name == "authOIDCCallback" {
			if d.Path != accounts.OIDCCallback {
				t.Errorf("the callback route is %s, the redirect URL ends in %s", d.Path, accounts.OIDCCallback)
			}
			return
		}
	}
	t.Fatal("access serves no authOIDCCallback")
}

func TestOIDCBuilder(t *testing.T) {
	t.Run("the start builds the stored spec's provider", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
		c := composeWith(t, withIdP(idp, "https://localhost:9118"), composeConfig{oidc: newIDPTransport(idp)})
		eventually(t, "the provider", func() bool { return c.provider() != nil })
		if got := c.provider().Issuer(); got != idp.Issuer() {
			t.Errorf("issuer = %q, want %q", got, idp.Issuer())
		}
		if e := c.auth.OIDCError(); e != "" {
			t.Errorf("OIDCError = %q, want none", e)
		}
	})
	t.Run("a failed discovery is retried on the timer and logged twice", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
		tr := newIDPTransport(idp)
		tr.failing.Store(true)
		retry := make(ticker)
		c := composeWith(t, withIdP(idp, "https://localhost:9118"), composeConfig{debug: true, oidc: tr, opts: accounts.TestOptions{OIDCRetry: retry.arm}})
		eventually(t, "the first failure's WARN", func() bool { return lines(c.logs.String(), "level=WARN") == 1 })
		if !retry.tick(5 * time.Second) {
			t.Fatal("no retry was armed after a failed discovery")
		}
		eventually(t, "the repeat's DEBUG", func() bool {
			return lines(c.logs.String(), "level=DEBUG msg=\"the OIDC provider could not be built") == 1
		})
		if c.provider() != nil || c.auth.OIDCError() != "" {
			t.Errorf("after a failed build: provider %v, OIDCError %q; want neither", c.provider(), c.auth.OIDCError())
		}
		tr.failing.Store(false)
		if !retry.tick(5 * time.Second) {
			t.Fatal("no retry was armed after the second failure")
		}
		eventually(t, "the provider", func() bool { return c.provider() != nil })
		eventually(t, "the success's INFO", func() bool { return lines(c.logs.String(), "OIDC provider is built") == 1 })
		logs := c.logs.String()
		if n := lines(logs, "level=WARN"); n != 1 {
			t.Errorf("%d WARN lines, want the first failure's alone:\n%s", n, logs)
		}
		if retry.tick(50 * time.Millisecond) {
			t.Error("a retry was armed after the build succeeded")
		}
	})
	t.Run("a save during the discovery builds the newer spec", func(t *testing.T) {
		first := accesstest.NewIdP(t, accesstest.IdPOptions{})
		second := accesstest.NewIdP(t, accesstest.IdPOptions{})
		tr := newIDPTransport(first)
		tr.hold = strings.TrimPrefix(first.Issuer(), "http://")
		c := composeWith(t, withIdP(first, "https://localhost:9118"), composeConfig{oidc: tr})
		select {
		case <-tr.reached:
		case <-time.After(5 * time.Second):
			t.Fatal("the first discovery never started")
		}
		c.publish(t, withIdP(second, "https://localhost:9118"))
		tr.releaseHeld()
		eventually(t, "a provider", func() bool { return c.provider() != nil })
		if got := c.provider().Issuer(); got != second.Issuer() {
			t.Errorf("published the provider of %q, want the newer spec's %q", got, second.Issuer())
		}
	})
	t.Run("a discovery that fails after a save replaced its spec is not logged", func(t *testing.T) {
		first := accesstest.NewIdP(t, accesstest.IdPOptions{})
		second := accesstest.NewIdP(t, accesstest.IdPOptions{})
		tr := newIDPTransport(first)
		tr.hold = strings.TrimPrefix(first.Issuer(), "http://")
		tr.failHeld.Store(true)
		c := composeWith(t, withIdP(first, "https://localhost:9118"), composeConfig{oidc: tr})
		select {
		case <-tr.reached:
		case <-time.After(5 * time.Second):
			t.Fatal("the first discovery never started")
		}
		c.publish(t, withIdP(second, "https://localhost:9118"))
		tr.releaseHeld()
		eventually(t, "a provider", func() bool { return c.provider() != nil })
		if got := c.provider().Issuer(); got != second.Issuer() {
			t.Errorf("published the provider of %q, want %q", got, second.Issuer())
		}
		if n := lines(c.logs.String(), "level=WARN"); n != 0 {
			t.Errorf("the replaced spec's failure was logged:\n%s", c.logs)
		}
	})
	t.Run("a save of the spec drops the provider and one of anything else keeps it", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
		sec := withIdP(idp, "https://localhost:9118")
		c := composeWith(t, sec, composeConfig{oidc: newIDPTransport(idp)})
		eventually(t, "the provider", func() bool { return c.provider() != nil })
		built := c.provider()
		timeouts := sec
		timeouts.SessionIdleMinutes = 90
		c.publish(t, timeouts)
		if c.provider() != built {
			t.Error("a save of the timeouts replaced the provider")
		}
		moved := timeouts
		moved.PublicURL = "https://seadex.example.com"
		c.publish(t, moved)
		if p := c.provider(); p == built {
			t.Error("a save of the public URL kept the provider built for the old redirect URL")
		}
		eventually(t, "the rebuilt provider", func() bool { return c.provider() != nil })
	})
	t.Run("a shutdown cancels a discovery in flight", func(t *testing.T) {
		idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
		tr := newIDPTransport(idp)
		tr.hold = strings.TrimPrefix(idp.Issuer(), "http://")
		t.Cleanup(tr.releaseHeld)
		c := composeWith(t, withIdP(idp, "https://localhost:9118"), composeConfig{oidc: tr})
		select {
		case <-tr.reached:
		case <-time.After(5 * time.Second):
			t.Fatal("the discovery never started")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if err := c.auth.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown with a discovery held: %v", err)
		}
		if !tr.cancelled.Load() {
			t.Error("Shutdown returned with the discovery still held")
		}
		if n := lines(c.logs.String(), "level=WARN"); n != 0 {
			t.Errorf("the cancelled discovery was logged as a failure:\n%s", c.logs)
		}
	})
}

// TestOIDCRefusedConfigurationNeverRetried pins that a configuration
// oidc.NewProvider refuses is published as the part's error and never
// rebuilt until a save changes the spec.
func TestOIDCRefusedConfigurationNeverRetried(t *testing.T) {
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
	tr := newIDPTransport(idp)
	retry := make(ticker)
	sec := withIdP(idp, "https://localhost:9118")
	sec.OIDC.ClientID = strings.Repeat("c", 4096)
	c := composeWith(t, sec, composeConfig{oidc: tr, opts: accounts.TestOptions{OIDCRetry: retry.arm}})
	eventually(t, "the refusal", func() bool { return c.auth.OIDCError() != "" })
	received := 0
	for range 10 {
		if retry.tick(20 * time.Millisecond) {
			received++
		}
	}
	if received != 0 {
		t.Errorf("the builder waited on its retry timer %d times after a refusal", received)
	}
	if n := tr.calls.Load(); n != 0 {
		t.Errorf("the IdP saw %d requests, want none", n)
	}
	if c.provider() != nil {
		t.Error("a refused configuration published a provider")
	}
	logs := c.logs.String()
	if n := lines(logs, "level=WARN"); n != 1 || lines(logs, "issuer="+idp.Issuer()) != 1 {
		t.Errorf("want one WARN naming the issuer:\n%s", logs)
	}
	if e := c.auth.OIDCError(); !strings.Contains(e, "invalid configuration") || strings.Contains(e, "\n") {
		t.Errorf("OIDCError = %q, want the refusal's text on one line", e)
	}
	c.publish(t, withIdP(idp, "https://localhost:9118"))
	if e := c.auth.OIDCError(); e != "" {
		t.Errorf("after a save with a normal client id, OIDCError = %q", e)
	}
	eventually(t, "the provider", func() bool { return c.provider() != nil })
}

// TestOIDCLinesNameTheIssuerByOrigin: the refused and failed builds' lines
// name an issuer with a path by its scheme, host and port alone.
func TestOIDCLinesNameTheIssuerByOrigin(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
	u, err := url.Parse(idp.Issuer())
	if err != nil {
		t.Fatal(err)
	}
	origin := u.Scheme + "://" + u.Host
	t.Run("a refused configuration", func(t *testing.T) {
		sec := withIdP(idp, "https://localhost:9118")
		sec.OIDC.Issuer = idp.Issuer() + "/realms/" + token
		sec.OIDC.ClientID = strings.Repeat("c", 4096)
		c := composeWith(t, sec, composeConfig{oidc: newIDPTransport(idp)})
		eventually(t, "the refusal's WARN", func() bool { return lines(c.logs.String(), "refused this configuration") == 1 })
		if logs := c.logs.String(); strings.Contains(logs, token) || !strings.Contains(grepLines(logs, "refused this configuration"), "issuer="+origin+" ") {
			t.Errorf("want the refusal naming the issuer %s and no path:\n%s", origin, logs)
		}
	})
	t.Run("a failed discovery", func(t *testing.T) {
		sec := withIdP(idp, "https://localhost:9118")
		sec.OIDC.Issuer = idp.Issuer() + "/realms/" + token
		c := composeWith(t, sec, composeConfig{oidc: statusTransport(http.StatusServiceUnavailable)})
		eventually(t, "the failure's WARN", func() bool { return lines(c.logs.String(), "could not be built") == 1 })
		if logs := c.logs.String(); strings.Contains(logs, token) || !strings.Contains(grepLines(logs, "could not be built"), "issuer="+origin+" ") {
			t.Errorf("want the failure naming the issuer %s and no path:\n%s", origin, logs)
		}
	})
}

// statusTransport answers every request with its status and an empty body.
type statusTransport int

func (st statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(st), Body: http.NoBody, Header: http.Header{}, Request: r}, nil
}

func TestOIDCDiscoveryStatusLogged(t *testing.T) {
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
	c := composeWith(t, withIdP(idp, "https://localhost:9118"), composeConfig{oidc: statusTransport(http.StatusServiceUnavailable)})
	eventually(t, "the failure's WARN", func() bool { return lines(c.logs.String(), "level=WARN") == 1 })
	if line := grepLines(c.logs.String(), "could not be built"); !strings.Contains(line, "status=503") {
		t.Errorf("the failure's line %q names no status=503", line)
	}
}

// TestOIDCSecretOnlySaveRebuilds: the client secret is part of the
// published OIDC spec, so a save that changes it alone builds a new
// provider.
func TestOIDCSecretOnlySaveRebuilds(t *testing.T) {
	idp := accesstest.NewIdP(t, accesstest.IdPOptions{})
	part := withIdP(idp, "https://localhost:9118")
	c := composeWith(t, part, composeConfig{oidc: newIDPTransport(idp)})
	eventually(t, "the provider", func() bool { return c.provider() != nil })
	first := c.provider()
	c.publishSecret(t, part, masked.NewSecret("rotated-client-secret"))
	eventually(t, "a provider built for the new secret", func() bool {
		p := c.provider()
		return p != nil && p != first
	})
}
