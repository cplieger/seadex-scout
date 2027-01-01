package healthstate

import (
	"cmp"
	"context"
	"log/slog"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Condition is a component's state as its facts give it at one moment.
// Failure is the arr failure behind it, for an arr component, and Call why the last call
// failed, for another service's.
type Condition struct {
	Since   time.Time
	ID      string
	Arr     string
	Verdict Verdict
	Call    callfail.Failure
	Failure arrwalk.ArrFailure
}

// Tables is the one writer of the health facts.
type Tables struct {
	// redact is the arr text rule every stored failure goes through.
	redact arrwalk.Redact
}

// New returns the health tables, which store every arr failure with its arr
// text through redact.
func New(redact arrwalk.Redact) *Tables { return &Tables{redact: redact} }

// row is one component as stored: since is when its facts first gave the
// state they give, and told with toldAt the trouble a log line has told of.
type row struct {
	facts  facts
	since  time.Time
	toldAt time.Time
	id     string
	told   State
}

const selectRows = "select component, facts, since_at, told, told_at from health "

func scanRow(scan store.Scan) (row, error) {
	var w row
	var facts string
	var since, toldAt store.Millis
	err := scan(&w.id, &facts, &since, &w.told, &toldAt)
	if err != nil {
		return w, err
	}
	w.since, w.toldAt = since.Time(), toldAt.TimeOrZero()
	w.facts, err = decodeFacts(w.id, facts)
	return w, err
}

func load(r *store.ReadTx, id string) (row, bool, error) {
	return store.One(r, scanRow, selectRows+"where component = ?", id)
}

// factsOf reads component id's stored facts, the zero F for none.
func factsOf[F any](r *store.ReadTx, id string) (F, error) {
	f, _, err := store.One(r, store.Body[F], "select facts from health where component = ?", id)
	return f, err
}

// condition is what w's facts give at now.
func (w *row) condition(now time.Time) Condition {
	j := w.facts.judge(now)
	c := Condition{Since: w.since, ID: w.id, Verdict: j.Verdict, Arr: arrOf(w.id), Call: j.call}
	if !j.since.IsZero() {
		c.Since = j.since
	}
	if j.failure != nil {
		c.Failure = *j.failure
	}
	return c
}

// arrOf is the arr component id is about, "" for none.
func arrOf(id string) string {
	if kind, key, err := ParseComponentID(id); err == nil && (kind == KindArr || kind == KindArrWatch) {
		return key
	}
	return ""
}

// Condition is component id's condition at now; found is false while it was
// never observed.
func (*Tables) Condition(r *store.ReadTx, id string, now time.Time) (c Condition, found bool, err error) {
	w, found, err := load(r, id)
	if err != nil || !found {
		return Condition{}, found, err
	}
	return w.condition(now), true, nil
}

// Conditions is every observed component's condition at now, ascending by
// component id.
func (*Tables) Conditions(r *store.ReadTx, now time.Time) ([]Condition, error) {
	return store.All(r, func(scan store.Scan) (Condition, error) {
		w, err := scanRow(scan)
		if err != nil {
			return Condition{}, err
		}
		return w.condition(now), nil
	}, selectRows+"order by component")
}

// observe stores f as component id's facts at now, and tells the log of a
// trouble that starts, worsens or ends with them.
func observe(tx *store.Tx, id string, f facts, now time.Time) error {
	old, had, err := load(tx.Read(), id)
	if err != nil {
		return err
	}
	j := f.judge(now)
	next := row{id: id, facts: f, since: now, told: old.told, toldAt: old.toldAt}
	was := judged{State: Unknown}
	if had {
		if was = old.facts.judge(now); was.Verdict == j.Verdict {
			next.since = old.since
		}
	}
	switch {
	case j.State.rank() > old.told.rank():
		if old.told == "" {
			if next.toldAt = now; !j.since.IsZero() {
				next.toldAt = j.since
			}
		}
		next.told = j.State
		problemLine(tx, old.told == "", id, &j)
	case !j.State.problem():
		old.ended(tx, &was, now)
		next.told, next.toldAt = "", time.Time{}
	}
	n, err := tx.Exec(`insert into health (component, facts, since_at, told, told_at) values (?, ?, ?, ?, ?)
		on conflict (component) do update set facts = excluded.facts, since_at = excluded.since_at, told = excluded.told, told_at = excluded.told_at
		where (facts, since_at, told, told_at) <> (excluded.facts, excluded.since_at, excluded.told, excluded.told_at)`,
		id, store.JSON(f), store.MillisOf(next.since), string(next.told), store.MillisOrZero(next.toldAt))
	// Facts that move with every pass, such as when the map was last good, are
	// no news for an open page.
	if n > 0 && (!had || was.Verdict != j.Verdict || !sameFailure(was.failure, j.failure)) {
		tx.Changed(store.TopicHealth)
	}
	return err
}

func sameFailure(a, b *arrwalk.ArrFailure) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.SameClass(b)
}

// ended tells the log at now that w's trouble, last judged was, is over,
// when a line told of one.
func (w *row) ended(tx *store.Tx, was *judged, now time.Time) {
	if w.told != "" {
		tx.Log().Info("condition.state.ended", append(problemArgs(w.id, was), "duration_ms", now.Sub(w.toldAt).Milliseconds())...)
	}
}

// problemLine queues that a trouble of component id began or became worse: WARN while it is
// Degraded, ERROR while Failing. Its names are those that go/health gives the other conditions.
func problemLine(tx *store.Tx, began bool, id string, j *judged) {
	level := slog.LevelWarn
	if j.State == Failing {
		level = slog.LevelError
	}
	if began {
		tx.Log().Log(context.Background(), level, "condition.state.began", problemArgs(id, j)...)
		return
	}
	tx.Log().Log(context.Background(), level, "condition.state.changed", problemArgs(id, j)...)
}

// problemArgs names a component's trouble by its code, a lasting one also as its condition,
// which a rule over the log of version 2 reads, and an arr failure by its class attributes,
// so an unsupported arr API reads as class arr_unsupported with its reason.
func problemArgs(id string, j *judged) []any {
	args := []any{"component", id}
	if arr := arrOf(id); arr != "" {
		args = append(args, "arr", logattr.Text(arr))
	}
	args = append(args, "code", cmp.Or(string(j.Condition), j.Reason))
	if j.Condition != "" {
		args = append(args, degradation.AttrCondition, j.Condition.Logged())
	}
	if j.failure != nil {
		args = append(args, slog.Group("failure", arrwalk.LogAttrs(*j.failure, true)...))
	}
	return args
}

// Unconfigure removes each component in ids at now, telling the log that a
// trouble it had is over. The settings save that takes a component out of
// the configuration calls it inside its own transaction.
func (*Tables) Unconfigure(tx *store.Tx, ids []string, now time.Time) error {
	for _, id := range ids {
		old, found, err := load(tx.Read(), id)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		was := old.facts.judge(now)
		old.ended(tx, &was, now)
		if _, err := tx.ExecFor([]string{store.TopicHealth}, "delete from health where component = ?", id); err != nil {
			return err
		}
	}
	return nil
}
