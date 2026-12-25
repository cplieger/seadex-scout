package app

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// newPick is a line for which SeaDex recommends other releases than before,
// until somebody has seen it.
type newPick struct {
	At time.Time `json:"at"`
}

type seenAsk struct{ Body seenLines }

// seenLines names lines somebody has seen.
type seenLines struct {
	// Without them all lines count as seen.
	IDs []string `json:"ids,omitempty" max:"500"`
	// Only what was new by then, such as when the list was read. Without it
	// all of it.
	Until time.Time `json:"until,omitzero"`
}

// seenAnswer says how many lines are no longer new.
type seenAnswer struct {
	Seen int `json:"seen"`
}

func (a *App) pickCalls() []api.Call {
	return []api.Call{{
		Name: "library.seen", Method: http.MethodPost, Path: "/api/library/seen", Needs: libraryMark,
		About: "Marks lines as seen: they are no longer new. The list itself stays as it is.",
		Handle: api.Do(func(ctx context.Context, in seenAsk) (seenAnswer, error) {
			n := 0
			err := a.mark(ctx, func(tx *bolttable.Tx) error {
				return drop(tx, newPicks, func(id string, p *newPick) bool {
					seen := (len(in.Body.IDs) == 0 || slices.Contains(in.Body.IDs, id)) && (in.Body.Until.IsZero() || !p.At.After(in.Body.Until))
					if seen {
						n++
					}
					return seen
				})
			})
			return seenAnswer{Seen: n}, err
		}),
	}}
}

// mark saves what somebody says about lines, and brings the messages and the
// numbers about new ones in line with it.
func (a *App) mark(ctx context.Context, do func(*bolttable.Tx) error) error {
	if err := a.db.Update(ctx, func(tx *bolttable.Tx) error {
		if err := do(tx); err != nil {
			return err
		}
		return a.untell(tx)
	}); err != nil {
		return err
	}
	p, err := a.policy(ctx)
	if err != nil {
		return err
	}
	return a.tellState(ctx, p.conn.Servers)
}

// drop deletes the rows of t that over names.
func drop[V any](tx *bolttable.Tx, t *bolttable.Table[string, V], over func(string, *V) bool) error {
	var gone []string
	if err := each(tx.Read(), t, func(id string, v *V) {
		if over(id, v) {
			gone = append(gone, id)
		}
	}); err != nil {
		return err
	}
	for _, id := range gone {
		if _, err := t.Delete(tx, id); err != nil {
			return err
		}
	}
	return nil
}

// notePicks compares the list of SeaDex just read with the stored one, before
// it takes its place: a line whose entry has other recommended releases now is
// new, unless they are there already. The first list ever, and the first after
// a restore, has nothing before it, so nothing is new.
func (w *world) notePicks(tx *bolttable.Tx, rows map[string]Title) error {
	before := map[int][]string{}
	if err := each(tx.Read(), entries, func(id int64, e *seadex.Entry) { before[int(id)] = pickOf(e) }); err != nil || len(before) == 0 {
		return err
	}
	changed := map[int]bool{}
	for i := range w.entries {
		e := &w.entries[i]
		if pick := pickOf(e); len(pick) > 0 && !slices.Equal(pick, before[e.AniListID]) {
			changed[e.AniListID] = true
		}
	}
	at := newPick{At: time.Now().UTC()}
	for id, t := range rows {
		if changed[t.AniListID] && t.asks() {
			if err := newPicks.Put(tx, id, &at); err != nil {
				return err
			}
			w.newLines = append(w.newLines, t)
		}
	}
	return drop(tx, newPicks, func(id string, _ *newPick) bool {
		t, there := rows[id]
		return there && !t.asks()
	})
}

// asks reports whether SeaDex recommends something for t that is not there.
func (t *Title) asks() bool {
	return t.Verdict != haveBest && t.Verdict != notOnSeaDex
}
