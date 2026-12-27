package accounts

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/oidc"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/logattr"
)

// oidcRetryAfter is how long the builder waits before it retries a failed
// discovery, so an IdP that comes up late works without a restart.
const oidcRetryAfter = 30 * time.Second

// oidcCallback is the path of access's OIDC callback route, under which a
// provider's redirect URL lies.
const oidcCallback = authmount.OIDCPrefix + "/callback"

// oidcBuilder builds the provider of the published OIDC spec outside every
// request and transaction, so no caller of Config.OIDC waits on a discovery.
type oidcBuilder struct {
	state  *atomic.Pointer[oidcState]
	log    *slog.Logger
	client *http.Client
	sealer *access.Sealer
	retry  func() <-chan time.Time
	wake   chan struct{}
	stop   context.CancelFunc
	done   chan struct{}
	// failing is the spec whose last build failed, zero while none; only
	// run reads or writes it.
	failing oidcSpec
}

func newOIDCBuilder(state *atomic.Pointer[oidcState], log *slog.Logger, client *http.Client, retry func() <-chan time.Time) *oidcBuilder {
	if retry == nil {
		retry = func() <-chan time.Time { return time.After(oidcRetryAfter) }
	}
	return &oidcBuilder{
		state: state, log: log, client: client, sealer: access.NewEphemeralSealer(),
		retry: retry, wake: make(chan struct{}, 1),
	}
}

func (b *oidcBuilder) start(ctx context.Context) {
	ctx, b.stop = context.WithCancel(context.WithoutCancel(ctx))
	b.done = make(chan struct{})
	b.signal()
	go b.run(ctx)
}

// signal wakes the builder without blocking: a wake already pending makes
// it load the newest state anyway.
func (b *oidcBuilder) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// shutdown cancels a discovery in flight and waits for the builder to stop.
func (b *oidcBuilder) shutdown(ctx context.Context) error {
	if b == nil || b.stop == nil {
		return nil
	}
	b.stop()
	select {
	case <-b.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *oidcBuilder) run(ctx context.Context) {
	defer close(b.done)
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		case <-retry:
		}
		retry = nil
		if b.build(ctx) {
			retry = b.retry()
		}
	}
}

// build publishes a provider, or the refusal, for the spec published now,
// and answers true for a failed discovery the timer retries. A spec that a
// save replaced during the discovery is never published: the newer one is
// built at once.
func (b *oidcBuilder) build(ctx context.Context) (retry bool) {
	for {
		loaded := b.state.Load()
		if loaded.spec == (oidcSpec{}) || loaded.provider != nil || loaded.refused != "" {
			return false
		}
		p, err := oidc.NewProvider(ctx, b.config(loaded))
		if ctx.Err() != nil {
			return false
		}
		// NewProvider answers ErrConfigInvalid or ErrDiscovery, and only a
		// discovery can come out differently on another try.
		if err != nil && !errors.Is(err, oidc.ErrConfigInvalid) {
			if b.state.Load() != loaded {
				continue
			}
			b.failed(&loaded.spec, err)
			return true
		}
		if b.publish(loaded, p, err) {
			return false
		}
	}
}

// publish swaps in the provider p built for loaded's spec, or that spec's
// refusal refused; false means a save replaced loaded first.
func (b *oidcBuilder) publish(loaded *oidcState, p *oidc.Provider, refused error) bool {
	next := &oidcState{spec: loaded.spec, secret: loaded.secret, provider: p}
	if refused != nil {
		next = &oidcState{spec: loaded.spec, secret: loaded.secret, refused: textsafe.SanitizeSingleLine(refused.Error())}
	}
	if !b.state.CompareAndSwap(loaded, next) {
		return false
	}
	switch {
	case refused != nil:
		b.log.Warn("the OIDC provider refused this configuration; correct it in Settings, Security", "issuer", logattr.URL(loaded.spec.issuer), "error", refused)
	case b.failing == loaded.spec:
		b.log.Info("the OIDC provider is built", "issuer", logattr.URL(loaded.spec.issuer))
	}
	b.failing = oidcSpec{}
	return true
}

// failed logs a failed discovery: WARN for a spec's first failure, DEBUG
// for each retry's, so an IdP down for a day writes two lines.
func (b *oidcBuilder) failed(spec *oidcSpec, err error) {
	level := slog.LevelWarn
	if b.failing == *spec {
		level = slog.LevelDebug
	}
	b.failing = *spec
	attrs := []any{"issuer", logattr.URL(spec.issuer), "error", err}
	if de, ok := errors.AsType[*access.OIDCDiscoveryError](err); ok && de.Status != 0 {
		attrs = append(attrs, "status", de.Status)
	}
	b.log.Log(context.Background(), level, "the OIDC provider could not be built; retrying every 30 seconds", attrs...)
}

func (b *oidcBuilder) config(st *oidcState) oidc.Config {
	s := &st.spec
	return oidc.Config{
		HTTPClient: b.client, FlowSealer: b.sealer, ClientSecret: access.NewSecret(st.secret.Reveal()),
		IssuerURL: s.issuer, ClientID: s.clientID, RedirectURL: s.publicURL + oidcCallback,
		Name: s.label, Logger: b.log,
	}
}
