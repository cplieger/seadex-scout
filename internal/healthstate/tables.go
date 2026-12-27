package healthstate

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Condition is a component's stored condition. Failure is the arr failure
// that set the state or last changed its class, for an arr component.
type Condition struct {
	Since   time.Time
	ID      string
	Arr     string
	Verdict Verdict
	Failure arrwalk.ArrFailure
}

// Episode is one problem episode. Ended is zero while it is open.
type Episode struct {
	Started   time.Time
	Ended     time.Time
	Component string
	Arr       string
	Reason    string
	Condition degradation.Condition
	Worst     State
	Failure   arrwalk.ArrFailure
	ID        uint64
	Seq       uint64
}

// Tables are the health namespace's tables, defined by Declare.
type Tables struct {
	conditions   *bolttable.Table[[]byte, conditionRow]
	observations *bolttable.Table[[]byte, observationRow]
	problems     *bolttable.Table[uint64, problemRow]
	byOpen       *bolttable.Index[uint64, problemRow]
	byEnded      *bolttable.Index[uint64, problemRow]
	byComponent  *bolttable.Index[uint64, problemRow]
	bySeq        *bolttable.Index[uint64, problemRow]

	secondFactorOff SecondFactorSwitch
	// redact is the arr text rule every stored failure goes through.
	redact arrwalk.Redact
}

// Declare defines the health tables on s. The credentials component reads
// the second-factor switch through secondFactorOff, and every arr failure
// is stored with its arr text through redact.
func Declare(s *store.Schema, secondFactorOff SecondFactorSwitch, redact arrwalk.Redact) (*Tables, error) {
	if secondFactorOff == nil {
		return nil, errors.New("healthstate: nil second-factor switch")
	}
	if redact == nil {
		return nil, errors.New("healthstate: nil arr text rule")
	}
	t := &Tables{secondFactorOff: secondFactorOff, redact: redact}
	var err error
	if t.conditions, err = store.Define[[]byte, conditionRow](s, store.Conditions, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.observations, err = store.Define[[]byte, observationRow](s, store.Observations, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.problems, err = store.Define[uint64, problemRow](s, store.Problems, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.byOpen, err = bolttable.DefineIndex(t.problems, "problems.by_open", bolttable.IndexOptions{Unique: true, Version: 1}, openEntries); err != nil {
		return nil, err
	}
	if t.byEnded, err = bolttable.DefineIndex(t.problems, "problems.by_ended", bolttable.IndexOptions{Version: 1}, endedEntries); err != nil {
		return nil, err
	}
	if t.byComponent, err = bolttable.DefineIndex(t.problems, "problems.by_component", bolttable.IndexOptions{Version: 1}, componentEntries); err != nil {
		return nil, err
	}
	if t.bySeq, err = bolttable.DefineIndex(t.problems, "problems.by_seq", bolttable.IndexOptions{Unique: true, Version: 1}, seqEntries); err != nil {
		return nil, err
	}
	return t, nil
}

func openEntries(_ uint64, v *problemRow) []bolttable.Entry {
	if v.Ended != 0 {
		return nil
	}
	return []bolttable.Entry{{Key: []byte(v.Component)}}
}

func endedEntries(_ uint64, v *problemRow) []bolttable.Entry {
	if v.Ended == 0 {
		return nil
	}
	return []bolttable.Entry{{Key: be64(uint64(v.Ended))}} //nolint:gosec // a stored time is after the epoch
}

func componentEntries(_ uint64, v *problemRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: append(componentPrefix(v.Component), be64(uint64(v.Started))...)}} //nolint:gosec // as above
}

func seqEntries(id uint64, v *problemRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: store.SeqKey(store.SeqPos{Seq: v.Seq, ID: id})}}
}

// errMissingEpisode is a by_seq entry naming no health.problems row. Its
// text carries bolttable's ": table <name>," shape, which store.View reads
// to mark health.problems corrupt (store corruptTable).
var errMissingEpisode = fmt.Errorf("%w: table %s.%s, an index entry names no row", bolttable.ErrCorrupt, store.Problems.Namespace.Name, store.Problems.Name)

// BySeq calls fn for each problem episode in rg, a store.SeqRange, in its
// order, until fn returns false. An index entry whose row is gone fails
// the scan with bolttable.ErrCorrupt naming health.problems.
func (t *Tables) BySeq(r *bolttable.ReadTx, rg *bolttable.Range, fn func(*Episode) (bool, error)) error {
	return t.bySeq.Scan(r, *rg, func(_ []byte, epID uint64, _ []byte) (bool, error) {
		e, found, err := t.Episode(r, epID)
		if err != nil {
			return false, err
		}
		if !found {
			return false, errMissingEpisode
		}
		return fn(&e)
	})
}

// componentPrefix is a by_component key's component part, length-prefixed
// so one id's scan never meets a longer id it prefixes.
func componentPrefix(id string) []byte {
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(id))), id...) //nolint:gosec // ids are short
}

func be64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

// ObserveScout writes the scout component from f at f.Now.
func (t *Tables) ObserveScout(tx *store.Tx, f *ScoutFacts) (Verdict, error) {
	v := Scout(*f)
	obs := observationRow{Scout: scoutObs{LastRun: f.LastRun, LastCompletedFull: millisOrZero(f.LastCompletedFull)}}
	return v, t.observe(tx, ComponentID(KindScout, ""), "", v, nil, &obs, f.Now)
}

// ObserveArr writes arr's walk component from f at now; failure is the
// failed walk's class, nil when the walk did not fail.
func (t *Tables) ObserveArr(tx *store.Tx, arr string, f ArrFacts, failure *arrwalk.ArrFailure, now time.Time) (Verdict, error) {
	v := Arr(f)
	obs := observationRow{Arr: arrObsOf(&f, t.redact), Read: arrRead(&f)}
	return v, t.observe(tx, ComponentID(KindArr, arr), arr, v, failure, &obs, now)
}

// ObserveSeaDex writes SeaDex's component from f at now.
func (t *Tables) ObserveSeaDex(tx *store.Tx, f SeaDexFacts, now time.Time) (Verdict, error) {
	v := SeaDex(f)
	obs := observationRow{SeaDex: seadexObs{
		CatalogueFailures: f.CatalogueFailures, LastFailed: f.LastFailed,
		Unreachable: f.Unreachable, UnreachableEscalated: f.UnreachableEscalated,
		Oversize: f.Oversize, OversizeEscalated: f.OversizeEscalated,
	}, Read: seadexRead(&f)}
	return v, t.observe(tx, ComponentID(KindSeaDex, ""), "", v, nil, &obs, now)
}

// ObserveAniList writes AniList's component from f at now.
func (t *Tables) ObserveAniList(tx *store.Tx, f AniListFacts, now time.Time) (Verdict, error) {
	v := AniList(f)
	obs := observationRow{AniList: anilistObs{DegradedStreak: f.DegradedStreak, PassDegraded: f.PassDegraded, PenaltyActive: f.PenaltyActive}, Read: readWhole}
	if f.PassDegraded {
		obs.Read = readObs{State: measure.ReadPartial, Reason: reasonLookupsIncomplete}
	}
	return v, t.observe(tx, ComponentID(KindAniList, ""), "", v, nil, &obs, now)
}

// ObserveMapping writes the mapping component from facts at now, which is the
// rule's Now. The stored read's time is the last good check a restarted
// process knows, so LastGood is the later of the two, and the open problem
// episode's start is the rule's RunStart, which survives a restart and the
// Degraded-to-Failing step.
func (t *Tables) ObserveMapping(tx *store.Tx, facts *MappingFacts, now time.Time) (Verdict, error) {
	f := *facts
	id := ComponentID(KindMapping, "")
	old, found, err := t.observations.Get(tx.Read(), []byte(id))
	if err != nil {
		return Verdict{}, err
	}
	if at := timeOrZero(old.Read.AsOf); found && at.After(f.LastGood) {
		f.LastGood = at
	}
	ep, open, err := t.OpenEpisode(tx.Read(), id)
	if err != nil {
		return Verdict{}, err
	}
	f.RunStart = time.Time{}
	if open {
		f.RunStart = ep.Started
	}
	f.Now = now
	v := Mapping(f)
	obs := observationRow{Mapping: mappingObs{Refused: f.Refused}, Read: readWhole}
	if f.Refused {
		obs.Read = readObs{State: measure.ReadBlind, Reason: reasonMappingStale}
	}
	return v, t.observe(tx, id, "", v, nil, &obs, now)
}

// ObserveIndexer writes the indexer listener's component from f at f.Now.
// Each expected caller's stored first, OK and last reads count beside the
// reads f gives, and a pair f no longer gives keeps its stored newest read,
// so the states hold once the request records are pruned. Only callers and
// pairs of a class in classes, those an enabled arr reads, are judged or
// kept; a forgotten pair's reads no longer count for it, and an unconfigured
// indexer keeps none. This and the forget functions write the stored reads.
func (t *Tables) ObserveIndexer(tx *store.Tx, f *IndexerFacts, classes []string) (Verdict, error) {
	key := []byte(ComponentID(KindIndexer, ""))
	old, _, err := t.observations.Get(tx.Read(), key)
	if err != nil {
		return Verdict{}, err
	}
	facts := *f
	facts.Callers, facts.Pairs = nil, nil
	var obs observationRow
	if f.Configured {
		for i := range f.Callers {
			c := f.Callers[i]
			if !slices.Contains(classes, c.Pair.Class) {
				continue
			}
			c.Reads = append(slices.Clone(c.Reads), old.Indexer.kept(c.Arr, c.RecordedAt)...)
			facts.Callers = append(facts.Callers, c)
			obs.Indexer.Callers = append(obs.Indexer.Callers, callerObsOf(&c, f.Now))
		}
		facts.Pairs, obs.Indexer.Forgotten = old.Indexer.counted(f.Pairs, classes)
	}
	for _, p := range facts.Pairs {
		obs.Indexer.Pairs = append(obs.Indexer.Pairs, pairObs{
			Class: p.ID.Class, State: readGap(p, f.Now), KeyID: p.ID.KeyID, EnvKey: p.ID.EnvKey,
			LastRead: store.MillisOf(p.Reads[len(p.Reads)-1]),
		})
	}
	obs.Canonicalize()
	v := Indexer(facts)
	return v, t.observe(tx, string(key), "", v, nil, &obs, f.Now)
}

// counted returns the pairs the read gap judges: each pair of pairs, then
// each stored pair pairs does not name as its stored newest read, of a
// class in classes and with the reads a forget hid dropped. It also returns
// the forgets that still hide a read of pairs.
func (o *indexerObs) counted(pairs []ReadPair, classes []string) ([]ReadPair, []forgotObs) {
	var out []ReadPair
	add := func(id PairID, reads []time.Time) {
		if reads = o.unforgotten(id, reads); len(reads) > 0 && slices.Contains(classes, id.Class) {
			out = append(out, ReadPair{ID: id, Reads: reads})
		}
	}
	for _, p := range pairs {
		add(p.ID, p.Reads)
	}
	for i := range o.Pairs {
		id := o.Pairs[i].id()
		if !slices.ContainsFunc(pairs, func(p ReadPair) bool { return p.ID == id }) {
			add(id, []time.Time{o.Pairs[i].LastRead.Time()})
		}
	}
	var hiding []forgotObs
	for _, g := range o.Forgotten {
		i := slices.IndexFunc(pairs, func(p ReadPair) bool { return p.ID == g.id() })
		if i >= 0 && len(pairs[i].Reads) > 0 && !pairs[i].Reads[0].After(g.At.Time()) {
			hiding = append(hiding, g)
		}
	}
	return out, hiding
}

// unforgotten is reads, oldest first, without those at or before id's
// forget.
func (o *indexerObs) unforgotten(id PairID, reads []time.Time) []time.Time {
	i := slices.IndexFunc(o.Forgotten, func(g forgotObs) bool { return g.id() == id })
	if i < 0 {
		return reads
	}
	at := o.Forgotten[i].At.Time()
	for len(reads) > 0 && !reads[0].After(at) {
		reads = reads[1:]
	}
	return reads
}

// kept returns the reads stored for the caller of arr recorded at
// recordedAt.
func (o *indexerObs) kept(arr string, recordedAt time.Time) []time.Time {
	var out []time.Time
	for _, c := range o.Callers {
		if c.Arr != arr || c.RecordedAt != store.MillisOf(recordedAt) {
			continue
		}
		for _, m := range []store.Millis{c.FirstRead, c.OKRead, c.LastRead} {
			if m != 0 {
				out = append(out, m.Time())
			}
		}
	}
	return out
}

func callerObsOf(c *CallerFacts, now time.Time) callerObs {
	reads := callerReads(c)
	o := callerObs{
		Arr: c.Arr, Class: c.Pair.Class, State: callerState(c, reads, now), KeyID: c.Pair.KeyID,
		RecordedAt: store.MillisOf(c.RecordedAt), EnvKey: c.Pair.EnvKey,
	}
	if len(reads) == 0 {
		return o
	}
	o.FirstRead, o.LastRead = store.MillisOf(reads[0]), store.MillisOf(reads[len(reads)-1])
	if o.State != CallerOK {
		return o
	}
	for _, r := range reads {
		if r.Sub(reads[0]) >= secondReadAfter {
			o.OKRead = store.MillisOf(r)
			break
		}
	}
	return o
}

// observe stores v as component id's state at now. The condition is
// rewritten when the verdict changes (since moves to now), or while it
// stands when the failure's class changes (since stays); the problem episode
// opens, worsens or ends in the same transaction. obs replaces the
// observation row only when a fact other than its two times differs (arch
// 3.3), so the times are those of the write that last changed a fact.
func (t *Tables) observe(tx *store.Tx, id, arr string, v Verdict, failure *arrwalk.ArrFailure, obs *observationRow, now time.Time) error {
	r := tx.Read()
	key := []byte(id)
	var fail failureRow
	if v.State.Problem() && failure != nil {
		fail = failureRowOf(failure, t.redact)
	}
	cur, found, err := t.conditions.Get(r, key)
	if err != nil {
		return err
	}
	next := conditionRow{
		State: v.State, Reason: v.Reason, Condition: string(v.Condition),
		Arr: arr, Failure: fail, Since: store.MillisOf(now),
	}
	switch {
	case !found || cur.State != next.State || cur.Reason != next.Reason || cur.Condition != next.Condition:
		err = t.conditions.Put(tx.Tx, key, &next)
	case cur.Failure.class() != fail.class():
		next.Since = cur.Since
		err = t.conditions.Put(tx.Tx, key, &next)
	}
	if err != nil {
		return err
	}
	if epErr := t.episode(tx, id, arr, v, &fail, now); epErr != nil {
		return epErr
	}
	old, found, err := t.observations.Get(r, key)
	if err != nil {
		return err
	}
	if !obs.stamp(&old, found, v, store.MillisOf(now)) {
		return nil
	}
	return t.observations.Put(tx.Tx, key, obs)
}

// stamp sets o's read and times as stored over old at now and reports
// whether o must be written: only a changed fact moves ChangedAt and OKAt.
func (o *observationRow) stamp(old *observationRow, found bool, v Verdict, now store.Millis) bool {
	o.Read = o.Read.next(old.Read, now)
	if found && old.sameFacts(o) {
		o.ChangedAt, o.OKAt = old.ChangedAt, old.OKAt
		return old.Read != o.Read
	}
	o.ChangedAt, o.OKAt = now, old.OKAt
	if v.State == OK {
		o.OKAt = now
	}
	return true
}

// episode opens component id's problem episode when v is a problem and none
// is open, worsens the open one when v is worse than its worst, and ends it
// when v is no problem. Each write stamps the transaction's seq; nothing
// else changes an episode.
func (t *Tables) episode(tx *store.Tx, id, arr string, v Verdict, fail *failureRow, now time.Time) error {
	r := tx.Read()
	epID, _, open, err := t.byOpen.Lookup(r, []byte(id))
	if err != nil {
		return err
	}
	var row problemRow
	msg := "problem started"
	switch {
	case !open && !v.State.Problem():
		return nil
	case !open:
		if epID, err = t.problems.NextID(tx.Tx); err != nil {
			return err
		}
		row = problemRow{
			Component: id, Arr: arr, Reason: v.Reason, Condition: string(v.Condition),
			Worst: v.State, Failure: *fail, Started: store.MillisOf(now),
		}
	default:
		var found bool
		if row, found, err = t.problems.Get(r, epID); err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("healthstate: open episode %d of %s has no row", epID, id)
		}
		switch {
		case !v.State.Problem():
			row.Ended, msg = store.MillisOf(now), "problem ended"
		case v.State.rank() > row.Worst.rank():
			row.Worst, row.Reason, row.Condition, row.Failure = v.State, v.Reason, string(v.Condition), *fail
			msg = "problem worsened"
		default:
			return nil
		}
	}
	if row.Seq, err = tx.Seq(); err != nil {
		return err
	}
	row.Failure = row.Failure.redacted(t.redact)
	if err := t.problems.Put(tx.Tx, epID, &row); err != nil {
		return err
	}
	problemLine(tx, msg, &row)
	return nil
}

// problemLine queues msg about episode row: WARN while it is Degraded,
// ERROR while Failing, INFO once it ended, with how long it lasted. The
// episode names its lasting condition by the problem_active label's code,
// any other reason as its fault, and an arr failure by its class
// attributes, so an unsupported arr API reads as class
// arr_unsupported with its reason.
func problemLine(tx *store.Tx, msg string, row *problemRow) {
	level := slog.LevelInfo
	switch {
	case row.Ended != 0:
	case row.Worst == Failing:
		level = slog.LevelError
	default:
		level = slog.LevelWarn
	}
	args := []any{"component", row.Component}
	if row.Arr != "" {
		args = append(args, "arr", logattr.Text(row.Arr))
	}
	if row.Condition != "" {
		args = append(args, degradation.AttrCondition, row.Condition)
	} else {
		args = append(args, "fault", row.Reason)
	}
	if row.Failure.Code != "" {
		args = append(args, slog.Group("failure", arrwalk.LogAttrs(row.Failure.failure(), true)...))
	}
	if row.Ended != 0 {
		args = append(args, "duration_ms", int64(row.Ended-row.Started))
	}
	tx.Line(level, msg, args...)
}

func millisOrZero(t time.Time) store.Millis {
	if t.IsZero() {
		return 0
	}
	return store.MillisOf(t)
}

func timeOrZero(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}

// Condition reads component id's condition.
func (t *Tables) Condition(r *bolttable.ReadTx, id string) (c Condition, found bool, err error) {
	row, found, err := t.conditions.Get(r, []byte(id))
	if err != nil || !found {
		return Condition{}, found, err
	}
	return row.condition(id), true, nil
}

// Conditions reads every stored condition, ascending by component id: one
// per component the configuration holds that has been observed.
func (t *Tables) Conditions(r *bolttable.ReadTx) ([]Condition, error) {
	var out []Condition
	err := t.conditions.Scan(r, bolttable.Range{}, func(k []byte, row *conditionRow) (bool, error) {
		out = append(out, row.condition(string(k)))
		return true, nil
	})
	return out, err
}

func (row *conditionRow) condition(id string) Condition {
	return Condition{
		Since: row.Since.Time(), ID: id, Arr: row.Arr,
		Verdict: Verdict{State: row.State, Reason: row.Reason, Condition: degradation.Condition(row.Condition)},
		Failure: row.Failure.failure(),
	}
}

// OpenEpisode reads component id's open problem episode.
func (t *Tables) OpenEpisode(r *bolttable.ReadTx, id string) (e Episode, found bool, err error) {
	epID, _, found, err := t.byOpen.Lookup(r, []byte(id))
	if err != nil || !found {
		return Episode{}, false, err
	}
	return t.Episode(r, epID)
}

// Episodes reads component id's problem episodes, newest first.
func (t *Tables) Episodes(r *bolttable.ReadTx, id string) ([]Episode, error) {
	var ids []uint64
	err := t.byComponent.Scan(r, bolttable.Range{Prefix: componentPrefix(id), Reverse: true}, func(_ []byte, epID uint64, _ []byte) (bool, error) {
		ids = append(ids, epID)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]Episode, 0, len(ids))
	for _, epID := range ids {
		e, found, err := t.Episode(r, epID)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, e)
		}
	}
	return out, nil
}

// Episode reads problem episode epID, found false once the prune removed it.
func (t *Tables) Episode(r *bolttable.ReadTx, epID uint64) (Episode, bool, error) {
	row, found, err := t.problems.Get(r, epID)
	if err != nil || !found {
		return Episode{}, found, err
	}
	return Episode{
		Started: row.Started.Time(), Ended: timeOrZero(row.Ended), Component: row.Component, Arr: row.Arr,
		Reason: row.Reason, Condition: degradation.Condition(row.Condition), Worst: row.Worst,
		Failure: row.Failure.failure(), ID: epID, Seq: row.Seq,
	}, true, nil
}

// ArrFacts reads arr's stored walk facts, the zero value before its first
// full check.
func (t *Tables) ArrFacts(r *bolttable.ReadTx, arr string) (ArrFacts, error) {
	row, _, err := t.observations.Get(r, []byte(ComponentID(KindArr, arr)))
	if err != nil {
		return ArrFacts{}, err
	}
	return row.Arr.facts(), nil
}

// SeaDexFacts reads SeaDex's stored facts.
func (t *Tables) SeaDexFacts(r *bolttable.ReadTx) (SeaDexFacts, error) {
	row, found, err := t.observations.Get(r, []byte(ComponentID(KindSeaDex, "")))
	if err != nil || !found {
		return SeaDexFacts{}, err
	}
	o := row.SeaDex
	return SeaDexFacts{
		CatalogueFailures: o.CatalogueFailures, Observed: true, LastFailed: o.LastFailed,
		Unreachable: o.Unreachable, UnreachableEscalated: o.UnreachableEscalated,
		Oversize: o.Oversize, OversizeEscalated: o.OversizeEscalated,
	}, nil
}

// AniListFacts reads AniList's stored facts.
func (t *Tables) AniListFacts(r *bolttable.ReadTx) (AniListFacts, error) {
	row, found, err := t.observations.Get(r, []byte(ComponentID(KindAniList, "")))
	if err != nil || !found {
		return AniListFacts{}, err
	}
	o := row.AniList
	return AniListFacts{DegradedStreak: o.DegradedStreak, Observed: true, PassDegraded: o.PassDegraded, PenaltyActive: o.PenaltyActive}, nil
}

// ProblemsKept is how long an ended problem episode is kept.
const ProblemsKept = 90 * 24 * time.Hour

// pruneBatch is the most rows one retention call deletes.
const pruneBatch = 1000

// Prune is health.problems' retention function: it deletes up to pruneBatch
// episodes that ended more than ProblemsKept before now, and never an open
// one.
func (t *Tables) Prune(tx *store.Tx, now time.Time) (more bool, err error) {
	cutoff := store.MillisOf(now.Add(-ProblemsKept))
	if cutoff <= 0 {
		return false, nil
	}
	ids := make([]uint64, 0, pruneBatch)
	to := be64(uint64(cutoff))
	err = t.byEnded.Scan(tx.Read(), bolttable.Range{To: to}, func(_ []byte, epID uint64, _ []byte) (bool, error) {
		if len(ids) == pruneBatch {
			more = true
			return false, nil
		}
		ids = append(ids, epID)
		return true, nil
	})
	if err != nil {
		return false, err
	}
	for _, epID := range ids {
		if _, err := t.problems.Delete(tx.Tx, epID); err != nil {
			return false, err
		}
	}
	return more, nil
}

// Unconfigure removes each component in ids from the health tables: its
// condition and observation rows are deleted and its open problem episode
// ends at now. The settings save that takes a component out of the
// configuration calls it inside its own transaction.
func (t *Tables) Unconfigure(tx *store.Tx, ids []string, now time.Time) error {
	for _, id := range ids {
		key := []byte(id)
		if _, err := t.conditions.Delete(tx.Tx, key); err != nil {
			return err
		}
		if _, err := t.observations.Delete(tx.Tx, key); err != nil {
			return err
		}
		if err := t.episode(tx, id, "", Verdict{State: NotConfigured}, &failureRow{}, now); err != nil {
			return err
		}
	}
	return nil
}

// ForgetPair forgets the indexer listener's pair id at now: its stored
// reads and those of the expected callers reading as it are deleted, and a
// read of the pair at or before now no longer counts for the pair. The next
// observation judges the component without them.
func (t *Tables) ForgetPair(tx *store.Tx, id PairID, now time.Time) error {
	return t.forget(tx, now, func(p PairID) bool { return p == id }, &id)
}

// ForgetClass forgets each stored pair and expected caller of class at now,
// as ForgetPair does. The settings save that disables the arr reading class
// calls it.
func (t *Tables) ForgetClass(tx *store.Tx, class string, now time.Time) error {
	return t.forget(tx, now, func(p PairID) bool { return p.Class == class }, nil)
}

// forget forgets each stored pair and caller pair match names, and id when
// it is set, whether stored or not.
func (t *Tables) forget(tx *store.Tx, now time.Time, match func(PairID) bool, id *PairID) error {
	key := []byte(ComponentID(KindIndexer, ""))
	obs, _, err := t.observations.Get(tx.Read(), key)
	if err != nil {
		return err
	}
	var ids []PairID
	if id != nil {
		ids = append(ids, *id)
	}
	stored := make([]PairID, 0, len(obs.Indexer.Pairs)+len(obs.Indexer.Callers))
	for i := range obs.Indexer.Pairs {
		stored = append(stored, obs.Indexer.Pairs[i].id())
	}
	for i := range obs.Indexer.Callers {
		stored = append(stored, obs.Indexer.Callers[i].pair())
	}
	for _, p := range stored {
		if match(p) && !slices.Contains(ids, p) {
			ids = append(ids, p)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	obs.Indexer.Pairs = slices.DeleteFunc(obs.Indexer.Pairs, func(p pairObs) bool { return match(p.id()) })
	obs.Indexer.Callers = slices.DeleteFunc(obs.Indexer.Callers, func(c callerObs) bool { return match(c.pair()) })
	obs.Indexer.Forgotten = slices.DeleteFunc(obs.Indexer.Forgotten, func(g forgotObs) bool { return slices.Contains(ids, g.id()) })
	for _, p := range ids {
		obs.Indexer.Forgotten = append(obs.Indexer.Forgotten, forgotObs{Class: p.Class, KeyID: p.KeyID, EnvKey: p.EnvKey, At: store.MillisOf(now)})
	}
	obs.Canonicalize()
	obs.ChangedAt = store.MillisOf(now)
	return t.observations.Put(tx.Tx, key, &obs)
}

// IndexerDetail is the indexer listener's stored detail as the last
// observation or forget left it: the expected callers it judged, the pairs
// it keeps and the pairs whose earlier reads no longer count.
type IndexerDetail struct {
	Callers   []CallerDetail
	Pairs     []PairDetail
	Forgotten []PairID
}

// CallerDetail is one judged expected caller: its first and last counted
// reads, zero before the first.
type CallerDetail struct {
	RecordedAt time.Time
	FirstRead  time.Time
	LastRead   time.Time
	Arr        string
	State      CallerState
	Pair       PairID
}

// PairDetail is one kept pair: its newest counted read and its read-gap
// state at the last observation.
type PairDetail struct {
	LastRead time.Time
	State    State
	ID       PairID
}

// IndexerDetail reads the indexer listener's stored detail, empty before
// its first observation and once it is unconfigured.
func (t *Tables) IndexerDetail(r *bolttable.ReadTx) (IndexerDetail, error) {
	row, _, err := t.observations.Get(r, []byte(ComponentID(KindIndexer, "")))
	if err != nil {
		return IndexerDetail{}, err
	}
	var d IndexerDetail
	for i := range row.Indexer.Callers {
		c := &row.Indexer.Callers[i]
		d.Callers = append(d.Callers, CallerDetail{
			RecordedAt: c.RecordedAt.Time(), FirstRead: timeOrZero(c.FirstRead), LastRead: timeOrZero(c.LastRead),
			Arr: c.Arr, State: c.State, Pair: c.pair(),
		})
	}
	for i := range row.Indexer.Pairs {
		p := &row.Indexer.Pairs[i]
		d.Pairs = append(d.Pairs, PairDetail{LastRead: p.LastRead.Time(), State: p.State, ID: p.id()})
	}
	for i := range row.Indexer.Forgotten {
		d.Forgotten = append(d.Forgotten, row.Indexer.Forgotten[i].id())
	}
	return d, nil
}
