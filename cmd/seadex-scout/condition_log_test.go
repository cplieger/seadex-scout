package main

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/health/v2/healthtest"
	"github.com/cplieger/go/sqlitestore"
	sqltest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/status"
)

// TestEachToldConditionHasASentence: a code that a library adds does not reach the log without
// one.
func TestEachToldConditionHasASentence(t *testing.T) {
	t.Parallel()
	healthtest.CheckDetail(t, status.Codes(), meaningOf(status.Codes()))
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

// TestAnOutageHasOneCodeFromItsBeginningToItsEnd: whoever pairs the lines of the conditions by
// code and id finds an end for each beginning, and no other word for the same outage in
// between. What SeaDex says before the outage lasts has a line of another name.
func TestAnOutageHasOneCodeFromItsBeginningToItsEnd(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	p.c.tell(t.Context())
	rec := capture.Default(t)
	check := func(status int) {
		t.Helper()
		up.failLists(status, 0, 0)
		p.clock.advance(20 * time.Minute)
		p.run(t.Context(), passes.KindFull)
		p.c.tell(t.Context())
		p.c.tell(t.Context())
	}
	for _, status := range []int{http.StatusInternalServerError, http.StatusInternalServerError, http.StatusInternalServerError, 0, 0} {
		check(status)
	}
	var told []string
	for _, r := range rec.Records() {
		if !strings.HasPrefix(r.Message, "condition.") && !strings.HasPrefix(r.Message, "component.") {
			continue
		}
		line := r.Level.String() + " " + r.Message
		r.Attrs(func(a slog.Attr) bool {
			if slices.Contains([]string{"component", "reason", "code", "id", "condition"}, a.Key) {
				line += " " + a.String()
			}
			return true
		})
		told = append(told, line)
	}
	want := []string{
		"WARN component.health.degraded component=seadex reason=fetch_failed",
		"ERROR condition.state.began code=seadex_catalogue_fetch_failing id=",
		"INFO component.health.recovered component=seadex",
		"INFO condition.state.ended code=seadex_catalogue_fetch_failing id=",
	}
	if !slices.Equal(told, want) {
		t.Errorf("the log says\n%s\nwant\n%s", strings.Join(told, "\n"), strings.Join(want, "\n"))
	}
}

// TestAKeyIsOffSinceOneTime: while the record of a key that is off cannot be read, the
// condition keeps the time at which this process first saw it, and not that of each look.
func TestAKeyIsOffSinceOneTime(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	p.startWithSonarrsKeyOff(t)
	undo := sqltest.FailReads(t, p.armed.db, sqlitestore.ErrDamaged)
	defer undo()
	since := func() time.Time {
		t.Helper()
		wrong, _ := p.c.reads.Wrong(t.Context())
		i := slices.IndexFunc(wrong, func(c health.Condition) bool { return c.Code == "secret_rejected" })
		if i < 0 {
			t.Fatalf("the conditions = %+v, want the key that is off", wrong)
		}
		return wrong[i].Since
	}
	first := since()
	p.clock.advance(time.Hour)
	if again := since(); !again.Equal(first) {
		t.Errorf("the key is off since %v, and an hour later since %v", first, again)
	}
}
