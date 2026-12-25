package app

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// doneMark is a line somebody is done with, until SeaDex picks other releases
// for its entry. It clears the list and nothing else: Sonarr and Radarr still
// find those releases in the feed.
type doneMark struct {
	At   time.Time `json:"at"`
	Pick []string  `json:"pick"`
}

// pickOf is what SeaDex recommends for an entry, whatever the settings leave
// out of it.
func pickOf(e *seadex.Entry) []string {
	pick := []string{}
	for i := range e.Torrents {
		if t := &e.Torrents[i]; t.IsBest {
			pick = append(pick, strings.Join([]string{t.Tracker, t.URL, t.InfoHash}, " "))
		}
	}
	slices.Sort(pick)
	return slices.Compact(pick)
}

// whether is an answer to a question with two of them.
type whether string

// The two answers.
const (
	yes whether = "yes"
	no  whether = "no"
)

// Values lists both.
func (whether) Values() []string { return []string{string(yes), string(no)} }

type lines struct{ Body lineIDs }

// lineIDs names lines of the library list.
type lineIDs struct {
	IDs []string `json:"ids" min:"1" max:"500"`
}

// nothingToDo refuses to be done with a line that asks for nothing.
var nothingToDo = api.Code{Name: "nothing_to_do", Status: http.StatusConflict, About: "This line recommends nothing that is not there already."}

func (a *App) doneCalls() []api.Call {
	return []api.Call{
		{
			Name: "library.done", Method: http.MethodPost, Path: "/api/library/done", Needs: libraryMark, Codes: []api.Code{NoTitle, nothingToDo},
			About:  "Marks lines as done: the list leaves them out, and they are no longer new, until SeaDex recommends other releases for them. The feed does not change: it still offers those releases to Sonarr and Radarr.",
			Handle: api.Do(a.eachLine(closeLine)),
		},
		{
			Name: "library.reopen", Method: http.MethodPost, Path: "/api/library/reopen", Needs: libraryMark, Codes: []api.Code{NoTitle},
			About:  "Puts lines marked as done back into the list.",
			Handle: api.Do(a.eachLine(reopenLine)),
		},
	}
}

// eachLine does one thing to many lines in one save.
func (a *App) eachLine(do func(*bolttable.Tx, string) error) func(context.Context, lines) (api.Many[string], error) {
	return func(ctx context.Context, in lines) (done api.Many[string], err error) {
		err = a.mark(ctx, func(tx *bolttable.Tx) (err error) {
			done, err = api.Each(ctx, in.Body.IDs, func(_ context.Context, id string) error { return do(tx, id) })
			return err
		})
		return done, err
	}
}

func closeLine(tx *bolttable.Tx, id string) error {
	t, err := lineOf(tx.Read(), id)
	if err != nil || t.Done != nil {
		return err
	}
	e, listed, err := entries.Get(tx.Read(), int64(t.AniListID))
	if err != nil {
		return err
	}
	if !listed || !t.asks() {
		return api.Refuse(nothingToDo, "")
	}
	if _, err := newPicks.Delete(tx, id); err != nil {
		return err
	}
	return doneMarks.Put(tx, id, &doneMark{At: time.Now().UTC(), Pick: pickOf(&e)})
}

func reopenLine(tx *bolttable.Tx, id string) error {
	if there, err := doneMarks.Delete(tx, id); err != nil || there {
		return err
	}
	_, err := lineOf(tx.Read(), id)
	return err
}

// lineOf reads one line of the list.
func lineOf(r *bolttable.ReadTx, id string) (Title, error) {
	t, there, err := titles.Get(r, id)
	if err != nil {
		return t, err
	}
	if !there {
		return t, api.Refuse(NoTitle, "")
	}
	d, is, err := doneMarks.Get(r, id)
	if is {
		t.Done = &d.At
	}
	if err != nil {
		return t, err
	}
	n, is, err := newPicks.Get(r, id)
	if is {
		t.New = &n.At
	}
	return t, err
}

// reopen puts back what has another pick now. A line that is not in the list
// for a while, left out by a filter, stays done for when it returns.
func (w *world) reopen(tx *bolttable.Tx) error {
	if !w.fresh {
		return nil // SeaDex was not read whole
	}
	picks := make(map[int][]string, len(w.entries))
	for i := range w.entries {
		picks[w.entries[i].AniListID] = pickOf(&w.entries[i])
	}
	var over []string
	err := each(tx.Read(), doneMarks, func(id string, d *doneMark) {
		if !slices.Equal(picks[entryOf(id)], d.Pick) {
			over = append(over, id)
		}
	})
	for _, id := range over {
		if err != nil {
			break
		}
		_, err = doneMarks.Delete(tx, id)
	}
	return err
}

// entryOf is the AniList number at the end of a line's id.
func entryOf(id string) int {
	n, _ := strconv.Atoi(id[strings.LastIndexByte(id, ':')+1:])
	return n
}
