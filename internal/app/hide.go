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
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// hide is a line somebody does not want to see, until SeaDex picks other
// releases for its entry.
type hide struct {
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

// Whether is an answer to a question with two of them.
type Whether string

// The two answers.
const (
	Yes Whether = "yes"
	No  Whether = "no"
)

// Values lists both.
func (Whether) Values() []string { return []string{string(Yes), string(No)} }

type lines struct{ Body Lines }

// Lines names lines of the library list.
type Lines struct {
	IDs []string `json:"ids" min:"1" max:"500"`
}

// NothingToHide refuses to hide a line that asks for nothing.
var NothingToHide = api.Code{Name: "nothing_to_hide", Status: http.StatusConflict, About: "This line recommends nothing that is not there already."}

func (a *App) hideCalls() []api.Call {
	return []api.Call{
		{
			Name: "library.hide", Method: http.MethodPost, Path: "/api/library/hide", Needs: libraryHide, Codes: []api.Code{NoTitle, NothingToHide},
			About:  "Hides lines of the library list until SeaDex recommends other releases for them. The feed still offers those releases to Sonarr and Radarr.",
			Handle: api.Do(a.eachLine(hideLine)),
		},
		{
			Name: "library.unhide", Method: http.MethodPost, Path: "/api/library/unhide", Needs: libraryHide, Codes: []api.Code{NoTitle},
			About:  "Shows hidden lines again.",
			Handle: api.Do(a.eachLine(unhideLine)),
		},
	}
}

// eachLine does one thing to many lines in one save.
func (a *App) eachLine(do func(*bolttable.Tx, string) error) func(context.Context, lines) (api.Many[string], error) {
	return func(ctx context.Context, in lines) (done api.Many[string], err error) {
		err = a.db.Update(ctx, func(tx *bolttable.Tx) (err error) {
			done, err = api.Each(ctx, in.Body.IDs, func(_ context.Context, id string) error { return do(tx, id) })
			return err
		})
		return done, err
	}
}

func hideLine(tx *bolttable.Tx, id string) error {
	t, err := lineOf(tx.Read(), id)
	if err != nil || t.Hidden != nil {
		return err
	}
	e, listed, err := entries.Get(tx.Read(), int64(t.AniListID))
	if err != nil {
		return err
	}
	if !listed || t.Verdict == Verdict(audit.VerdictBest) {
		return api.Refuse(NothingToHide, "")
	}
	return hidden.Put(tx, id, &hide{At: time.Now().UTC(), Pick: pickOf(&e)})
}

func unhideLine(tx *bolttable.Tx, id string) error {
	if there, err := hidden.Delete(tx, id); err != nil || there {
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
	h, is, err := hidden.Get(r, id)
	if is {
		t.Hidden = &h.At
	}
	return t, err
}

// endHides shows again what has another pick now, and forgets lines that are
// gone. Only a check that read everything whole may do either.
func (w *world) endHides(tx *bolttable.Tx, rows map[string]Title) error {
	if !w.fresh || rows == nil || len(freshness(w.readings).Missing) > 0 {
		return nil
	}
	picks := make(map[int][]string, len(w.entries))
	for i := range w.entries {
		picks[w.entries[i].AniListID] = pickOf(&w.entries[i])
	}
	var over []string
	err := each(tx.Read(), hidden, func(id string, h *hide) {
		if _, there := rows[id]; !there || !slices.Equal(picks[entryOf(id)], h.Pick) {
			over = append(over, id)
		}
	})
	for _, id := range over {
		if err != nil {
			break
		}
		_, err = hidden.Delete(tx, id)
	}
	return err
}

// entryOf is the AniList number at the end of a line's id.
func entryOf(id string) int {
	n, _ := strconv.Atoi(id[strings.LastIndexByte(id, ':')+1:])
	return n
}
