package shutdown

import (
	"context"
	"errors"
	"testing"
)

// TestIs pins which errors count as this context's shutdown: its Err or its
// cause, and only once the context is done.
func TestIs(t *testing.T) {
	cause := errors.New("terminated signal received")
	causeCtx, cancelCause := context.WithCancelCause(t.Context())
	cancelCause(cause)
	fault := errors.New("walk failed")

	tests := []struct {
		ctx  context.Context
		err  error
		name string
		want bool
	}{
		{name: "the cause-only form", ctx: causeCtx, err: errors.Join(errors.New("serve"), cause), want: true},
		{name: "context.Canceled", ctx: causeCtx, err: context.Canceled, want: true},
		{name: "a fault during shutdown", ctx: causeCtx, err: fault, want: false},
		{name: "a live context", ctx: t.Context(), err: context.Canceled, want: false},
		{name: "nil", ctx: causeCtx, err: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Is(tt.ctx, tt.err); got != tt.want {
				t.Errorf("Is(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
