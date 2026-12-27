//go:build noui

package webui

import (
	"log/slog"
	"testing"
)

func TestNoUIBuildServesNothing(t *testing.T) {
	h, err := Handler(testResponder, slog.New(slog.DiscardHandler))
	if h != nil || err != nil {
		t.Errorf("Handler = %v, %v; want a nil handler, so the app tree mounts nothing at /", h, err)
	}
}
