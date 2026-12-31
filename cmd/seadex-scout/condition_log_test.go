package main

import (
	"log/slog"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2/healthtest"
	"github.com/cplieger/go/sqlitestore"
)

// TestEachToldConditionHasASentence: a code that a library adds does not reach the log without
// one.
func TestEachToldConditionHasASentence(t *testing.T) {
	t.Parallel()
	healthtest.CheckDetail(t, toldCodes(), meaningOf(toldCodes()))
}

// TestTheLogTellsWhatIsWrongWithTheStore: a file at its limit is one line at its beginning and
// one at its end, however often it is looked at.
func TestTheLogTellsWhatIsWrongWithTheStore(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	db, err := p.c.db.db.Files().Set().DB("seadex-scout")
	if err != nil {
		t.Fatal(err)
	}
	limit := func(bytes int64) {
		if err := db.Limit(t.Context(), bytes); err != nil {
			t.Fatal(err)
		}
	}
	rec := capture.Default(t)
	look := func() {
		t.Helper()
		for range 2 {
			p.c.tell(t.Context())
		}
	}
	limit(1)
	look()
	limit(1 << 40)
	look()
	if n := rec.CountLevel(slog.LevelError, "condition.state.began"); n != 1 || !rec.HasAttr("condition.state.began", "code", sqlitestore.CondFull) {
		t.Errorf("%d lines say that the store is full, want one: %v", n, rec.Messages())
	}
	if n := rec.CountLevel(slog.LevelInfo, "condition.state.ended"); n != 1 {
		t.Errorf("%d lines say that it has room again, want one: %v", n, rec.Messages())
	}
}
