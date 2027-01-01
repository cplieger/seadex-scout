package scout

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
)

// OpPublish is the pass's write of what it fetched.
var OpPublish = store.Op{Name: "pass.publish"}

// errSaveRefused is Save's answer, with nothing written, while the last Load
// failed: the state a failed Load leaves is empty, and saving it would delete
// the stored library, mapping cache and memo. A successful Load lifts it.
var errSaveRefused = errors.New("state save refused: the last state load failed")

// StoreState is the StateStore over the store. It is not safe for
// concurrent use: the executor runs one pass at a time. A save's re-judge
// may read the policy beside it.
type StoreState struct {
	t       StoreTables
	loadErr error
	db      *store.Store
	mem     State
}

var _ StateStore = (*StoreState)(nil)

// StoreTables are the slices' tables a StoreState reads and writes, and
// the user tables it reads the judgement policy from.
type StoreTables struct {
	Inputs    *inputs.Tables
	View      *view.Tables
	Health    *healthstate.Tables
	Runs      *passes.Tables
	Triage    *triage.Tables
	Settings  *settings.Sections
	Overrides *overrides.Tables
	// Alerts is the alert ledger every copy write ends with; its zero value
	// keeps no ledger.
	Alerts AlertLedger
}

// AlertLedger is the alert ledger's two writes, which the composition root
// passes as function values. Gate applies the firing set of a write's
// copies, each read back as tx holds it; MarkGone records a completed full
// check's decision of which releases SeaDex dropped, at now.
type AlertLedger struct {
	Gate     func(tx *store.Tx, s AlertScope) error
	MarkGone func(tx *store.Tx, gone inputs.Gone, now time.Time) error
}

// AlertScope is one Gate call: the copies a write put or deleted at the
// transaction's time Now, judged under the ignore set Ignore. FullCheck
// marks the publish of a full check whose catalogue fetch completed, the
// one call that prunes, after its MarkGone.
type AlertScope struct {
	Now       time.Time
	Ignore    map[int]struct{}
	Copies    []view.Key
	FullCheck bool
}

// NewStoreState returns the StateStore over db's tables t.
func NewStoreState(db *store.Store, t StoreTables) *StoreState {
	return &StoreState{db: db, t: t}
}

// Load reads the stored catalogue, library, mapping cache and memo, and adds
// the in-memory fields the last Save left. Catalogue is always nil. Its
// SkippedArrs are the arrs Connections turns off, so only a full check,
// which replaces them, deletes their stored library. Any error, a cancel
// included, makes Save refuse until a Load succeeds.
func (s *StoreState) Load(ctx context.Context) (State, error) { return s.load(ctx, true) }

// LoadBare is Load with neither StoredCatalogue nor the library's items.
func (s *StoreState) LoadBare(ctx context.Context) (State, error) { return s.load(ctx, false) }

func (s *StoreState) load(ctx context.Context, lists bool) (State, error) {
	st := s.memory()
	err := s.db.View(ctx, func(r *store.ReadTx) error {
		on, off, err := s.arrsOn(r)
		if err != nil {
			return err
		}
		st.SkippedArrs = off
		if lists {
			err = s.readLists(r, on, &st)
		}
		if err != nil {
			return err
		}
		if st.Memo, err = s.t.Inputs.Memo(r); err != nil {
			return err
		}
		if st.Mapping, err = s.t.Inputs.MappingCache(r); err != nil {
			return err
		}
		if st.Policy, err = s.policy(r); err != nil {
			return err
		}
		return s.loadStreaks(r, &st)
	})
	s.loadErr = err
	if err != nil {
		return State{}, err
	}
	st.Mapping.FetchedAt = s.mem.Mapping.FetchedAt
	return st, nil
}

// readLists reads the stored catalogue and the library items of arrs into st.
func (s *StoreState) readLists(r *store.ReadTx, arrs []string, st *State) error {
	if err := s.readCatalogue(r, st); err != nil {
		return err
	}
	items, err := s.libraryOf(r, arrs)
	st.Library.Items = items
	return err
}

// LoadLibrary reads the stored library items of arrs into st. A failure makes Save
// refuse, as Load's does, whose own it answers in place of reading.
func (s *StoreState) LoadLibrary(ctx context.Context, st *State, arrs []string) error {
	if s.loadErr != nil {
		return s.loadErr
	}
	s.loadErr = s.db.View(ctx, func(r *store.ReadTx) (err error) {
		st.Library.Items, err = s.libraryOf(r, arrs)
		return err
	})
	return s.loadErr
}

// LoadCatalogue is LoadLibrary for the stored catalogue.
func (s *StoreState) LoadCatalogue(ctx context.Context, st *State) error {
	if s.loadErr != nil {
		return s.loadErr
	}
	s.loadErr = s.db.View(ctx, func(r *store.ReadTx) error { return s.readCatalogue(r, st) })
	return s.loadErr
}

// libraryOf is the stored items of arrs.
func (s *StoreState) libraryOf(r *store.ReadTx, arrs []string) (items []library.Item, err error) {
	for _, arr := range arrs {
		stored, err := s.t.Inputs.Library(r, arr)
		if err != nil {
			return nil, err
		}
		items = append(items, stored...)
	}
	return items, nil
}

func (s *StoreState) readCatalogue(r *store.ReadTx, st *State) (err error) {
	if st.StoredCatalogueAt, err = s.t.Inputs.CatalogueFetchedAt(r); err != nil {
		return err
	}
	if st.CoveredAt, err = s.t.Inputs.CatalogueCoveredAt(r); err != nil {
		return err
	}
	st.StoredCatalogue, err = s.t.Inputs.Catalogue(r)
	return err
}

// Save writes st in one transaction, the publish: when a settings save
// committed since Load read st.Policy, only st.Run's finish (st.Overtaken);
// else, unless st.KeepInputs, st's inputs (the catalogue fetch, each arr's
// library but st.SkippedArrs', the mapping cache and memo), the judgement
// st.Judge makes under the policy the transaction holds, and st.Feed. The
// in-memory fields change only once it committed.
// It returns errSaveRefused while the last Load failed.
func (s *StoreState) Save(ctx context.Context, st *State) error {
	if s.loadErr != nil {
		return fmt.Errorf("%w: %w", errSaveRefused, s.loadErr)
	}
	att := st.attempt()
	if err := s.judgeAhead(ctx, att); err != nil {
		return err
	}
	if err := s.db.Write(ctx, OpPublish, func(tx *store.Tx) error { return s.publish(ctx, tx, att) }); err != nil {
		return err
	}
	st.Feed, st.Judgement, st.Judge, st.Observed, st.Finish = nil, nil, nil, Observed{}, nil
	if st.Overtaken = att.Overtaken; !st.Overtaken {
		s.remember(st)
	}
	return nil
}

// judgeAhead makes att's judgement in front of its write, from one read, so
// no other save waits while it judges. The write takes it when the policy and
// the feed it was made over still stand (judge). A re-read of items is judged
// in the write alone, which knows the copies that name them.
func (s *StoreState) judgeAhead(ctx context.Context, att *State) error {
	if att.Judge == nil || len(att.Reread) > 0 {
		return nil
	}
	return s.db.View(ctx, func(r *store.ReadTx) error {
		pol, err := s.policy(r)
		if err != nil || !pol.sameVersions(&att.Policy) {
			return err
		}
		return att.Judge(ctx, r, &pol, att)
	})
}

// publish is Save's transaction over att, one attempt at its state.
func (s *StoreState) publish(ctx context.Context, tx *store.Tx, att *State) error {
	pol, err := s.policy(tx.Read())
	if err != nil {
		return err
	}
	if !pol.sameVersions(&att.Policy) {
		return overtaken(tx, att)
	}
	moved, err := s.notListed(tx.Read(), att.Gone)
	switch {
	case err != nil:
		return err
	case moved:
		return overtaken(tx, att)
	}
	return s.publishUnder(ctx, tx, &pol, att)
}

// publishUnder writes att's inputs, judgement, outputs and finish under pol,
// the policy tx holds.
func (s *StoreState) publishUnder(ctx context.Context, tx *store.Tx, pol *Policy, att *State) error {
	if !att.KeepInputs {
		if err := s.saveInputs(tx, att); err != nil {
			return err
		}
	}
	if err := s.judge(ctx, tx, pol, att); err != nil {
		return err
	}
	w, err := s.writeOutputs(tx, att)
	if err != nil {
		return err
	}
	if err := s.observe(tx, pol, att); err != nil {
		return err
	}
	if att.Finish == nil {
		return nil
	}
	att.Finish.Baseline = w.baseline
	att.Finish.Counts.Changed, att.Finish.Counts.States, att.Finish.Counts.Removed = w.changed, w.states, w.removed
	if att.Feed != nil {
		att.Finish.Feed = att.Feed.Counts()
	}
	if att.Finish.Compared {
		now, err := s.stand(tx)
		if err != nil {
			return err
		}
		att.Finish.Standing = &passes.Standing{
			Findings: now.upgrades + now.optional + now.manual, ManualReview: now.manual, Upgrades: now.upgrades, OptionalUpgrades: now.optional,
		}
		if att.Judgement != nil && att.Run.Kind == passes.KindFull {
			if err := s.summarize(tx, att, now); err != nil {
				return err
			}
		}
	}
	return att.Run.FinishIn(tx, att.Finish)
}

// overtaken is the publish of att, a pass a settings save overtook: what it
// fetched was fetched under the settings before that save, so it writes
// only the run's finish, skipped with passes.ReasonSettingsChanged.
func overtaken(tx *store.Tx, att *State) error {
	att.Overtaken = true
	f := &passes.Finish{Result: passes.ResultSkipped, Reasons: []string{passes.ReasonSettingsChanged}}
	if att.Finish != nil {
		f.FetchAt = att.Finish.FetchAt
	}
	return att.Run.FinishIn(tx, f)
}

// judge runs att.Judge, when set, under pol, the policy tx holds, unless
// judgeAhead did so and its feed still stands over tx (Publication.Fresh).
func (s *StoreState) judge(ctx context.Context, tx *store.Tx, pol *Policy, att *State) error {
	if att.Judge == nil {
		return nil
	}
	if att.Judgement != nil {
		fresh := att.Feed == nil
		if !fresh {
			var err error
			if fresh, err = att.Feed.Fresh(tx.Read(), pol.Switches); err != nil {
				return err
			}
		}
		if fresh {
			return nil
		}
	}
	var err error
	if att.RereadCopies, err = s.itemCopies(tx.Read(), att.Reread); err != nil {
		return err
	}
	return att.Judge(ctx, tx.Read(), pol, att)
}

// itemCopies are the keys of the copies naming any of refs, each once, in
// key order.
func (s *StoreState) itemCopies(r *store.ReadTx, refs []arrwalk.ItemRef) ([]view.Key, error) {
	var out []view.Key
	for _, ref := range refs {
		if ref.ID <= 0 {
			continue
		}
		keys, err := s.t.View.ItemKeys(r, ref.Arr, uint64(ref.ID))
		if err != nil {
			return nil, err
		}
		out = append(out, keys...)
	}
	slices.SortFunc(out, compareKeys)
	return slices.Compact(out), nil
}

// dropGone deletes every copy still naming one of gone, with its
// dismissal, at now.
func (s *StoreState) dropGone(tx *store.Tx, cw copyWriter, gone []arrwalk.ItemRef, now time.Time, w *written) error {
	keys, err := s.itemCopies(tx.Read(), gone)
	if err != nil {
		return err
	}
	for _, k := range keys {
		ch, err := cw.delete(tx, k)
		if err != nil {
			return err
		}
		w.add(ch)
		w.removed++
		// With the copy deleted the dismissal no longer stands, so this
		// deletes the row and gates nothing.
		if _, err := s.t.Triage.ShowAgain(tx, k, now); err != nil {
			return err
		}
	}
	return nil
}

// arrsOn are the arrs that are turned on in r, and off the others, whose
// stored rows judge no copy.
func (s *StoreState) arrsOn(r *store.ReadTx) (on, off []string, err error) {
	conn, err := s.t.Settings.Connections(r.SQL())
	if err != nil {
		return nil, nil, err
	}
	for _, arr := range libraryArrs(nil) {
		if conn.Enabled(arr) {
			on = append(on, arr)
		} else {
			off = append(off, arr)
		}
	}
	return on, off, nil
}

// writeJudgement writes j, keeping a copy from the finish time of the last
// finished run, and reports what it wrote. Before
// any stored finish a kept copy is kept from j.Now.
func (s *StoreState) writeJudgement(tx *store.Tx, cw copyWriter, j *Judgement) (written, error) {
	l, err := s.t.Runs.Latest(tx.Read())
	if err != nil {
		return written{}, err
	}
	return writeJudgement(tx, cw, j, cmpTime(l.Finished, j.Now))
}

// copies is a fresh writer for one transaction's copy writes.
func (s *StoreState) copies() copyWriter {
	return copyWriter{v: s.t.View, alerts: &s.t.Alerts, touched: map[view.Key]bool{}}
}

// writeOutputs writes what att's pass judged: its copies, a full check's
// dismissal sweep, its feed, and the alert ledger over the copies the write
// touched, in that order, so the ledger reads the copies this transaction
// wrote.
func (s *StoreState) writeOutputs(tx *store.Tx, att *State) (written, error) {
	var w written
	cw := s.copies()
	if att.Judgement != nil {
		var err error
		if w, err = s.writeJudgement(tx, cw, att.Judgement); err != nil {
			return w, err
		}
		if err := s.dropGone(tx, cw, att.Gone, att.Judgement.Now, &w); err != nil {
			return w, err
		}
		if att.Judgement.Sweep {
			if err := s.t.Triage.Sweep(tx, att.Judgement.holds); err != nil {
				return w, err
			}
		}
	}
	feedGone, alertsGone, full := goneOf(att)
	if err := saveFeed(tx, att, feedGone, full); err != nil {
		return w, err
	}
	if att.Judgement == nil {
		return w, nil
	}
	return w, s.settleAlerts(tx, cw, att.Judgement, alertsGone, full)
}

// settleAlerts ends a publish's copy writes in the alert ledger: a full
// check marks the gone releases first, so its Gate prunes on the decision
// this transaction holds.
func (s *StoreState) settleAlerts(tx *store.Tx, cw copyWriter, j *Judgement, gone inputs.Gone, full bool) error {
	if full && s.t.Alerts.MarkGone != nil {
		if err := s.t.Alerts.MarkGone(tx, gone, j.Now); err != nil {
			return err
		}
	}
	return cw.gate(tx, AlertScope{Now: j.Now, Ignore: j.Ignore, FullCheck: full})
}

// loadStreaks reads the streaks and each arr's walk facts from the health
// rows into st.
func (s *StoreState) loadStreaks(r *store.ReadTx, st *State) error {
	sd, err := s.t.Health.SeaDexFacts(r)
	if err != nil {
		return err
	}
	al, err := s.t.Health.AniListFacts(r)
	if err != nil {
		return err
	}
	st.SeadexFailures, st.AniListDegraded = sd.CatalogueFailures, al.DegradedStreak
	st.Arrs = map[string]healthstate.ArrFacts{}
	for _, arr := range libraryArrs(nil) {
		f, err := s.t.Health.ArrFacts(r, arr)
		if err != nil {
			return err
		}
		st.Arrs[arr] = f
	}
	return nil
}

// observe writes the components st.Observed holds, at the publish's time.
func (s *StoreState) observe(tx *store.Tx, pol *Policy, st *State) error {
	o, h := &st.Observed, s.t.Health
	now := o.At
	if o.SeaDex != nil {
		if err := h.ObserveSeaDex(tx, *o.SeaDex, now); err != nil {
			return err
		}
	}
	if o.AniList != nil {
		if err := h.ObserveAniList(tx, *o.AniList, now); err != nil {
			return err
		}
	}
	if o.Mapping != nil {
		if err := h.ObserveMapping(tx, *o.Mapping, now); err != nil {
			return err
		}
	}
	for i := range o.Arrs {
		a := &o.Arrs[i]
		if err := h.ObserveArr(tx, a.Arr, &a.Facts, a.Failure, now); err != nil {
			return err
		}
	}
	return s.observeProwlarr(tx, pol.Switches, o.Prowlarr, now)
}

// cmpTime is t, or fallback when t is zero.
func cmpTime(t, fallback time.Time) time.Time {
	if t.IsZero() {
		return fallback
	}
	return t
}

func (s *StoreState) saveInputs(tx *store.Tx, st *State) error {
	if err := s.saveCatalogue(tx, st.Catalogue); err != nil {
		return err
	}
	if err := s.saveLibrary(tx, &st.Library, st.SkippedArrs); err != nil {
		return err
	}
	for _, arr := range st.Listed {
		if err := s.t.Inputs.MarkListed(tx, arr); err != nil {
			return err
		}
	}
	if err := s.markRead(tx, st.Read, st.ReadFrom); err != nil {
		return err
	}
	if err := s.t.Inputs.ReplaceMappingCache(tx, &st.Mapping); err != nil {
		return err
	}
	return s.t.Inputs.ReplaceMemo(tx, &st.Memo)
}

// saveCatalogue writes c.
func (s *StoreState) saveCatalogue(tx *store.Tx, c *CatalogueFetch) error {
	if c == nil {
		return nil
	}
	if c.Window {
		_, err := s.t.Inputs.PutEntries(tx, c.Entries)
		if err != nil || !c.Covers {
			return err
		}
		return s.t.Inputs.CoverCatalogue(tx, c.FetchedAt)
	}
	return s.t.Inputs.ReplaceCatalogue(tx, c.Entries, c.FetchedAt)
}

// goneOf is the one gone decision of st, in the identity form each ledger
// keys on: the feed's journal identities and the alert ledger's release
// identities. Only a full check whose catalogue fetch completed builds it
// (full); a window or a pass with no completed fetch decides nothing gone.
func goneOf(st *State) (feed, alerts inputs.Gone, full bool) {
	c := st.Catalogue
	if c == nil || c.Window {
		return inputs.Gone{}, inputs.Gone{}, false
	}
	return inputs.GoneFrom(c.Entries, indexer.Identities), inputs.GoneFrom(c.Entries, releaseIdentities), true
}

func releaseIdentities(t *seadex.Torrent) []string {
	return []string{finding.ReleaseIdentity(t.InfoHash, t.URL)}
}

// saveFeed writes st.Feed, pruning the ledger by gone when full.
func saveFeed(tx *store.Tx, st *State, gone inputs.Gone, full bool) error {
	if st.Feed == nil {
		return nil
	}
	var prune indexer.Pruner
	if full {
		prune = gone
	}
	return st.Feed.Write(tx, prune)
}

// saveLibrary replaces each arr's stored items with the ones snap holds,
// and its tag list where the walk read one, but for the skipped arrs. An
// arr with no item and no stored walk stays unstored.
func (s *StoreState) saveLibrary(tx *store.Tx, snap *library.Snapshot, skipped []string) error {
	byArr := itemsByArr(snap)
	for _, arr := range libraryArrs(byArr) {
		if slices.Contains(skipped, arr) {
			continue
		}
		if err := s.saveArrLibrary(tx, arr, byArr[arr], snap.ArrTags); err != nil {
			return err
		}
	}
	return nil
}

// notListed reports whether one of gone was never listed by its arr's present
// address: the arr that has no such title is then another than the one the title
// came from, and its answer deletes nothing.
func (s *StoreState) notListed(r *store.ReadTx, gone []arrwalk.ItemRef) (bool, error) {
	for _, ref := range gone {
		read, err := s.t.Inputs.ReadTimes(r, ref.Arr, []int{ref.ID})
		if err != nil || len(read) == 0 {
			return err == nil, err
		}
	}
	return false, nil
}

// markRead stores that refs were read whole from at on.
func (s *StoreState) markRead(tx *store.Tx, refs []arrwalk.ItemRef, at time.Time) error {
	byArr := map[string][]int{}
	for _, ref := range refs {
		byArr[ref.Arr] = append(byArr[ref.Arr], ref.ID)
	}
	for arr, ids := range byArr {
		if err := s.t.Inputs.MarkRead(tx, arr, ids, at); err != nil {
			return err
		}
	}
	return nil
}

// saveArrLibrary replaces arr's stored items with items, and its tag list
// when tags holds one; an empty walk of an arr with no stored walk writes
// nothing.
func (s *StoreState) saveArrLibrary(tx *store.Tx, arr string, items []library.Item, tags map[string][]string) error {
	if len(items) == 0 {
		_, found, err := s.t.Inputs.LibraryTags(tx.Read(), arr)
		if err != nil || !found {
			return err
		}
	}
	if err := s.t.Inputs.ReplaceLibrary(tx, arr, items); err != nil {
		return err
	}
	if labels, ok := tags[arr]; ok {
		return s.t.Inputs.ReplaceArrTags(tx, arr, labels)
	}
	return nil
}

func itemsByArr(snap *library.Snapshot) map[string][]library.Item {
	byArr := map[string][]library.Item{}
	for i := range snap.Items {
		byArr[snap.Items[i].Arr] = append(byArr[snap.Items[i].Arr], snap.Items[i])
	}
	return byArr
}

// libraryArrs is the known arrs plus any other arr byArr names, sorted.
func libraryArrs(byArr map[string][]library.Item) []string {
	arrs := []string{library.ArrRadarr, library.ArrSonarr}
	for arr := range byArr {
		if !slices.Contains(arrs, arr) {
			arrs = append(arrs, arr)
		}
	}
	slices.Sort(arrs)
	return arrs
}

func (s *StoreState) remember(st *State) {
	s.mem = State{
		Mapping: mapping.Cache{FetchedAt: st.Mapping.FetchedAt},
		Library: library.Snapshot{
			TakenAt: st.Library.TakenAt,
			Partial: st.Library.Partial,
		},
	}
}

// attempt is st as one publish attempt edits it: what the attempt decides
// (the judgement, the finish's counts) lands on copies, so st saved again
// decides it again.
func (st *State) attempt() *State {
	a := *st
	a.Arrs = maps.Clone(st.Arrs)
	a.Observed.Arrs = slices.Clone(st.Observed.Arrs)
	if st.Finish != nil {
		f := *st.Finish
		a.Finish = &f
	}
	return &a
}

func (s *StoreState) memory() State {
	st := s.mem
	st.Mapping = mapping.Cache{}
	return st
}
