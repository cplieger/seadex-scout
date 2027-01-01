package scout

import (
	"context"
	"errors"
	"time"

	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The TICK: one bounded recent-changes pass, the quick check. Run (report.go)
// runs it; everything specific to the cheap path lives here.

// The tick's window and its two wedge diagnostics.
const (
	// changeWindow is how far back a tick looks. It is deliberately much wider
	// than the tick interval: the window is the only thing that recovers a missed
	// tick, a restart, or a small clock skew, and a wider window costs bytes
	// proportional to the upstream's change RATE, not to its size.
	changeWindow = 48 * time.Hour

	// coverageSkew is how far this host's clock may stand apart from the one that
	// stamps SeaDex's changes, and more than one fetch of the whole list takes.
	coverageSkew = time.Hour

	// frozenFastPathTolerance is how long the fast path may stay frozen before
	// SeaDex turns Failing: a frozen fast path means no new RSS items and no new
	// findings, with only the reconcile still working. It is the tolerance BOTH
	// latches use; the unreachable one is the tick's half of the persisted
	// SeadexFailures streak, which advances only inside a reconcile.
	frozenFastPathTolerance = 2 * time.Hour

	// minLatchTicks is the floor latchTicks applies, so one blip is always
	// tolerated however long the interval is.
	minLatchTicks = 2
)

// latchTicks converts frozenFastPathTolerance into the number of CONSECUTIVE
// ticks that span it at this loop's own interval, floored at minLatchTicks so one
// blip is always tolerated. Raw iteration counts only meant what they claimed at
// the 15m default: the quick-check interval is accepted up to 30 days, so an 8-tick "2h"
// latch is 24h at a 3h interval. A trigger-only cadence (no interval) takes
// the floor.
func (s *Scout) latchTicks() int {
	if s.pollInterval <= 0 {
		return minLatchTicks
	}
	return max(minLatchTicks, int(frozenFastPathTolerance/s.pollInterval))
}

// tick runs one bounded recent-changes pass. It is healthy whenever it completed,
// including when it found nothing: an empty window is a successful tick.
// Every exit that RAN reports its degraded reason, if any; a tick a SHUTDOWN
// cancelled reports none and publishes nothing, because its truncated match
// set would judge entries it never evaluated.
// It costs one ~88-byte probe plus one small window fetch, walks no arr, touches
// no search curation index, and ADVANCES the feed rather than rebuilding it.
func (s *Scout) tick(ctx context.Context) bool {
	since := s.now().Add(-changeWindow)
	s.req.Reached(passes.PhaseProbing)
	count, err := s.seadex.CountWindow(ctx, since)
	if err != nil {
		if ctx.Err() != nil {
			// A redeploy cancelled the probe. The CAUSE is the shutdown, not SeaDex;
			// the outcome decides every effect that follows from it.
			return s.tickInterrupted(ctx, "during the change probe")
		}
		// A failed probe is a failed tick, and the fault is the upstream's.
		return s.tickUnreadableUpstream(ctx,
			"the probe for changes failed; this quick check is skipped", "probe-failed", err, nil, nil)
	}
	if !s.ready {
		// No full check has judged the library in this process yet, so a tick
		// publishes nothing. The probe tells the next full check that SeaDex answers.
		s.resetUnreachable()
		s.degrade("awaiting-first-reconcile")
		return true
	}
	switch {
	case count == 0:
		s.resetOversize()
		s.resetUnreachable()
		// A complete tick: the probe answered, and the answer was "nothing".
		return true
	case count >= seadexapi.MaxWindowEntries:
		// This EXIT's own evidence settles the other counter: the probe read the
		// upstream, and the answer was not empty.
		s.resetUnreachable()
		return s.tickOversizeWindow(ctx, count)
	}
	// Not an exit: the tick continues into a window fetch, so only the counter that
	// measures upstream STATE is settled here. Reachability is not established
	// until that fetch returns, and resetting unreachableRun here would cancel the
	// increment the same tick's fetch failure makes.
	s.resetOversize()
	return s.tickChanged(ctx, since)
}

// tickInterrupted closes a tick a shutdown cancelled - CAUSE: shutdown. No
// streak advances, because a redeploy is not an upstream fault, and nothing it
// fetched is stored. It sets no degraded reason, because it did not
// complete. Always healthy.
func (s *Scout) tickInterrupted(ctx context.Context, stage string) bool {
	s.log.Warn("scan.pass.interrupted", "detail", "the end of seadex-scout came "+stage, "cause", context.Cause(ctx))
	return true
}

// tickUnreadableUpstream closes a tick that could not read SeaDex at either of
// its two reads - CAUSE: upstream fault. It advances the fast path's own
// unreachability streak (the tick-cadence half of the persisted SeadexFailures
// streak), persists what the pass had learned, and degrades the pass.
func (s *Scout) tickUnreadableUpstream(ctx context.Context, detail, reason string, err error, st *State, mapCache *mapping.Cache) bool {
	s.unreachableRun++
	s.lacks(true, passes.MissingSeaDex)
	s.unreachableCall = callfail.Of(err)
	s.warnUnreachableUpstream(detail, err)
	return s.closeDegradedTick(ctx, reason, st, mapCache)
}

// tickOversizeWindow closes a tick whose window is too large to fetch - CAUSE:
// upstream fault, the second one the fast path has. It advances the oversize
// streak rather than the unreachability one because the two have different
// remedies, has nothing to persist (this exit precedes the state load), and
// degrades the pass.
func (s *Scout) tickOversizeWindow(ctx context.Context, count int) bool {
	s.oversizeRun++
	s.warnOversizeWindow(count)
	return s.closeDegradedTick(ctx, "window-oversize", nil, nil)
}

// tickMappingUnusable closes a tick with no usable mapping index - CAUSE: mapping
// unusable. No upstream streak advances, the refreshed cache IS persisted with
// its refused tag and reason, and the line carries reason=mapping-unusable.
// Nothing can be matched without an index, so a compare would report an empty
// finding set for entries that may well be misaligned. The feed advance is
// skipped for the same reason rebuildFeed skips it, so the caller gates first.
func (s *Scout) tickMappingUnusable(ctx context.Context, mapErr error, st *State, mapCache *mapping.Cache) bool {
	s.log.Warn("scan.comparison.skipped", "detail", "the map of the anime is unusable; the copies stay as stored", "reason", reasonMappingUnusable,
		"error", logSafeUpstreamError(mapErr))
	return s.closeDegradedTick(ctx, reasonMappingUnusable, st, mapCache)
}

// closeDegradedTick is the shared tail of the three degraded CAUSES above, and
// is reached only through them: it persists what the pass learned, then
// degrades the pass. It is healthy unless a save it attempted failed.
func (s *Scout) closeDegradedTick(ctx context.Context, reason string, st *State, mapCache *mapping.Cache) bool {
	s.saveTick(ctx, st, mapCache, nil)
	s.degrade(reason)
	return s.saveErr == nil
}

// warnUnreachableUpstream is the unreachable-upstream fault's diagnostic,
// with the streak tickUnreadableUpstream advanced.
func (s *Scout) warnUnreachableUpstream(detail string, err error) {
	s.log.Warn("seadex.changes.unread", "detail", detail, attrError, logSafeUpstreamError(err), "consecutive_unreachable_ticks", s.unreachableRun)
}

// resetUnreachable ends the fast path's unreachability streak; every site that
// observes a successful SeaDex read resets through it.
func (s *Scout) resetUnreachable() {
	s.unreachableRun = 0
}

// resetOversize is resetUnreachable's sibling for the oversize streak.
func (s *Scout) resetOversize() {
	s.oversizeRun = 0
}

// warnOversizeWindow reports a window too large to fetch. A clock running
// BEHIND widens every window the same way a bulk upstream edit does.
func (s *Scout) warnOversizeWindow(count int) {
	s.log.Warn("seadex.changes.too_many", "detail", "the next full check reads them",
		"window_entries", count, "max", seadexapi.MaxWindowEntries,
		"consecutive_oversize_ticks", s.oversizeRun, "window", changeWindow.String())
}

// tickChanged runs the tick's work once the probe has said there is something to
// do and that it fits: fetch the window, fold it into the feed (advanceFeed), and
// report the findings its entries produce. It compares against the CACHED
// library snapshot rather than walking the arrs, the whole reason a tick is
// cheap: a file that changed is the arr watch's to tell. A bulk upstream edit
// landing between the two requests can make the window multi-page after all, and
// the walk pages it rather than refusing evidence the upstream already sent.
func (s *Scout) tickChanged(ctx context.Context, since time.Time) bool {
	s.req.Reached(passes.PhaseCheckingMapping)
	st, ok := s.loadState(ctx)
	if !ok {
		return false
	}
	mapCache, idx, mapErr := s.loadMapping(ctx, &st)
	s.req.Reached(passes.PhaseFetchingWindow)
	entries, err := s.seadex.FetchEntries(ctx,
		seadexapi.Options{Mode: seadexapi.FetchWindow, Since: since})
	whole := !errors.Is(err, seadexapi.ErrNotWhole)
	if err != nil && whole {
		if ctx.Err() != nil {
			// A redeploy cancelled the fetch: the CAUSE is the shutdown, not
			// SeaDex. The symmetric sibling of the probe's arm in tick.
			return s.tickInterrupted(ctx, "during the change window fetch")
		}
		// The mapping load above may have accepted a new animap release; discarding
		// it forces the next tick to download the accepted mapping again.
		return s.tickUnreadableUpstream(ctx,
			"the changes could not be fetched; this quick check is skipped", "window-fetch-failed", err,
			&st, &mapCache)
	}
	// The fast path READ the upstream, so this is where its unreachability streak
	// ends - a reset at the probe would cancel this boundary's own increment.
	s.resetUnreachable()
	// What came is stored also when it is not all, since what is judged from it is: a
	// save of the settings judges again from the stored entries.
	covered := !since.After(st.CoveredAt.Add(-coverageSkew))
	st.Catalogue = &CatalogueFetch{FetchedAt: s.now(), Entries: entries, Window: true, Covers: whole && covered}
	if !mapUsable(mapErr) {
		// The gate runs BEFORE the feed advance deliberately; see
		// tickMappingUnusable for the rule and for all three of its effects.
		return s.tickMappingUnusable(ctx, mapErr, &st, &mapCache)
	}
	s.req.Reached(passes.PhaseAdvancingFeed)
	switch {
	case !whole:
		s.log.Warn("seadex.changes.cut", "detail", "SeaDex's changes did not come whole in one answer; the feed stays as it is", "entries", len(entries))
	case !covered && len(st.StoredCatalogue) > 0:
		s.log.Warn("seadex.changes.out_of_reach", "detail", "the stored SeaDex list is older than the quick check's window reaches; the feed stays as it is until a full check",
			"covered_until", st.CoveredAt, "window", changeWindow.String())
	default:
		s.advanceFeed(ctx, entries, idx, &st)
	}
	feedMemo := st.Memo
	s.req.Reached(passes.PhaseMatching)
	result := st.Policy.matcher(s.matcher).Match(ctx, entries, &st.Library, idx, st.Memo)
	if ctx.Err() != nil {
		// Match returns early on a cancellation, so the match set is truncated and
		// publishing it would resolve entries this tick never finished evaluating.
		// The memo still holds the lookups that DID resolve.
		return s.tickInterrupted(ctx, "before comparison")
	}
	f := &fetched{
		result: &result, idx: idx, entries: entries,
		snap: &st.Library, feed: st.Feed, feedLib: &st.Library, feedMemo: feedMemo,
	}
	var out judged
	st.Judge = func(ctx context.Context, r *store.ReadTx, pol *Policy, att *State) (err error) {
		if out, err = s.judgeFetched(ctx, r, pol, f); err != nil {
			return err
		}
		att.Judgement, att.Feed = out.j, out.feed
		return nil
	}
	st.Memo = result.Memo
	saved := s.saveTick(ctx, &st, &mapCache, nil)
	// The window always carries a catalogue to save, so a tick that stored
	// nothing failed.
	return saved
}

// saveTick persists what a tick learned - the window's catalogue entries, the
// refreshed mapping cache and the AniList memo - and only when it learned
// something. A tick performs no walk, so the library it saves is the one it
// loaded. A nil st or mapCache means the exit was reached before the state
// load, so persistence is vacuous. after runs once a save committed. It
// reports whether a save committed.
func (s *Scout) saveTick(ctx context.Context, st *State, mapCache *mapping.Cache, after func()) bool {
	if st == nil || mapCache == nil {
		return false
	}
	// A refused load always publishes, so the mapping rule re-reads the failed
	// run's age and turns Failing without another change.
	refused := st.Observed.Mapping != nil && st.Observed.Mapping.Refused
	if st.Catalogue == nil && st.Judge == nil && !st.Memo.Changed() && !refused && !mappingWorthPersisting(&st.Mapping, mapCache) {
		s.log.Debug("scan.quick_check.unchanged")
		return false
	}
	st.Mapping = *mapCache
	return s.publish(ctx, st, after)
}

// mappingWorthPersisting reports whether a refreshed mapping cache differs from
// the persisted one in a way a future load would miss: the release tag with the
// build that read it and a size, and the refused tag with its reason. The fetch timestamp is excluded:
// almost every tick finds the same release and a fresh timestamp, so comparing
// whole Cache values would persist on every tick.
func mappingWorthPersisting(prev, next *mapping.Cache) bool {
	return prev.Tag != next.Tag || prev.Build != next.Build ||
		len(prev.Records) != len(next.Records) ||
		prev.RefusedTag != next.RefusedTag ||
		prev.RefusedReason != next.RefusedReason
}
