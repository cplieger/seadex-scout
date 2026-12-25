package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cplieger/bolttable/v2/settings"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// messages are the messages people have, the newest first, as kind and values.
func (h *house) messages(t *testing.T) []string {
	t.Helper()
	w := httptest.NewRecorder()
	h.Commands().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/messages", http.NoBody))
	var list struct {
		Items []struct {
			Kind   string          `json:"kind"`
			To     string          `json:"to"`
			Values json.RawMessage `json:"values"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s, %v", w.Code, w.Body, err)
	}
	out := []string{}
	for _, m := range list.Items {
		out = append(out, m.Kind+" "+m.To+" "+string(m.Values))
	}
	return out
}

// TestAMessageSaysWhatIsBetter: one for all lines of a check, none from the
// first check nor for the same picks again, and none for a check that did not
// count.
func TestAMessageSaysWhatIsBetter(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	h.check(t, "")
	if got := h.messages(t); len(got) != 0 {
		t.Errorf("nothing is new, and there is %q", got)
	}
	pick := func(id int, group, page string) seadex.Entry {
		return seadex.Entry{AniListID: id, Torrents: []seadex.Torrent{{
			ReleaseGroup: group, Tracker: "Nyaa", URL: page, IsBest: true, Files: []seadex.File{{Name: "Show - S01E01 [BD 1080p].mkv", Length: 10}},
		}}}
	}
	h.newest = []seadex.Entry{pick(1, "GroupA", "https://nyaa.si/view/11"), pick(2, "GroupC", "https://nyaa.si/view/22"), pick(4, "GroupD", "https://nyaa.si/view/44")}
	h.check(t, "")
	want := []string{`better_release /library?new=yes {"count":2,"names":"Show 02, Show 04"}`}
	if got := h.messages(t); !slices.Equal(got, want) {
		t.Errorf("messages = %q, want %q", got, want)
	}
	h.check(t, "")
	if got := h.messages(t); !slices.Equal(got, want) {
		t.Errorf("after the same again: %q", got)
	}
	// Show 02 was seen. What the next check finds stands beside what was not.
	var seen seenAnswer
	h.call(t, "/api/library/seen", seenLines{IDs: []string{h.lineID(t, "Show 02")}}, &seen)
	h.newest[0] = pick(1, "GroupE", "https://nyaa.si/view/12")
	h.check(t, "")
	want = []string{`better_release /library?new=yes {"count":2,"names":"Show 01, Show 04"}`}
	if got := h.messages(t); !slices.Equal(got, want) {
		t.Errorf("after another: %q, want %q", got, want)
	}
	h.call(t, "/api/library/seen", seenLines{}, &seen)
	if got := h.messages(t); len(got) != 0 {
		t.Errorf("all is seen, and there is %q", got)
	}
}

// TestARefusedKeyIsToldOnce: when it begins, and taken back when it is over.
func TestARefusedKeyIsToldOnce(t *testing.T) {
	h := newHouse(t)
	h.check(t, "")
	h.sonarr.refuse(true)
	h.check(t, missPart)
	h.check(t, missPart)
	if got := h.messages(t); len(got) != 1 || got[0] != `server_refuses /settings/connections {"server":"sonarr"}` {
		t.Errorf("messages = %q", got)
	}
	if _, err := connections.Save(t.Context(), h.db, settings.Save{By: "test"}, Connections{Servers: []LibraryServer{}}); err != nil {
		t.Fatal(err)
	}
	if err := h.follow(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := h.messages(t); len(got) != 0 {
		t.Errorf("the server is gone, and there is %q", got)
	}

	h = newHouse(t)
	h.check(t, "")
	h.sonarr.refuse(true)
	h.check(t, missPart)
	h.sonarr.refuse(false)
	h.check(t, "")
	if got := h.messages(t); len(got) != 0 {
		t.Errorf("the key works again, and there is %q", got)
	}
}
