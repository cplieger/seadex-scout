// Package scout orchestrates one compare cycle: load state, walk the library,
// refresh the ID map, pull SeaDex, match entries to library items, compare, and
// report findings, then persist the caches.
//
// A pass is healthy (Run reports it not Failed) unless it failed to load or
// store its state; an arr, SeaDex, mapping or AniList failure is degraded but
// healthy and preserves prior findings rather than falsely resolving them -
// scoped to the affected entries where it is scoped. Healthy is the pass's
// outcome for its submitter, never container health (passes.Executor).
package scout

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/trackerlink"
)

// FeedWriter builds the indexer's Torznab feed pass from the cycle's shared
// SeaDex snapshot, so the findings and the RSS feed the arrs grab from are
// produced by one data engine; the pass is published by the state save that
// stores the inputs it was built from (State.Feed). Deps.Feed is nil when no
// Torznab feed is configured. info supplies the per-show metadata the writer
// synthesizes RSS titles from, built with no arr call (feedInfo), keeping the
// pass arr-independent.
type FeedWriter interface {
	Catalogue(ctx context.Context, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error)
	// Rebuild is Catalogue over stored entries with no network call.
	Rebuild(ctx context.Context, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error)
	// RebuildIn is Rebuild reading the feed through r inside a write.
	RebuildIn(ctx context.Context, r *store.ReadTx, entries []seadex.Entry, info indexer.FeedInfo) (*indexer.Publication, error)
}

// SeaDexSource supplies the SeaDex entries snapshot a cycle compares and rebuilds
// the feed from. It is the consumer-side seam over *seadexapi.Client, so
// orchestration tests can drive cycle outcomes with a fake.
type SeaDexSource interface {
	FetchEntries(ctx context.Context, opts seadexapi.Options) ([]seadex.Entry, error)
	// CountWindow reports how many records changed since t without downloading
	// them. It is the tick's cost bound (see Scout.tick).
	CountWindow(ctx context.Context, t time.Time) (int, error)
}

// The concrete PocketBase client must keep satisfying the cycle's seam.
var _ SeaDexSource = (*seadexapi.Client)(nil)

// StateStore loads and saves the state one pass hands the next. It is the
// consumer-side seam over *StoreState, so orchestration tests can drive state
// transitions with an in-memory fake.
type StateStore interface {
	Load(ctx context.Context) (State, error)
	// LoadBare is Load without the stored library and catalogue, as big as the ones a
	// full check fetches. LoadLibrary reads the stored library of arrs into st,
	// and LoadCatalogue the stored catalogue, for a check that could not fetch its own.
	LoadBare(ctx context.Context) (State, error)
	LoadLibrary(ctx context.Context, st *State, arrs []string) error
	LoadCatalogue(ctx context.Context, st *State) error
	Save(ctx context.Context, st *State) error
}

// MappingSource supplies the mapping cache and index a cycle loads from the
// stored cache. It is the consumer-side seam over
// *mapping.Loader, so orchestration tests can supply mapping outcomes with a fake.
type MappingSource interface {
	Load(ctx context.Context, prev *mapping.Cache, overrides []mapping.Record) (mapping.Cache, *mapping.Index, error)
}

// The concrete mapping loader must keep satisfying the cycle's seam.
var _ MappingSource = (*mapping.Loader)(nil)

// Deps are the assembled components a Scout runs a compare CYCLE with. Every
// field is one the cycle reaches: it compares and rebuilds the feed.
type Deps struct {
	Logger  *slog.Logger
	Store   StateStore
	Library *arrwalk.Walker
	Mapping MappingSource
	SeaDex  SeaDexSource
	Matcher *match.Matcher
	// AniListStats reports the AniList client's cumulative request counters for
	// the cycle completion logs. A narrow callback rather than the concrete
	// client; nil when no AniList client is wired (the daemon always wires it).
	AniListStats func() AniListStats
	// Feed rebuilds and persists the indexer's Torznab feed.
	Feed FeedWriter
	// Now is the clock a pass's fetch windows and publish read; nil is
	// time.Now.
	Now func() time.Time
	// Calls reports the Prowlarr scopes' calls each publish stores.
	Calls ScopeCallSource
	// Build is the judgement build the view records.
	Build string
	// PollInterval is the quick-check interval, which sizes the tick streaks'
	// latch (latchTicks). Zero or negative means quick checks only when
	// triggered.
	PollInterval time.Duration
	// ConnectionsTag is the tag of the connections Library was
	// built from.
	ConnectionsTag string
	// FiltersTag is that of the filters, whose arr tags it was built from.
	FiltersTag string
}

// ScopeCallSource is the Prowlarr scopes' calls since the process started.
type ScopeCallSource interface {
	Snapshot() map[string]indexer.ScopeFacts
}

var _ ScopeCallSource = (*indexer.ScopeCalls)(nil)

// core holds the components every pass reaches, so a nil value in it is a
// wiring bug rather than a documented no-op.
type core struct {
	now     func() time.Time
	log     *slog.Logger
	store   StateStore
	library *arrwalk.Walker
	mapping MappingSource
	seadex  SeaDexSource
	matcher *match.Matcher
}

// newCore assembles core from deps, resolving the logger and clock defaults.
func newCore(deps *Deps) core {
	log, now := deps.Logger, deps.Now
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	return core{now: now, log: log, store: deps.Store, library: deps.Library, mapping: deps.Mapping, seadex: deps.SeaDex, matcher: deps.Matcher}
}

// Scout runs compare cycles from its assembled dependencies. The tick
// streaks and the retry counter below are per-PROCESS: a restart runs a
// reconcile, which is the state a fresh count wants.
type Scout struct {
	core
	build string
	// aniListStats reports the AniList client's cumulative request counters; nil
	// when no AniList client is wired (see Deps.AniListStats).
	aniListStats func() AniListStats
	feed         FeedWriter
	// req is the request of the running pass, whose finish its publish
	// writes.
	req passes.Request
	// saveErr is the running pass's last failed read or save of the store,
	// which Run reads for the failed run's reason.
	saveErr error
	// fetchAt is the running pass's fetch time; zero for a pass that
	// fetches nothing.
	fetchAt time.Time
	// degraded is the running pass's degraded reason, which the executor
	// writes only when the pass stored no finish of its own.
	degraded string
	// next is the fetch configuration the next pass reads at its start.
	next  atomic.Pointer[Fetch]
	calls ScopeCallSource
	// skipped are the arrs the running full check skipped, which Run reports.
	skipped []SkippedArr
	// unreadKnown says that the full check before could not read the series either that
	// the running one could not.
	unreadKnown bool
	// pollInterval is the running pass's quick-check interval.
	pollInterval time.Duration
	// connections and filters are the running pass's Fetch tags.
	connections, filters string
	// oversizeRun and unreachableRun count consecutive ticks that were too large
	// to fetch or could not read the upstream at all - diagnostics for a wedged
	// fast path; a productive tick resets both.
	oversizeRun    int
	unreachableRun int
	// unreachableCall is why the last of unreachableRun's reads failed.
	unreachableCall callfail.Failure
	// reconcileRetries bounds how hard the loop tries to establish the finding
	// set (see reconcileRetryLatch and ready).
	reconcileRetries int
	// ready reports whether a full check has published since this process
	// started, or shortly before (Resume). Until one has, a tick judges against a
	// library nobody read lately, so it publishes nothing.
	ready bool
	// overtaken is the running pass's State.Overtaken, which Run reports.
	overtaken bool
}

// reconcileRetryLatch bounds the immediate retry of a reconcile that did not
// establish a finding set. A failed or gated startup reconcile leaves the
// copies unjudged, so waiting for the next daily full check means up to 24h in
// which the app knows nothing and says nothing. It is BOUNDED because the retry
// is a full catalogue fetch plus a full arr walk: retrying forever against a
// condition that will not clear is 1.67 GiB/day against a community-run
// upstream. 4 attempts is ~1h at the default interval.
const reconcileRetryLatch = 4

// reconcileCounted runs a reconcile and charges one that did not establish the
// finding set against the retry budget.
func (s *Scout) reconcileCounted(ctx context.Context) bool {
	healthy := s.reconcile(ctx)
	if !s.ready {
		s.reconcileRetries++
	}
	return healthy
}

// reconcileRetryDue reports whether a reconcile should run in place of a tick
// because no complete pass has succeeded yet in this process. See
// reconcileRetryLatch.
func (s *Scout) reconcileRetryDue() bool {
	return !s.ready && s.reconcileRetries < reconcileRetryLatch
}

// Resume takes the stored library for one that a full check of this process read, for a
// start right after such a check. Call it before the first Run.
func (s *Scout) Resume() { s.ready = true }

// degrade sets the running pass's degraded reason, which its pass finished
// line carries (Report.Degraded). A shutdown-interrupted pass sets none,
// because it did not complete.
func (s *Scout) degrade(reason string) { s.degraded = reason }

// New builds a Scout for the compare cycle from deps.
func New(deps *Deps) *Scout {
	s := &Scout{
		core:         newCore(deps),
		build:        deps.Build,
		aniListStats: deps.AniListStats,
		feed:         deps.Feed,
		pollInterval: deps.PollInterval,
		calls:        deps.Calls,
	}
	s.next.Store(&Fetch{Library: deps.Library, PollInterval: deps.PollInterval, ConnectionsTag: deps.ConnectionsTag, FiltersTag: deps.FiltersTag})
	return s
}

// Fetch is the configuration a pass fetches under: the arr walk, the
// tags of the settings it was built from, and the quick-check
// interval.
type Fetch struct {
	Library        *arrwalk.Walker
	ConnectionsTag string
	FiltersTag     string
	PollInterval   time.Duration
}

// Reconfigure makes f the fetch configuration. A running pass keeps the one
// it began with; the next pass, and an entry check started after this call,
// read f. It is safe beside a running pass.
func (s *Scout) Reconfigure(f Fetch) { s.next.Store(&f) }

// beginFetch fixes the running pass's fetch configuration.
func (s *Scout) beginFetch() {
	f := s.next.Load()
	s.library, s.pollInterval = f.Library, f.PollInterval
	s.connections, s.filters = f.ConnectionsTag, f.FiltersTag
}

// load is the stored state with the policy's connections and filters tags
// the ones the running pass's arr walk was built from, so the publish finds a
// save of either that committed after the pass took its walk.
func (s *Scout) load(ctx context.Context) (State, error) { return s.loadWith(ctx, s.store.Load) }

func (s *Scout) loadWith(ctx context.Context, read func(context.Context) (State, error)) (State, error) {
	st, err := read(ctx)
	if err != nil {
		s.saveErr = err
	}
	st.Policy.ConnectionsTag, st.Policy.FiltersTag = s.connections, s.filters
	return st, err
}

// reconcile runs one FULL compare pass and reports whether the run was healthy
// (its state loaded and its publish committed). It never returns an error: an
// arr or upstream failure returns true but degraded.
func (s *Scout) reconcile(ctx context.Context) bool {
	start := time.Now()
	s.log.Debug("reconcile started")
	st, ok := s.stateRead(ctx, s.store.LoadBare)
	if !ok {
		return false
	}
	st.ReadFrom = s.now()
	snap, failures, walkErr := s.library.WalkSides(ctx, s.walking)
	if walkErr != nil || ctx.Err() != nil {
		// A shutdown cancelled the cycle during or right after the walk: not an arr
		// fault, so neither the walk-failed ERROR (it would trip the cycle-error
		// alert on every redeploy) nor an unhealthy verdict - the rule every later
		// interruption arm applies.
		s.log.Warn("cycle interrupted by shutdown during library walk", "cause", context.Cause(ctx))
		return true
	}
	st.Read = walkedWhole(&snap)
	if goOn, healthy := s.skipArrs(ctx, &st, &snap, failures); !goOn {
		return healthy
	}

	// The shared SeaDex + animap snapshot feeds BOTH halves: the Torznab feed and
	// the compare pass, so a notification and what the arrs see stay on one fetch.
	s.req.Reached(passes.PhaseCheckingMapping)
	mapCache, idx, mapErr := s.loadMapping(ctx, &st)
	s.req.Reached(passes.PhaseFetchingCatalogue)
	entries, seaErr := s.seadex.FetchEntries(ctx, seadexapi.Options{Mode: seadexapi.FetchFull})
	s.warnCatalogueLinkQuality(entries)
	if seaErr == nil {
		st.Catalogue = &CatalogueFetch{FetchedAt: s.now(), Entries: entries}
	}

	errs := cycleOutcomes{mapping: mapErr, seadex: seaErr}
	if seaErr != nil && ctx.Err() == nil {
		if !s.readStale(ctx, &st) {
			return false
		}
		if len(st.StoredCatalogue) > 0 {
			entries, errs.staleAt = st.StoredCatalogue, st.StoredCatalogueAt
		}
	}
	s.req.Reached(passes.PhaseBuildingFeed)
	s.rebuildFeed(ctx, entries, idx, &snap, &st, errs)

	if handled, healthy := s.handlePreCompareGate(ctx, &st, &mapCache, entries, errs); handled {
		return healthy
	}

	feedMemo := st.Memo
	s.req.Reached(passes.PhaseMatching)
	result := st.Policy.matcher(s.matcher).Match(ctx, entries, &snap, idx, st.Memo)
	// The reconcile is the ONE pass holding a whole catalogue, so it is the one that
	// may garbage-collect the memo: the tick's 48 hours would delete nearly every
	// expired entry, including the ones the feed's stale-title tier reads.
	if errs.staleAt.IsZero() {
		match.PruneMemo(&result, entries)
	}
	if ctx.Err() != nil {
		// A shutdown arrived during or right after matching. The match set may be
		// truncated, so comparing it would falsely resolve those entries' findings.
		// A transient AniList degradation instead flows into the compare below.
		return s.finishInterruptedMatch(ctx, start)
	}
	return s.finishCompletedCycle(ctx, &completedPass{
		start: start, st: &st, snap: &snap, mapCache: &mapCache,
		idx: idx, entries: entries, result: &result, mapErr: mapErr, staleAt: errs.staleAt,
		feedLib: &snap, feedMemo: feedMemo,
	})
}

// walkedWhole are the items of snap whose files the walk read too.
func walkedWhole(snap *library.Snapshot) []arrwalk.ItemRef {
	var refs []arrwalk.ItemRef
	for i := range snap.Items {
		if it := &snap.Items[i]; it.ReadWhole() {
			refs = append(refs, arrwalk.ItemRef{Arr: it.Arr, ID: it.ArrID})
		}
	}
	return refs
}

// readStale reads the stored catalogue into st in place of a fetch that
// failed: the pass re-judges every copy against it, marked stale, and only an
// arr's own list deletes. It is false when the store does not answer.
func (s *Scout) readStale(ctx context.Context, st *State) bool {
	if err := s.store.LoadCatalogue(ctx, st); err != nil && ctx.Err() == nil {
		s.storeUnread(err)
		return false
	}
	return true
}

// walking marks the full check's walk of arr as it begins.
func (s *Scout) walking(arr string) {
	switch arr {
	case library.ArrSonarr:
		s.req.Reached(passes.PhaseWalkingSonarr)
	case library.ArrRadarr:
		s.req.Reached(passes.PhaseWalkingRadarr)
	}
}

// warnCatalogueLinkQuality emits the catalogue-wide tracker-link diagnostics for
// one fetched SeaDex snapshot: how many torrents carry a URL the publisher
// refuses, as ONE aggregate WARN, so a tracker host migration that strips every
// release link is alertable instead of silently emptying every release_url; plus
// a SECOND line for the one cause whose remedy is OURS - a tracker this build's
// table does not know. The aggregate is deliberately the publisher's own refusal
// (classify.PublishRefusal), not a weaker is-the-url-blank test that would miss
// a wholesale host drift. A failed fetch logs nothing: its counters stay zero.
func (c *core) warnCatalogueLinkQuality(entries []seadex.Entry) {
	var unusable, unknownTracker int
	for i := range entries {
		for j := range entries[i].Torrents {
			link, refusal := classify.PublishRefusal(&entries[i].Torrents[j])
			if link == "" {
				unusable++
			}
			if refusal == trackerlink.RefusalUnknownTracker {
				unknownTracker++
			}
		}
	}
	if unusable > 0 {
		c.log.Warn("seadex torrent URLs unusable; affected findings and feed items carry no release link",
			"count", unusable, "entries", len(entries))
	}
	if unknownTracker > 0 {
		c.log.Warn("seadex trackers unknown to this build; add them to seadex-scout's tracker table to publish their links",
			"count", unknownTracker, "entries", len(entries))
	}
}

// skipArrs applies the walk rule and reports whether the full check goes
// on: each enabled arr whose walk failed or listed no item is skipped, its
// stored items carried into snap so its copies are judged from them and
// none is deleted, and st.SkippedArrs keeps its library rows. With every
// enabled arr skipped the pass cannot establish its set: it stores only the
// arrs' walks and finishes degraded, because an arr outage is not the app's
// own fault; it is unhealthy only when that save did not commit.
func (s *Scout) skipArrs(ctx context.Context, st *State, snap *library.Snapshot, failures []arrwalk.SideFailure) (goOn, healthy bool) {
	counts := countItemsByArr(snap.Items)
	enabled := s.library.EnabledArrs()
	s.skipped = s.skipped[:0]
	for _, arr := range enabled {
		i := slices.IndexFunc(failures, func(f arrwalk.SideFailure) bool { return f.Arr == arr })
		switch {
		case i >= 0:
			class, _ := arrwalk.Classify(failures[i].Err)
			s.skipped = append(s.skipped, SkippedArr{Arr: arr, Reason: SkipWalkFailed, Failure: class})
			s.log.Warn("library walk failed; that arr's library stays as last read", walkFailureAttrs(arr, failures[i].Err)...)
		case counts[arr] == 0:
			s.skipped = append(s.skipped, SkippedArr{Arr: arr, Reason: SkipWalkEmpty})
			s.log.Warn("library walk listed no item; that arr's library stays as last read", "arr", arr)
		}
	}
	s.unreadKnown = knownUnread(snap.FetchFailures, st.Arrs)
	observeWalks(st, snap, enabled, s.skipped)
	if len(enabled) > 0 && len(s.skipped) == len(enabled) {
		reason := SkipWalkEmpty
		if slices.ContainsFunc(failures, func(f arrwalk.SideFailure) bool { return slices.Contains(enabled, f.Arr) }) {
			reason = SkipWalkFailed
		}
		saved := s.saveWalksOnly(ctx, st, string(reason))
		s.degrade(string(reason))
		return false, saved
	}
	st.SkippedArrs = skippedNames(s.skipped)
	st.Listed = slices.DeleteFunc(enabled, func(arr string) bool { return slices.Contains(st.SkippedArrs, arr) })
	if len(st.SkippedArrs) > 0 {
		if err := s.store.LoadLibrary(ctx, st, st.SkippedArrs); err != nil && ctx.Err() == nil {
			s.storeUnread(err)
			return false, false
		}
		snap.Items = carryStoredItems(snap.Items, st.Library.Items, st.SkippedArrs)
	}
	return true, true
}

// observeWalks records each known arr's walk of this full check in
// st.Observed and st.Arrs: skipped as skipped says, partial when one of its
// items is not Comparable (Item.Failed), with the series whose episode fetch
// failed and each failure's class, else complete; an arr that is not
// enabled is not configured. A streak counts consecutive full checks that
// ended the same way.
func observeWalks(st *State, snap *library.Snapshot, enabled []string, skipped []SkippedArr) {
	if st.Arrs == nil {
		st.Arrs = map[string]healthstate.ArrFacts{}
	}
	partial := map[string]bool{}
	for i := range snap.Items {
		if !snap.Items[i].Comparable() {
			partial[snap.Items[i].Arr] = true
		}
	}
	for _, arr := range libraryArrs(nil) {
		prior := st.Arrs[arr]
		f := healthstate.ArrFacts{Configured: slices.Contains(enabled, arr)}
		var failure *arrwalk.ArrFailure
		i := slices.IndexFunc(skipped, func(sk SkippedArr) bool { return sk.Arr == arr })
		switch {
		case !f.Configured:
		case i >= 0 && skipped[i].Reason == SkipWalkFailed:
			f.Walk, failure = healthstate.WalkFailed, &skipped[i].Failure
		case i >= 0:
			f.Walk, f.EmptyStreak = healthstate.WalkEmpty, prior.EmptyStreak+1
		case partial[arr]:
			f.Walk, f.PartialStreak = healthstate.WalkPartial, prior.PartialStreak+1
			f.Unread = unreadSeries(snap.FetchFailures, arr)
		default:
			f.Walk = healthstate.WalkComplete
		}
		st.Arrs[arr] = f
		st.Observed.Arrs = append(st.Observed.Arrs, ArrObserved{Arr: arr, Facts: f, Failure: failure})
	}
}

// knownUnread reports whether each of failures is among the unread series of before.
func knownUnread(failures []library.FetchFailure, before map[string]healthstate.ArrFacts) bool {
	return !slices.ContainsFunc(failures, func(f library.FetchFailure) bool {
		return !slices.ContainsFunc(before[f.Arr].Unread, func(u healthstate.SeriesFailure) bool { return u.ArrID == f.ArrID })
	})
}

func unreadSeries(failures []library.FetchFailure, arr string) []healthstate.SeriesFailure {
	var out []healthstate.SeriesFailure
	for i := range failures {
		if failures[i].Arr != arr {
			continue
		}
		class, _ := arrwalk.Classify(failures[i].Err)
		out = append(out, healthstate.SeriesFailure{ArrID: failures[i].ArrID, Failure: class})
	}
	return out
}

// saveWalksOnly stores a full check that skipped every arr: the arrs' walks,
// the mapping and SeaDex as far as it observed them, and its degraded,
// uncompared finish, and nothing of its inputs. It reports whether the save
// committed.
func (s *Scout) saveWalksOnly(ctx context.Context, st *State, reason string) bool {
	st.KeepInputs = true
	st.Finish = s.finishOf(passes.ResultDegraded, reason)
	st.Finish.Skipped = runSkips(s.skipped)
	return s.publish(ctx, st, nil)
}

// runSkips is skipped as the run row records it.
func runSkips(skipped []SkippedArr) []passes.Skip {
	out := make([]passes.Skip, 0, len(skipped))
	for i := range skipped {
		out = append(out, passes.Skip{Arr: skipped[i].Arr, Reason: string(skipped[i].Reason), Failure: skipped[i].Failure})
	}
	return out
}

// finishOf is a finish with result and its one reason, "" for none.
func (s *Scout) finishOf(result passes.Result, reason string) *passes.Finish {
	f := &passes.Finish{Result: result}
	if reason != "" {
		f.Reasons = []string{reason}
	}
	return f
}

func skippedNames(skipped []SkippedArr) []string {
	names := make([]string, 0, len(skipped))
	for i := range skipped {
		names = append(names, skipped[i].Arr)
	}
	return names
}

// attrError and attrReason are the slog attribute keys of an error value and
// of a degraded line's reason, named because the attr-slice builders share
// them as slice-literal elements (goconst); direct log sites keep the literal.
const (
	attrError  = "error"
	attrReason = "reason"
)

// walkFailureAttrs is a failed arr walk's attributes: its class attributes
// and the arr, never the error's text, which can quote the arr's message.
func walkFailureAttrs(arr string, walkErr error) []any {
	return append(arrwalk.LogAttrs(arrwalk.Classify(walkErr)), "arr", arr)
}

// degradedWalkAttrs is walkFailureAttrs for the "entry re-check degraded" line, whose
// own reason attribute an arr_unsupported failure's reason would collide with,
// so the class attributes sit in a failure group.
func degradedWalkAttrs(arr string, walkErr error) []any {
	return []any{"arr", arr, slog.Group("failure", arrwalk.LogAttrs(arrwalk.Classify(walkErr))...)}
}

// maxLoggedErrorBytes bounds an upstream error's rendered text before it becomes
// a slog attribute value. The mapping loader already reduces every error it hands
// back and the SeaDex client does not, so the reduction is applied at this site.
const maxLoggedErrorBytes = 8 << 10

// logSafeUpstreamError renders an upstream error as a bounded, single-line,
// rune-sanitized error value. It is the cycle's LOG-BOUNDARY reduction for a
// SeaDex error, applied without asking which client arm produced it: a fetch
// failure can embed raw upstream bytes, and this site cannot tell those apart
// from the error value alone. An honest error passes through byte-identical.
func logSafeUpstreamError(err error) error {
	if err == nil {
		return nil
	}
	return &safeError{error: err, text: textsafe.SanitizeSingleLineBounded(err.Error(), maxLoggedErrorBytes)}
}

// safeError is an error with a text that a log line can hold.
type safeError struct {
	error
	text string
}

func (e *safeError) Error() string { return e.text }
func (e *safeError) Unwrap() error { return e.error }

// loadMapping refreshes the mapping from the persisted cache, logging a
// degraded load once at WARN. A cancelled load is the shutdown, not a
// mapping fault.
func (s *Scout) loadMapping(ctx context.Context, st *State) (mapping.Cache, *mapping.Index, error) {
	mapCache, idx, mapErr := s.mapping.Load(ctx, &st.Mapping, st.Policy.Overrides)
	if ctx.Err() == nil {
		st.Observed.Mapping = &healthstate.MappingFacts{
			LastGood: mapCache.FetchedAt, PassInterval: passes.GuaranteedInterval(s.pollInterval),
			Observed: true, Refused: mapErr != nil, Call: callfail.Of(mapErr),
		}
	}
	if mapErr == nil {
		return mapCache, idx, nil
	}
	if ctx.Err() == nil {
		s.log.Warn("mapping degraded", mappingDegradedAttrs(mapErr, idx.Len())...)
	}
	return mapCache, idx, mapErr
}

// mappingDegradedAttrs is the "mapping degraded" line's attributes: the
// error and usable_records, and StaleMapError's structured fields when the
// error carries them, so the reason is readable without parsing the message.
func mappingDegradedAttrs(mapErr error, usableRecords int) []any {
	attrs := []any{attrError, mapErr, "usable_records", usableRecords}
	if stale, ok := errors.AsType[*mapping.StaleMapError](mapErr); ok {
		attrs = append(attrs, stale.LogAttrs()...)
	}
	return attrs
}

// AniListStats are the AniList request counters the interrupted-matching
// line logs cumulatively. It is the seam's own named type, so the boundary carries field
// names rather than a transposable same-typed pair.
type AniListStats struct {
	Calls          int64
	RateLimitWaits int64
}

// aniListCycleAttrs returns the cumulative AniList counters both cycle
// completion paths log.
func (s *Scout) aniListCycleAttrs() []any {
	cur := s.aniStats()
	return []any{"anilist_calls", cur.Calls, "anilist_waits", cur.RateLimitWaits}
}

// finishInterruptedMatch closes a cycle whose matching was cut short by a
// shutdown: the match set is truncated, so comparing it would treat the
// never-attempted entries' absent findings as resolved. It stores nothing it
// fetched (a cancelled pass's inputs are dropped), logs the
// interruption as the shutdown rather than an AniList fault, and sets no
// degraded reason. Always healthy: a redeploy is not an ingest fault.
func (s *Scout) finishInterruptedMatch(ctx context.Context, start time.Time) bool {
	attrs := append(s.aniListCycleAttrs(),
		"duration", time.Since(start).Round(time.Millisecond).String())
	s.log.Warn("cycle interrupted by shutdown during matching",
		append([]any{"cause", context.Cause(ctx)}, attrs...)...)
	return true
}

// completedPass is what a reconcile hands finishCompletedCycle once matching
// finished, grouped so that no two same-typed values can be transposed.
type completedPass struct {
	start    time.Time
	staleAt  time.Time
	mapErr   error
	st       *State
	snap     *library.Snapshot
	mapCache *mapping.Cache
	idx      *mapping.Index
	result   *match.Result
	feedLib  *library.Snapshot
	feedMemo match.Memo
	entries  []seadex.Entry
}

// finishCompletedCycle runs the compare over the completed match result,
// publishes the refreshed state with its judgement, and degrades the pass
// for a skipped arr, a partial walk, an AniList degradation or a
// stale-but-usable map. On a partial walk the compare runs on the items
// that walked cleanly only, and the copies judged on incomplete evidence
// are kept, so their prior findings stand. It reports whether the publish
// committed: a pass that stored nothing is a failed pass.
func (s *Scout) finishCompletedCycle(ctx context.Context, p *completedPass) bool {
	st, snap, result := p.st, p.snap, p.result
	f := &fetched{
		result: result, idx: p.idx, entries: p.entries,
		snap: snap, judged: snap, listed: listedIDs(p.entries), staleAt: p.staleAt,
		feed: st.Feed, feedLib: p.feedLib, feedMemo: p.feedMemo,
	}
	var out judged
	st.Judge = func(ctx context.Context, r *store.ReadTx, pol *Policy, att *State) (err error) {
		if out, err = s.judgeFetched(ctx, r, pol, f); err != nil {
			return err
		}
		out.j.Prune, out.j.Sweep, out.j.Stand = true, true, standSet(att.SkippedArrs)
		att.Judgement, att.Feed = out.j, out.feed
		att.Finish.Counts.Judged, att.Finish.Counts.Findings = len(out.j.Copies), len(out.findings)
		return nil
	}

	s.recordAniListDegradation(st, result)
	reason := completionReason(p.staleAt, snap, result, p.mapErr, s.skipped)
	st.Finish = s.fullFinish(reason, p, failedByArr(result.Matches))
	st.Library, st.Mapping, st.Memo = *snap, *p.mapCache, result.Memo
	saved := s.publish(ctx, st, func() {
		// The only site that sets ready: every other reconcile exit gated
		// before the compare, was interrupted, or did not commit.
		s.ready = true
	})
	if reason != "" {
		s.degrade(reason)
	}
	return saved
}

func standSet(arrs []string) map[string]bool {
	out := make(map[string]bool, len(arrs))
	for _, arr := range arrs {
		out[arr] = true
	}
	return out
}

// recordAniListDegradation advances or resets the persisted AniList
// degradation streak and records AniList's facts. It runs on EVERY completed
// full check, including one whose degraded reason another arm wins, so a
// sustained AniList outage still turns AniList Failing.
func (s *Scout) recordAniListDegradation(st *State, result *match.Result) {
	degradation.Advance(&st.AniListDegraded, result.Degraded)
	st.Observed.AniList = &healthstate.AniListFacts{DegradedStreak: st.AniListDegraded, Observed: true, PassDegraded: result.Degraded, Call: callfail.Of(result.LookupErr)}
}

// Reasons a completed full check is degraded by, beside the skip reasons.
const (
	reasonSeaDexFetchFailed = "seadex-fetch-failed"
	reasonPartialWalk       = "partial-walk"
	reasonAniListDegraded   = "anilist-degraded"
	reasonMappingStale      = "mapping-stale"
)

// completionReason is a completed full check's most severe degraded reason,
// "" for a clean one: a stale catalogue, then a skipped arr (every reason
// after it degrades a subset of entries), a partial walk, AniList
// degradation, and a stale-but-usable map (unusable and cancelled loads
// returned at the pre-compare gate).
func completionReason(staleAt time.Time, snap *library.Snapshot, result *match.Result, mapErr error, skipped []SkippedArr) string {
	switch {
	case !staleAt.IsZero():
		return reasonSeaDexFetchFailed
	case len(skipped) > 0:
		return string(skipped[0].Reason)
	case snap.Partial:
		return reasonPartialWalk
	case result.Degraded:
		return reasonAniListDegraded
	case mapErr != nil:
		return reasonMappingStale
	}
	return ""
}

// fullFinish is a completed full check's finish, degraded by reason; its
// publish's judgement counts what it judged.
func (s *Scout) fullFinish(reason string, p *completedPass, partial map[string]int) *passes.Finish {
	f := s.finishOf(passes.ResultOK, reason)
	if reason != "" {
		f.Result = passes.ResultDegraded
	}
	f.Skipped, f.Partial, f.Compared = runSkips(s.skipped), partial, true
	f.Known = reason == reasonPartialWalk && s.unreadKnown && !p.result.Degraded && p.mapErr == nil
	f.Counts = passes.Counts{Items: len(p.snap.Items), Specials: specialsUnread(p.snap.Items)}
	return f
}

// failedByArr counts, per arr, the in-library matches whose item's files
// the walk could not read.
func failedByArr(matches []match.Match) map[string]int {
	out := map[string]int{}
	for i := range matches {
		if m := &matches[i]; m.InLibrary() && !m.Item.Comparable() {
			out[m.Arr]++
		}
	}
	return out
}

// specialsUnread counts the series whose season-0 files the walk could not
// tie to episodes (library.Item.SpecialsUnknown). Their placed entries keep
// their prior findings, so a count that never falls back to 0 is how a
// persistent read failure shows.
func specialsUnread(items []library.Item) int {
	n := 0
	for i := range items {
		if items[i].SpecialsUnknown() {
			n++
		}
	}
	return n
}

// splitFailedMatches leaves out the matches whose copy the publish keeps as last
// judged (partial): their file state is missing, not empty, so comparing would
// misread every recommendation as unmet.
func splitFailedMatches(matches []match.Match) []match.Match {
	keptAsJudged := func(m match.Match) bool { return m.InLibrary() && partial(&m) }
	if !slices.ContainsFunc(matches, keptAsJudged) {
		return matches
	}
	return slices.DeleteFunc(slices.Clone(matches), keptAsJudged)
}

// mapUsable reports whether a compare or feed rebuild can proceed on the loaded
// map: a nil load error, or a stale-but-usable cache (*mapping.StaleMapError,
// which carries the cached index). Any other load error means no usable map.
func mapUsable(mapErr error) bool {
	if mapErr == nil {
		return true
	}
	_, stale := errors.AsType[*mapping.StaleMapError](mapErr)
	return stale
}

// rebuildFeed refreshes the indexer's Torznab feed from the cycle's SeaDex
// entries, the stored ones when the fetch failed, and lib, the library this
// check has just read, with the stored items of an arr that could not be read.
// So the feed and the copies are judged from the same rows. An unusable map
// keeps the feed as it is, because rebuilding against one would categorize every
// entry as anime and drop all SeaDex movies from Radarr's view.
func (s *Scout) rebuildFeed(ctx context.Context, entries []seadex.Entry, idx *mapping.Index, lib *library.Snapshot, st *State, errs cycleOutcomes) {
	if len(entries) == 0 || !mapUsable(errs.mapping) {
		return
	}
	p, err := s.feed.Catalogue(ctx, entries, st.Policy.feedInfo(idx, lib, st.Memo))
	if err != nil {
		if ctx.Err() == nil {
			// A cancelled rebuild is the shutdown, not a feed fault; the pre-compare
			// gate logs the interruption (the last-good feed is kept either way).
			s.log.Warn("indexer feed rebuild failed; keeping previous feed", "error", err)
		}
		return
	}
	st.Feed = p
}

// advanceFeed is the tick's half of rebuildFeed: it rebuilds the feed over the
// stored catalogue with the window's entries in place of their stored rows, so
// a quick check gives the full check's answer. Before the first stored
// catalogue that rebuild would prune every row the window does not name, so
// the feed is left as it is. The caller owns the mapping-usability gate, and a
// failure keeps the last-good feed rather than degrading the tick.
func (s *Scout) advanceFeed(ctx context.Context, window []seadex.Entry, idx *mapping.Index, st *State) {
	if len(window) == 0 || len(st.StoredCatalogue) == 0 {
		return
	}
	p, err := s.feed.Rebuild(ctx, withEntries(st.StoredCatalogue, window), st.Policy.feedInfo(idx, &st.Library, st.Memo))
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("indexer feed advance failed; keeping previous feed", "error", err)
		}
		return
	}
	st.Feed = p
}

// cycleOutcomes carries one cycle's three independent ingest/upstream results so
// the gate helpers read them by NAME: three same-typed positional error
// parameters compile in any order, and a transposition swaps which gate fires.
type cycleOutcomes struct {
	staleAt time.Time
	mapping error
	seadex  error
}

// handlePreCompareGate applies the pre-compare degradation gate and reports
// whether the cycle stops before the compare pass. Every arm is degraded,
// and healthy unless its save did not commit.
func (s *Scout) handlePreCompareGate(ctx context.Context, st *State, mapCache *mapping.Cache, entries []seadex.Entry, errs cycleOutcomes) (handled, healthy bool) {
	// Record the SeaDex fetch outcome exactly once, before the mutually exclusive
	// gates below act: gate precedence must not decide whether an observed
	// SeaDex outage exists in persisted state.
	gate := upstreamGateOf(ctx, entries, errs)
	s.recordSeaDexFetch(ctx, st, errs, gate == gateNone)
	return s.handleUpstreamGate(ctx, st, mapCache, gate, errs)
}

// recordSeaDexFetch records the cycle's SeaDex fetch outcome in the persisted
// state and, on a failure, emits its single log line - before the mutually
// exclusive pre-compare gates act. compares is the gate's decision, which the
// line names. Centralizing it here makes the streak independent of which gate
// closes the cycle, so a double outage still turns SeaDex Failing behind a
// higher-precedence gate. A successful fetch resets the
// streak; a cancelled fetch is evidence of neither an outage nor a recovery, so
// it leaves the streak untouched and stays silent.
func (s *Scout) recordSeaDexFetch(ctx context.Context, st *State, errs cycleOutcomes, compares bool) {
	seaErr := errs.seadex
	if seaErr == nil {
		st.SeadexFailures = 0
		// A full catalogue read is also a successful SeaDex read, so it ends the
		// fast path's unreachability as surely as a tick read would.
		s.resetUnreachable()
		st.Observed.SeaDex = s.seadexFacts(st, nil)
		return
	}
	if ctx.Err() != nil {
		return
	}
	defer func() { st.Observed.SeaDex = s.seadexFacts(st, seaErr) }()
	st.SeadexFailures++
	effect := "skipping comparison, copies kept as stored"
	if compares {
		effect = "copies re-judged against the stored catalogue (stale_inputs)"
	}
	s.log.Warn("seadex fetch failed; "+effect,
		attrError, logSafeUpstreamError(seaErr), "consecutive_seadex_failures", st.SeadexFailures)
}

// seadexFacts is SeaDex's facts: st's catalogue streak, how this pass's catalogue
// fetch failed, nil for one that did not, and the quick check's two latches, each
// escalated once it spans latchTicks.
func (s *Scout) seadexFacts(st *State, failed error) *healthstate.SeaDexFacts {
	f := s.SeaDexLatches(healthstate.SeaDexFacts{CatalogueFailures: st.SeadexFailures, LastFailed: failed != nil, Call: callfail.Of(failed)})
	return &f
}

// SeaDexLatches is f with the quick check's two latches as they stand now;
// a pass that fetched no catalogue keeps f's catalogue facts.
func (s *Scout) SeaDexLatches(f healthstate.SeaDexFacts) healthstate.SeaDexFacts {
	n := s.latchTicks()
	f.Observed = true
	f.Unreachable, f.UnreachableEscalated = s.unreachableRun > 0, s.unreachableRun >= n
	f.Oversize, f.OversizeEscalated = s.oversizeRun > 0, s.oversizeRun >= n
	switch {
	case f.Unreachable:
		f.Call = s.unreachableCall
	case !f.LastFailed && f.CatalogueFailures == 0:
		f.Call = callfail.Failure{}
	}
	return f
}

// countItemsByArr tallies a snapshot's items per arr.
func countItemsByArr(items []library.Item) map[string]int {
	counts := make(map[string]int, 2)
	for i := range items {
		counts[items[i].Arr]++
	}
	return counts
}

// carryStoredItems is one walk's items for every arr it read, then the stored
// items of each skipped arr: the library the full check judges.
func carryStoredItems(fresh, prior []library.Item, suspect []string) []library.Item {
	merged := make([]library.Item, 0, len(fresh)+len(prior))
	for i := range fresh {
		if !slices.Contains(suspect, fresh[i].Arr) {
			merged = append(merged, fresh[i])
		}
	}
	for i := range prior {
		if slices.Contains(suspect, prior[i].Arr) {
			merged = append(merged, prior[i])
		}
	}
	return merged
}

// upstreamGate is the pre-compare arm that closes a cycle; gateNone compares.
type upstreamGate int

const (
	gateNone upstreamGate = iota
	gateShutdown
	gateMapUnusable
	gateSeaDexFailed
	gateZeroEntries
)

// upstreamGateOf is the one rule, in precedence order, for which arm closes
// the cycle before the compare pass.
func upstreamGateOf(ctx context.Context, entries []seadex.Entry, errs cycleOutcomes) upstreamGate {
	switch {
	case ctx.Err() != nil && (errs.mapping != nil || errs.seadex != nil):
		return gateShutdown
	case !mapUsable(errs.mapping):
		return gateMapUnusable
	case errs.seadex != nil && errs.staleAt.IsZero():
		return gateSeaDexFailed
	case len(entries) == 0:
		return gateZeroEntries
	}
	return gateNone
}

// handleUpstreamGate applies gate and reports whether the cycle stopped here,
// and whether it is healthy. An unusable map (the loader owns that
// discrimination, so a handful of operator overrides on an empty index cannot
// defeat the gate), a failed fetch, or a successful-but-empty fetch are each
// degraded, healthy unless their save did not commit. They write the mapping
// cache only (degradedSave) and leave the catalogue, library and copies as
// stored. A shutdown during the load or fetch is the shutdown's.
func (s *Scout) handleUpstreamGate(ctx context.Context, st *State, mapCache *mapping.Cache, gate upstreamGate, errs cycleOutcomes) (handled, healthy bool) {
	healthy = true
	switch gate {
	case gateNone:
		return false, true
	case gateShutdown:
		// A shutdown cancelled the cycle during the mapping load or SeaDex fetch: the
		// errors are the cancellation, not an upstream fault. Nothing fetched is
		// stored and no streak moves.
		s.log.Warn("cycle interrupted by shutdown before comparison; findings not re-reported this cycle",
			"cause", context.Cause(ctx))
	case gateMapUnusable:
		healthy = s.degradedSave(ctx, st, mapCache, "mapping-unusable")
		// Same feed_kept signal the other arms attach: an unusable map skips the feed
		// rebuild too, so a configured feed is serving its previous snapshot.
		s.log.Warn("mapping unusable; skipping comparison, copies kept as stored",
			"error", errs.mapping, "feed_kept", st.Policy.Switches.Configured())
		s.degrade("mapping-unusable")
	case gateSeaDexFailed:
		// The failure was already recorded and logged once by recordSeaDexFetch, so
		// this arm only owns the degraded save, the reason and the verdict.
		healthy = s.degradedSave(ctx, st, mapCache, reasonSeaDexFetchFailed)
		s.degrade(reasonSeaDexFetchFailed)
	case gateZeroEntries:
		st.Catalogue = nil
		healthy = s.degradedSave(ctx, st, mapCache, "seadex-zero-entries")
		// Same feed_kept signal: a zero-entries response skips the rebuild too, so a
		// configured feed is serving its previous snapshot.
		s.log.Warn("seadex returned zero entries; skipping comparison, copies kept as stored",
			"feed_kept", st.Policy.Switches.Configured())
		// A shutdown that landed after a nil-error zero-entry fetch did not
		// complete, so it sets no reason; the shutdown arm pre-empts only an
		// errored fetch.
		if ctx.Err() == nil {
			s.degrade("seadex-zero-entries")
		}
	}
	return true, healthy
}

// aniStats returns the AniList client's cumulative stats via the injected
// callback, or zero stats when none is wired (the daemon always wires it).
func (s *Scout) aniStats() AniListStats {
	if s.aniListStats == nil {
		return AniListStats{}
	}
	return s.aniListStats()
}

// loadState loads the stored state; ok is false when it cannot be read, and
// the pass then ends, since nothing it found could be saved. A load cut short
// by the shutdown is no fault: it returns an empty state, and the next
// context-aware stage reports the shutdown once at WARN.
func (s *Scout) loadState(ctx context.Context) (st State, ok bool) {
	return s.stateRead(ctx, s.store.Load)
}

func (s *Scout) stateRead(ctx context.Context, read func(context.Context) (State, error)) (st State, ok bool) {
	st, err := s.loadWith(ctx, read)
	switch {
	case err == nil:
		return st, true
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), ctx.Err() != nil:
		return State{}, true
	}
	s.storeUnread(err)
	return State{}, false
}

// storeUnread notes that the check ends because the store could not be read.
func (s *Scout) storeUnread(err error) {
	s.saveErr = err
	s.warnUnlogged("stored state not read; the check ends", err)
}

// degradedSave closes a pass that cannot establish its set, degraded by
// reason: it writes no catalogue, library or copy row, only the refreshed
// mapping cache with its refused tag and reason, the components it observed
// and its finish. It reports whether the save committed.
func (s *Scout) degradedSave(ctx context.Context, st *State, mapCache *mapping.Cache, reason string) bool {
	st.Catalogue = nil
	st.SkippedArrs, st.Listed, st.Read = libraryArrs(nil), nil, nil
	st.Mapping = *mapCache
	st.Finish = s.finishOf(passes.ResultDegraded, reason)
	st.Finish.Skipped = runSkips(s.skipped)
	return s.publish(ctx, st, nil)
}

// saveGrace bounds the detached shutdown retry, measured from the cancellation
// that triggered it - the SIGTERM at which the container stop grace itself
// starts. It stays inside Docker's default 10s stop grace. A SIGKILL mid-write
// leaves the store's last commit, so a missed save loses the pass's whole
// publish, its finish included: the next start closes the run interrupted and
// the next pass fetches and judges again.
const saveGrace = 5 * time.Second

// publish is the pass's publish: it saves st, its finish stamped with the
// pass's fetch time, and runs after once the save committed what the pass
// judged; a save that found the pass overtaken (State.Overtaken) runs none.
// A pass cancelled before its publish began saves nothing.
func (s *Scout) publish(ctx context.Context, st *State, after func()) bool {
	if !s.req.Publishing() {
		return false
	}
	if st.Finish != nil && !s.fetchAt.IsZero() {
		st.Finish.FetchAt = s.fetchAt
	}
	saved := s.save(ctx, st)
	s.overtaken = st.Overtaken
	if saved && after != nil && !st.Overtaken {
		after()
	}
	return saved
}

// save persists state, tolerating a shutdown mid-cycle. A store.Write the run
// context cancelled (SIGTERM during a redeploy) is retried once on a detached,
// briefly-bounded context, so the pass's publish survives the restart. A Save
// the store refuses after a failed Load is not retried and logs at WARN, as does any other failure the
// store did not log itself (warnUnlogged). It reports whether the save
// committed.
func (s *Scout) save(ctx context.Context, st *State) bool {
	st.Run = s.req
	if st.Observed.At.IsZero() {
		st.Observed.At = s.now()
	}
	if st.Observed.Prowlarr == nil {
		st.Observed.Prowlarr = s.calls.Snapshot()
	}
	err := s.store.Save(ctx, st)
	if err != nil {
		s.saveErr = err
	}
	if errors.Is(err, ErrSaveRefused) {
		s.log.Warn("state save refused; the last state load failed")
		return false
	}
	if err != nil && (errors.Is(err, context.Canceled) || ctx.Err() != nil) {
		// The container stop grace starts at the SIGTERM that cancelled ctx, so the
		// retry budget is anchored HERE rather than shortened by the first attempt.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveGrace)
		err = s.store.Save(dctx, st)
		cancel()
	}
	if err != nil {
		s.saveErr = err
		s.warnUnlogged("publish not stored", err)
		return false
	}
	return true
}

// warnUnlogged writes a store call's failure at WARN unless the store wrote
// its ERROR already (an unknown write, the stop after one, or a damaged file);
// the pass's own failure is its pass finished line.
func (c *core) warnUnlogged(msg string, err error) {
	if errors.Is(err, store.ErrUnknown) || errors.Is(err, store.ErrStopping) || errors.Is(err, store.ErrDamaged) {
		return
	}
	c.log.Warn(msg, "error", err)
}
