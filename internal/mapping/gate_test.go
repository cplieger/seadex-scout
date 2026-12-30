package mapping

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
)

// noDisables is a callgate.DisableStore that keeps no record.
type noDisables struct{}

func (noDisables) Disables(context.Context, string) ([]callgate.Record, error) { return nil, nil }

func (noDisables) PutDisable(context.Context, string, callgate.Record) error { return nil }

func (noDisables) DeleteDisable(context.Context, string, string) error { return nil }

func (noDisables) Hash(context.Context, masked.Secret) (string, error) { return "fingerprint", nil }

func (noDisables) Verify(context.Context, string, masked.Secret) (bool, error) { return false, nil }

func TestHeldGateRefusesTheRefresh(t *testing.T) {
	g, err := callgate.New(callgate.Config{
		Service: "github", Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler),
		Classify: func(err error) callgate.Answer {
			if se, ok := errors.AsType[*mapread.StatusError](err); ok && se.RateLimited() {
				return callgate.Answer{Kind: callgate.Limited, Status: se.Code, RetryAfter: time.Hour}
			}
			return callgate.Answer{Kind: callgate.OK}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rel := newRelease(t, testTag, nil)
	rel.edit(func(r *release) {
		r.latest = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }
	})
	l := NewLoader(rel.srv.Client(), rel.source(), WithRefresh(time.Hour),
		WithLogger(slog.New(slog.DiscardHandler)), WithBinding(g.Bind(t.Context(), masked.Secret{})))

	if _, err := l.refreshCache(t.Context(), &Cache{}); err == nil {
		t.Fatal("refreshCache on a 429 = nil error")
	}
	if _, err := l.refreshCache(t.Context(), &Cache{}); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("refreshCache while held = %v, want upstream_held", err)
	}
	if got := len(rel.paths()); got != 1 {
		t.Errorf("requests = %d, want 1: a held gate sends nothing", got)
	}
}
