//go:build seadex_scout_e2e

package fakeup_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/passes"
)

func post(t *testing.T, h http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestControlPassRoute(t *testing.T) {
	t.Run("answers only after the pass finished, with its outcome", func(t *testing.T) {
		release := make(chan struct{})
		var got []passes.Kind
		run := func(_ context.Context, kind passes.Kind) (trigger.Result, error) {
			got = append(got, kind)
			<-release
			return trigger.Result{OK: false, Reason: "sonarr unreachable", Duration: 1500 * time.Millisecond}, nil
		}
		h := fakeup.ControlHandler(run, fakeup.NewClock())
		done := make(chan *httptest.ResponseRecorder)
		go func() { done <- post(t, h, fakeup.PassPath, `{"kind":"full"}`) }()
		select {
		case <-done:
			t.Fatal("the route answered before the pass finished")
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		w := <-done
		var out struct {
			Reason     string `json:"reason"`
			DurationMS int64  `json:"duration_ms"`
			OK         bool   `json:"ok"`
		}
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("POST %s = %d, %v", fakeup.PassPath, w.Code, err)
		}
		if out.OK || out.Reason != "sonarr unreachable" || out.DurationMS != 1500 {
			t.Errorf("outcome = %+v", out)
		}
		if len(got) != 1 || got[0] != passes.KindFull {
			t.Errorf("ran %v, want one full check", got)
		}
	})

	t.Run("a refused request is 503 and runs nothing", func(t *testing.T) {
		h := fakeup.ControlHandler(func(context.Context, passes.Kind) (trigger.Result, error) {
			return trigger.Result{}, trigger.ErrFull
		}, fakeup.NewClock())
		if w := post(t, h, fakeup.PassPath, `{"kind":"quick"}`); w.Code != http.StatusServiceUnavailable {
			t.Errorf("POST with a full queue = %d, want 503", w.Code)
		}
	})

	for name, body := range map[string]string{
		"an unknown kind":       `{"kind":"library"}`,
		"no kind":               `{}`,
		"not JSON":              `quick`,
		"data after the object": `{"kind":"quick"} {}`,
	} {
		t.Run(name+" is 400 and runs nothing", func(t *testing.T) {
			var ran atomic.Bool
			h := fakeup.ControlHandler(func(context.Context, passes.Kind) (trigger.Result, error) {
				ran.Store(true)
				return trigger.Result{OK: true}, nil
			}, fakeup.NewClock())
			if w := post(t, h, fakeup.PassPath, body); w.Code != http.StatusBadRequest {
				t.Errorf("POST %s = %d, want 400", body, w.Code)
			}
			if ran.Load() {
				t.Error("a refused body ran a pass")
			}
		})
	}
}

func TestControlClockRoute(t *testing.T) {
	clock := fakeup.NewClock()
	h := fakeup.ControlHandler(func(context.Context, passes.Kind) (trigger.Result, error) {
		return trigger.Result{OK: true}, nil
	}, clock)
	before := clock.Now()

	w := post(t, h, fakeup.ClockPath, `{"advance_ms": 86400000}`)
	var out struct {
		Now time.Time `json:"now"`
	}
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("POST %s = %d, %v", fakeup.ClockPath, w.Code, err)
	}
	if skew := clock.Now().Sub(before); skew < 24*time.Hour || skew > 25*time.Hour {
		t.Errorf("Now moved by %v, want 24h", skew)
	}
	if out.Now.Sub(before) < 24*time.Hour {
		t.Errorf("answered now %v, want at least 24h after %v", out.Now, before)
	}

	for _, body := range []string{`{"advance_ms": 0}`, `{"advance_ms": -5}`, `{}`, `{"advance_ms": "1"}`} {
		if w := post(t, h, fakeup.ClockPath, body); w.Code != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", body, w.Code)
		}
	}
}

func TestControlMethodsAndPaths(t *testing.T) {
	h := fakeup.ControlHandler(func(context.Context, passes.Kind) (trigger.Result, error) {
		return trigger.Result{}, errors.New("unused")
	}, fakeup.NewClock())
	for _, path := range []string{fakeup.PassPath, fakeup.ClockPath} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
			t.Errorf("GET %s = %d Allow %q, want 405 Allow POST", path, w.Code, w.Header().Get("Allow"))
		}
	}
	if w := post(t, h, "/e2e/other", `{}`); w.Code != http.StatusNotFound {
		t.Errorf("POST /e2e/other = %d, want 404", w.Code)
	}
}

func TestClockNowFollowsTheWallClock(t *testing.T) {
	clock := fakeup.NewClock()
	if d := time.Until(clock.Now()); d < -time.Second || d > time.Second {
		t.Errorf("a new clock is %v off the wall clock", d)
	}
}
