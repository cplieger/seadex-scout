package main

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/slogx/capture"
)

// TestFeedKeyFileValueNeverLogged: a value set in SEADEX_SCOUT_FEED_KEY_FILE
// by mistake reads as unset, from no source, with one ERROR that never quotes
// it.
func TestFeedKeyFileValueNeverLogged(t *testing.T) {
	const inline = "inline-feed-key-52ab9d"
	t.Setenv("SEADEX_SCOUT_FEED_KEY_FILE", inline)
	rec := capture.Default(t)
	if got := readFeedKey(); got.value != "" || got.source != envx.SecretSourceNone {
		t.Errorf("the feed key = %d bytes from %v, want unset from no source", len(got.value), got.source)
	}
	if n := rec.CountLevel(slog.LevelError, "secret unreadable"); n != 1 {
		t.Errorf("ERROR lines = %d, want 1: %v", n, rec.Messages())
	}
	for _, r := range rec.Records() {
		var text strings.Builder
		text.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool { text.WriteString(" " + a.Value.String()); return true })
		if strings.Contains(text.String(), inline) {
			t.Errorf("the line %q quotes the value set in the _FILE variable", text.String())
		}
	}
}
