//go:build seadex_scout_e2e

package fakeup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/cplieger/go/scheduler/v3/trigger"
	"github.com/cplieger/seadex-scout/internal/passes"
)

// The e2e binary's control routes, on its own loopback listener.
const (
	// PassPath takes {"kind": "quick"|"full"|"reevaluate"}, runs that pass
	// and answers {"ok", "reason", "duration_ms"} once it finished: 400 for
	// another body, 503 when the queue refused it.
	PassPath = "/e2e/pass"
	// ClockPath takes {"advance_ms": n}, n > 0, moves the server's clock
	// forward by it and answers {"now"}; 400 for another body.
	ClockPath = "/e2e/clock"
)

const maxRouteBytes = 1 << 10

// RunPass runs one pass of kind and returns its outcome once it finished,
// or the queue's refusal.
type RunPass func(ctx context.Context, kind passes.Kind) (trigger.Result, error)

// ControlHandler serves [PassPath] through run and [ClockPath] on clock.
func ControlHandler(run RunPass, clock *Clock) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+PassPath, func(w http.ResponseWriter, r *http.Request) {
		var req passes.Request
		if err := decodeRoute(w, r, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		out, err := run(r.Context(), req.Kind)
		switch {
		case errors.Is(err, trigger.ErrFull), errors.Is(err, trigger.ErrClosed):
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, "", struct {
			Reason     string `json:"reason"`
			DurationMS int64  `json:"duration_ms"`
			OK         bool   `json:"ok"`
		}{out.Reason, out.Duration.Milliseconds(), out.OK})
	})
	mux.HandleFunc("POST "+ClockPath, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			AdvanceMS int64 `json:"advance_ms"`
		}
		err := decodeRoute(w, r, &req)
		if err == nil && req.AdvanceMS <= 0 {
			err = errors.New("advance_ms must be a positive number of milliseconds")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		now := clock.Advance(time.Duration(req.AdvanceMS) * time.Millisecond)
		writeJSON(w, "", struct {
			Now time.Time `json:"now"`
		}{now})
	})
	return mux
}

// decodeRoute decodes the body as exactly one JSON object of v's shape.
func decodeRoute(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRouteBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("body: data after the JSON object")
	}
	return nil
}
