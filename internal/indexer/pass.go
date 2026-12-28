package indexer

import (
	"context"
	"log/slog"
	"strings"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// curationEvidence is what one pass holds about curation: the whole stored
// SeaDex catalogue with the pass's fetched entries merged in, tag-filtered,
// and the catalogue-wide warned-identity closure. Because it holds every
// occurrence of every curated key, a key absent from it has left SeaDex.
type curationEvidence struct {
	cur    map[string][]curatedRef
	byHash map[string][]curatedRef
	warned warnedSet
	kept   []seadex.Entry
}

// newEvidence builds the evidence for one pass over entries. The closure
// matters because warning identity is transitive across occurrences: SeaDex
// lists one release on two trackers with a shared info hash and the `broken`
// tag on one occurrence only, and filtering each torrent in isolation would
// journal the untagged twin.
func newEvidence(entries []seadex.Entry, tags tagfilter.Filter) *curationEvidence {
	kept, warned := splitCurationWarned(entries, tags)
	// The by-hash index is built beside the key-grouped one, over the SAME kept set,
	// so the RSS folds and the search projection see one owner set per identity.
	return &curationEvidence{kept: kept, cur: indexCurated(kept), byHash: indexCuratedByHash(kept), warned: warned}
}

// entries returns the evaluated entries, tag-filtered.
func (e *curationEvidence) entries() []seadex.Entry { return e.kept }

// filtered is the journal keys the tag policy excluded.
func (e *curationEvidence) filtered() map[string]struct{} { return e.warned.keys }

// refs is every curated occurrence of key, nil when SeaDex no longer
// curates it.
func (e *curationEvidence) refs(key string) []curatedRef { return e.cur[key] }

// census is the file-census verdict for every curated key.
func (e *curationEvidence) census() map[string]packCensus { return censusPacks(e.cur) }

// retracts reports whether a carried item shares a warned identity.
func (e *curationEvidence) retracts(it *journalItem) bool { return e.warned.retracts(it) }

// hashRefs returns the occurrences carrying one bare info hash, the identity
// signal a key-grouped index cannot see.
func (e *curationEvidence) hashRefs(hash string) []curatedRef { return e.byHash[hash] }

// ownership is the per-entry curation contribution the pass writes. It takes
// the entry-info lookup because each contribution carries its entry's TVDB
// id: the search render has no mapping access of its own.
func (e *curationEvidence) ownership(infoFor EntryInfoFunc) map[string][]ownedRelease {
	return ownershipOf(e.kept, infoFor)
}

// ownershipOf reads the PRESENT fact off the entries a pass evaluated: for each
// entry, the set of releases it contributes, with that entry's OWN isBest vote and
// its OWN TVDB id. Two entries listing the same torrent produce two owner records,
// which is what makes the cross-owner fold recomputable, a demotion representable,
// and a contested id detectable at the projection's fold.
func ownershipOf(entries []seadex.Entry, infoFor EntryInfoFunc) map[string][]ownedRelease {
	out := make(map[string][]ownedRelease, len(entries))
	for i := range entries {
		id := ownerKey(entries[i].AniListID)
		info := infoFor(entries[i].AniListID)
		torrents := entries[i].Torrents
		for j := range torrents {
			t := &torrents[j]
			r := ownedRelease{
				Key:     trackerKey(t.Tracker, t.URL),
				Hash:    validInfoHash(t.InfoHash),
				TvdbID:  info.TvdbID,
				IsBest:  t.IsBest,
				NonFilm: info.Kind != KindMovie,
			}
			var first, last int
			r.SonarrTitle, first, last, _ = offerTwin(t, &info)
			// Only a special is catalogued: answerSpecial serves season-0
			// searches, and a positive-season item answers none.
			if r.SonarrTitle != "" && info.TwinSeason == 0 {
				r.TwinFirst, r.TwinLast = first, last
				r.TwinSeries, r.URL, r.Size = strings.TrimSpace(info.SeriesTitle), classify.PublishURL(t), payload.TotalSize(t.Files)
			}
			if r.Key == "" && r.Hash == "" {
				// Nothing a search can match on, so nothing to own.
				continue
			}
			out[id] = append(out[id], r)
		}
		if _, present := out[id]; !present {
			// An entry evaluated down to nothing still has to APPEAR in the evaluated
			// set, so upsertOwners can clear a contribution that is no longer curated.
			out[id] = nil
		}
	}
	return out
}

// pass builds one pass over prev from entries, the whole catalogue, running
// the title harvest when harvest is set.
func (w *FeedWriter) pass(ctx context.Context, prev *feedState, entries []seadex.Entry, info FeedInfo, harvest bool) *Publication {
	infoFor := entryInfoFunc(info.Entry)
	cfg := w.wire.ups.Live()
	p := &Publication{
		w: w, cfg: cfg, inputEntries: len(entries), forfeited: map[string]bool{}, infoFor: infoFor,
		entries: entries, info: info, gen: prev.gen,
	}
	ev := newEvidence(entries, info.Tags)
	p.offerings = (&journalPass{w: w, cfg: cfg, ev: ev, infoFor: infoFor}).offerings()
	p.ev, p.baseline, p.now = ev, prev.baseline, w.now()
	writes := passWrites{
		evaluated: ev.ownership(infoFor),
		titles:    prev.titles,
		cursor:    prev.cursor,
		published: map[string]bool{},
	}

	if prev.baseline {
		// The whole current curation set is FORFEITED into the publication log
		// and the journal starts empty, growing only from genuinely new
		// curation: backfill is search's job.
		writes.published = baselinePublications(ev.entries())
		writes.titles = map[string]string{}
	} else {
		pass := &journalPass{
			w: w, cfg: cfg, ev: ev, published: prev.published, publish: writes.published,
			infoFor: infoFor, js: &p.js, now: p.now, forfeited: p.forfeited,
		}
		// The file-census pack verdict per journal key, so applyTitles can tell
		// when a harvested title contradicts the payload it names. A de-curated
		// key has no census entry and keeps the title the app already serves.
		census := ev.census()
		// Carry BOTH journals regardless of configuration: a tracker's off switch must
		// be reversible.
		carriedNyaa := pass.carryJournal(prev.nyaaFeed, upstreamNyaa)
		carriedAB := pass.carryJournal(prev.abFeed, upstreamAB)
		// newJournalItem returns early for an unconfigured tracker, so an off
		// tracker's journal shrinks but never grows.
		newNyaa, newAB := pass.growJournal(ev.entries())
		carriedNyaa = append(carriedNyaa, newNyaa...)
		carriedAB = append(carriedAB, newAB...)
		writes.nyaa, writes.ab = carriedNyaa, carriedAB

		feeds := map[string][]journalItem{upstreamNyaa: writes.nyaa, upstreamAB: writes.ab}
		if harvest {
			// The Prowlarr title harvest is rate-paced and rotates over the whole
			// journal, so only a full check runs it.
			hs, cursor := w.harvest.harvestTitles(ctx, w.wire.upstreams(cfg), feeds, writes.titles, infoFor, prev.cursor)
			writes.cursor = cursor
			p.js.harvest = hs
		} else {
			// The other three harvest counters are ACTIONS, so a pass that harvests
			// nothing reports true zeros.
			p.js.harvest.pending = syntheticCount(feeds, writes.titles)
		}
		// ONE audit value across both feeds, so its onset latch is per PASS.
		audit := titleAudit{census: census, report: w.packDisagreementReporter()}
		applyTitles(writes.nyaa, writes.titles, audit)
		applyTitles(writes.ab, writes.titles, audit)
	}

	// The reader serves the stored order with no sort of its own, and an arr walking an RSS feed stops at the first
	// item older than its last sync - so a new item appended at the tail is
	// unreachable.
	writes.nyaa, writes.ab = sortFeed(writes.nyaa), sortFeed(writes.ab)
	writes.titles = retainTitles(writes.titles, writes.nyaa, writes.ab)
	p.published = writes.published
	p.snap = buildSnapshot(prev, &writes)
	p.offered = p.offers()
	return p
}

// committed runs once the pass's writes are durable: a refused write leaves
// the previous journal served, and a key still in it must stay reported.
func (p *Publication) committed() {
	p.w.retainPackWarned(p.snap.NyaaFeed, p.snap.ABFeed)
}

// queueLines queues on tx feed published for a publish that added
// items or forfeited identities, and the journal counters as a DEBUG
// diagnostic for every pass.
func (p *Publication) queueLines(tx *store.Tx) {
	w, js, snap, now := p.w, &p.js, &p.snap, p.now
	forfeited := p.forfeitedCount()
	if js.added > 0 || forfeited > 0 {
		tx.LineTo(w.log, slog.LevelInfo, "feed published",
			"nyaa_new", js.added-js.addedAB, "ab_new", js.addedAB,
			"ab_held", js.abSkippedNoPasskey, "forfeited", forfeited)
	}
	tx.LineTo(w.log, slog.LevelDebug, "feed journal counts",
		"input_entries", p.inputEntries, "curated_entries", len(p.ev.entries()),
		"owners", len(snap.Owners),
		"nyaa_feed", servedCount(snap.NyaaFeed, now), "ab_feed", servedCount(snap.ABFeed, now),
		"warned_excluded", len(p.ev.filtered()),
		"journal_new", js.added, "journal_pruned", js.pruned, "journal_dropped", js.dropped,
		"journal_warned_dropped", js.warned,
		"journal_stored_decurated", js.storedDecurated,
		"journal_stored_unrenderable", js.storedUnrenderable,
		"journal_clock_rebased", js.rebased,
		"skipped_unresolvable", js.unresolvable,
		"ab_releases_skipped", js.abSkippedNoPasskey,
		"published", len(snap.Published),
		"harvest_queries", js.harvest.queries, "harvest_matched", js.harvest.matched,
		"harvest_rejected", js.harvest.rejected, "harvest_pending", js.harvest.pending)
	if js.abSkippedNoPasskey > 0 && p.cfg.Enabled(upstreamAB) {
		// The nudge fires on BOTH paths so the operator learns why the AB feed is
		// empty from the pass that met the releases. Nothing is published for a
		// release the app could not hand an arr, so the count is recoverable: the
		// releases journal as new once the passkey arrives.
		tx.LineTo(w.log, slog.LevelWarn, "ab RSS feed empty of grabbable links: set indexer.ab_passkey to serve AnimeBytes releases",
			"ab_releases_skipped", js.abSkippedNoPasskey)
	}
}
