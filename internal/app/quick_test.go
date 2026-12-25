package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestAQuickCheckTellsWhatChanged: it compares only what SeaDex says has
// changed, looks back a little behind what is known, and leaves the rest and
// the library as they were.
func TestAQuickCheckTellsWhatChanged(t *testing.T) {
	h := newHouse(t)
	var asked []time.Time
	var news []seadex.Entry
	var answer error
	h.outside.changed = func(_ context.Context, since time.Time) ([]seadex.Entry, error) {
		asked = append(asked, since)
		return news, answer
	}
	quick := func(want string) {
		t.Helper()
		if got := job.CodeOf(h.quickCheck(t.Context(), new(job.Run))); got != want {
			t.Fatalf("quick check: %q, want %q", got, want)
		}
	}
	known := func() (r Reading) {
		t.Helper()
		if err := h.db.View(t.Context(), func(tx *bolttable.ReadTx) (err error) {
			r, _, err = readings.Get(tx, sourceSeaDex)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return r
	}
	quick("")
	if len(asked) != 0 {
		t.Error("SeaDex was asked before the first full check")
	}
	h.check(t, "")
	whole := known().At
	quick("")
	if len(asked) != 1 || !asked[0].Equal(whole.Add(-quickOverlap)) || !known().Since.After(whole) || !known().At.Equal(whole) {
		t.Errorf("asked from %v, known until %v; the last whole reading is of %v", asked, known().Since, whole)
	}
	h.sonarr.set(0, true) // nobody reads the library
	news = []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{{
		ReleaseGroup: "GroupC", Tracker: "Nyaa", URL: "https://nyaa.si/view/22", IsBest: true, Files: []seadex.File{{Name: "Show 02 - S01E01 [BD 1080p].mkv", Length: 10}},
	}}}}
	quick("")
	if got := h.news(t); !slices.Equal(got, []string{"Show 02"}) || len(h.list(t, 50, "").Items) != 4 {
		t.Errorf("new = %q of %d lines, want Show 02 of 4", got, len(h.list(t, 50, "").Items))
	}
	if !slices.ContainsFunc(h.nyaa(t), func(i servedItem) bool { return i.GUID == "https://nyaa.si/view/22" }) {
		t.Errorf("the feed offers %+v", h.nyaa(t))
	}
	var seen seenAnswer
	h.call(t, "/api/library/seen", seenLines{}, &seen)
	quick("") // the overlap brings the same entry again
	if got := h.news(t); len(got) != 0 {
		t.Errorf("the same change is new again: %q", got)
	}
	before := known().Since
	answer = errAway
	quick(failSeaDex)
	if got := h.troubles(); !slices.Contains(got, troubleSeaDex) {
		t.Errorf("SeaDex is away, and open are %q", got)
	}
	answer = errManyChanges
	quick(missMany)
	if !known().Since.Equal(before) {
		t.Error("what was not read counts as known")
	}
	answer = nil
	quick("")
	if got := h.troubles(); slices.Contains(got, troubleSeaDex) {
		t.Errorf("SeaDex answers again, and open are %q", got)
	}
}
