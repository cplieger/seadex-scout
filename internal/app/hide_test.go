package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cplieger/bolttable/v2/settings"
	"github.com/cplieger/go/api"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func (h *house) hide(t *testing.T, ids ...string) (done api.Many[string]) {
	t.Helper()
	body, _ := json.Marshal(lineIDs{IDs: ids})
	r := httptest.NewRequest(http.MethodPost, "/api/library/hide", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.Commands().ServeHTTP(w, r)
	if err := json.Unmarshal(w.Body.Bytes(), &done); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s, %v", w.Code, w.Body, err)
	}
	return done
}

func (h *house) names(t *testing.T, which ...whether) []string {
	t.Helper()
	l, err := h.listTitles(t.Context(), titleQuery{Limit: 50, Hidden: which})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for i := range l.Items {
		out = append(out, l.Items[i].Name)
		if (l.Items[i].Hidden != nil) != (l.Items[i].Name == "Show 02") {
			t.Errorf("%s says hidden since %v", l.Items[i].Name, l.Items[i].Hidden)
		}
	}
	return out
}

// TestAHideEndsWithANewPick: it survives a check without SeaDex, a restart and
// a check that finds the same pick, and ends when SeaDex recommends another
// release.
func TestAHideEndsWithANewPick(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	var id, best string
	for _, x := range h.list(t, 50, "").Items {
		switch x.Name {
		case "Show 02":
			id = x.ID
		case "Show 01":
			best = x.ID
		}
	}
	done := h.hide(t, id, best, "nobody:1:1")
	if done.Done != 1 || len(done.Refused) != 2 || done.Refused[0].Code != nothingToHide.Name || done.Refused[1].Code != NoTitle.Name {
		t.Errorf("hidden: %+v", done)
	}
	stays := func(when string) {
		t.Helper()
		if all, rest := h.names(t, yes), h.names(t); !slices.Equal(all, []string{"Show 02"}) || slices.Contains(rest, "Show 02") || len(rest) != 3 {
			t.Errorf("%s: hidden %q, the list %q", when, all, rest)
		}
	}
	stays("at once")
	h.seadex = errors.New("away")
	h.check(t, missPart)
	stays("without SeaDex")
	h.seadex = nil
	h.reopen(t)
	h.check(t, "")
	stays("after a restart and the same pick")
	leaveOut := func(tags ...string) {
		t.Helper()
		conf, err := connections.Read(t.Context(), h.db)
		if err != nil {
			t.Fatal(err)
		}
		conf.Value.Servers[0].OnlyTags = append([]string{}, tags...)
		if _, err := connections.Save(t.Context(), h.db, settings.Save{By: "test"}, conf.Value); err != nil {
			t.Fatal(err)
		}
		if err := h.follow(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	leaveOut("no such tag")
	h.check(t, missPart)
	leaveOut()
	h.check(t, "")
	stays("after a filter left it out for a while")
	if got := h.names(t, yes, no); len(got) != 4 {
		t.Errorf("both: %q", got)
	}
	h.newest = []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{{
		ReleaseGroup: "GroupC", Tracker: "Nyaa", URL: "https://nyaa.si/view/22", IsBest: true, Files: []seadex.File{{Name: "Show 02 - S01E01 [BD 1080p].mkv", Length: 10}},
	}}}}
	h.check(t, "")
	if all := h.list(t, 50, ""); len(all.Items) != 4 || all.Counts["hidden"]["yes"] != 0 {
		t.Errorf("after a new pick: %d lines, %v", len(all.Items), all.Counts)
	}
}
