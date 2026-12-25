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

var errAway = errors.New("away")

// call sends body to the app as its own commands do.
func (h *house) call(t *testing.T, path string, body, answer any) {
	t.Helper()
	sent, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(sent))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.Commands().ServeHTTP(w, r)
	if err := json.Unmarshal(w.Body.Bytes(), answer); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s, %v", path, w.Code, w.Body, err)
	}
}

func (h *house) markDone(t *testing.T, ids ...string) (done api.Many[string]) {
	t.Helper()
	h.call(t, "/api/library/done", lineIDs{IDs: ids}, &done)
	return done
}

// lineID is the id of the first line of a title.
func (h *house) lineID(t *testing.T, name string) string {
	t.Helper()
	l := h.list(t, 50, "").Items
	i := slices.IndexFunc(l, func(x Title) bool { return x.Name == name })
	if i < 0 {
		t.Fatalf("no line of %s", name)
	}
	return l[i].ID
}

func (h *house) names(t *testing.T, which ...whether) []string {
	t.Helper()
	l, err := h.listTitles(t.Context(), titleQuery{Limit: 50, Done: which})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for i := range l.Items {
		out = append(out, l.Items[i].Name)
		if (l.Items[i].Done != nil) != (l.Items[i].Name == "Show 02") {
			t.Errorf("%s says done since %v", l.Items[i].Name, l.Items[i].Done)
		}
	}
	return out
}

// TestADoneLineComesBackWithANewPick: it survives a check without SeaDex, a restart and
// a check that finds the same pick, and ends when SeaDex recommends another
// release.
func TestADoneLineComesBackWithANewPick(t *testing.T) {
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
	done := h.markDone(t, id, best, "nobody:1:1")
	if done.Done != 1 || len(done.Refused) != 2 || done.Refused[0].Code != nothingToDo.Name || done.Refused[1].Code != NoTitle.Name {
		t.Errorf("done: %+v", done)
	}
	stays := func(when string) {
		t.Helper()
		if all, rest := h.names(t, yes), h.names(t); !slices.Equal(all, []string{"Show 02"}) || slices.Contains(rest, "Show 02") || len(rest) != 3 {
			t.Errorf("%s: done %q, the list %q", when, all, rest)
		}
	}
	stays("at once")
	h.seadex = errAway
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
	if all := h.list(t, 50, ""); len(all.Items) != 4 || all.Counts["done"]["yes"] != 0 {
		t.Errorf("after a new pick: %d lines, %v", len(all.Items), all.Counts)
	}
}
