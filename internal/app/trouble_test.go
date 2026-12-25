package app

import (
	"slices"
	"testing"
)

func (h *house) troubles() []string {
	out := []string{}
	for _, p := range h.open.Open() {
		out = append(out, p.Code)
	}
	return out
}

// TestWhatIsWrongIsSaidUntilItIsRight: from the check that finds it to the
// check that does not, over a restart and with the time it began.
func TestWhatIsWrongIsSaidUntilItIsRight(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	if got := h.troubles(); len(got) != 0 {
		t.Errorf("all is well, and open are %q", got)
	}
	h.seadex = errAway
	h.sonarr.set(4, true)
	h.check(t, missPart)
	want := []string{"library_away", "seadex_away"}
	got := h.troubles()
	if slices.Sort(got); !slices.Equal(got, want) {
		t.Errorf("open = %q, want %q", got, want)
	}
	since := h.open.Open()[0].Since
	h.reopen(t)
	if got := h.open.Open(); len(got) != 2 || !got[0].Since.Equal(since) {
		t.Errorf("after a restart: %+v, want the same since %v", got, since)
	}
	h.seadex = nil
	h.sonarr.set(4, false)
	h.check(t, "")
	if got := h.troubles(); len(got) != 0 {
		t.Errorf("all is well again, and open are %q", got)
	}
}
