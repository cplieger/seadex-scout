package again_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/again"
)

// TestRead: a failure that can pass is tried three times with a growing wait, any other
// once, and what a gate refuses ends it with the failure from before.
func TestRead(t *testing.T) {
	away := httpclient.NewStatusError(http.StatusBadGateway, 0)
	wrong := httpclient.NewStatusError(http.StatusUnauthorized, 0)
	limited := httpclient.NewStatusError(http.StatusTooManyRequests, time.Second)
	held := &callgate.RefusedError{Code: errcode.Code("upstream_held")}
	for name, tc := range map[string]struct {
		fails []error
		sends int
		want  error
	}{
		"the first answers":     {nil, 1, nil},
		"the third answers":     {[]error{away, away}, 3, nil},
		"none answers":          {[]error{away, away, away, nil}, 3, away},
		"a refused key":         {[]error{wrong, nil}, 1, wrong},
		"a limit":               {[]error{limited, nil}, 1, limited},
		"the gate holds it":     {[]error{held, nil}, 1, held},
		"the gate holds a next": {[]error{away, held, nil}, 2, away},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var at []time.Time
				got, err := again.Read(t.Context(), nil, "a read", func(context.Context) (string, error) {
					at = append(at, time.Now())
					if n := len(at); n <= len(tc.fails) && tc.fails[n-1] != nil {
						return "", tc.fails[n-1]
					}
					return "it", nil
				})
				if len(at) != tc.sends || !errors.Is(err, tc.want) || (got == "it") != (tc.want == nil) {
					t.Fatalf("sent %d times and answered %q, %v; want %d times and %v", len(at), got, err, tc.sends, tc.want)
				}
				if tc.sends == 3 {
					first, second := at[1].Sub(at[0]), at[2].Sub(at[1])
					if first <= 0 || first > 2*time.Second || second <= 0 || second > 4*time.Second {
						t.Errorf("waited %v and %v, want about one and two seconds", first, second)
					}
				}
			})
		})
	}
	t.Run("nobody waits any more", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		sent := 0
		_, err := again.Read(ctx, nil, "a read", func(context.Context) (int, error) { sent++; cancel(); return 0, away })
		if sent != 1 || !errors.Is(err, context.Canceled) {
			t.Errorf("sent %d times, %v; want once and the caller's end", sent, err)
		}
	})
}
