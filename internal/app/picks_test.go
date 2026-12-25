package app

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

func (h *house) news(t *testing.T) []string {
	t.Helper()
	l, err := h.listTitles(t.Context(), titleQuery{Limit: 50, New: []whether{yes}})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for i := range l.Items {
		if l.Items[i].New == nil {
			t.Errorf("%s is listed as new since nothing", l.Items[i].Name)
		}
		out = append(out, l.Items[i].Name)
	}
	return out
}

// TestOnlyANewPickIsNew: neither the first list nor the same one again, nor a
// release that is there already. A new pick stays new over a restart and a
// check without SeaDex, until somebody has seen it.
func TestOnlyANewPickIsNew(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	h.check(t, "")
	if got := h.news(t); len(got) != 0 {
		t.Errorf("nothing changed, and new are %q", got)
	}
	pick := func(id int, group, page string) seadex.Entry {
		return seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{
			ReleaseGroup: group, Tracker: "Nyaa", URL: page, IsBest: true, Files: []seadex.File{{Name: "Show - S01E01 [BD 1080p].mkv", Length: 10}},
		}}}
	}
	// GroupA is what the library has.
	h.newest = []seadex.Entry{pick(1, "GroupA", "https://nyaa.si/view/11"), pick(2, "GroupC", "https://nyaa.si/view/22"), pick(4, "GroupD", "https://nyaa.si/view/44")}
	h.check(t, "")
	want := []string{"Show 02", "Show 04"}
	if got := h.news(t); !slices.Equal(got, want) {
		t.Errorf("new = %q, want %q", got, want)
	}
	h.reopen(t)
	h.seadex = errAway
	h.check(t, missPart)
	h.seadex = nil
	h.check(t, "")
	if got := h.news(t); !slices.Equal(got, want) {
		t.Errorf("after a restart new = %q, want %q", got, want)
	}
	var seen seenAnswer
	h.call(t, "/api/library/seen", seenLines{Until: time.Now().Add(-time.Hour)}, &seen)
	if seen.Seen != 0 {
		t.Errorf("%d seen an hour ago", seen.Seen)
	}
	h.call(t, "/api/library/seen", seenLines{IDs: []string{h.lineID(t, "Show 02")}}, &seen)
	if got := h.news(t); seen.Seen != 1 || !slices.Equal(got, want[1:]) {
		t.Errorf("%d seen, new = %q", seen.Seen, got)
	}
	h.call(t, "/api/library/seen", seenLines{}, &seen)
	if got := h.news(t); seen.Seen != 1 || len(got) != 0 {
		t.Errorf("%d seen, new = %q", seen.Seen, got)
	}
}
