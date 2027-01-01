package scout

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/trackerlink"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The kept reasons a publish writes.
const (
	keptAniListFailed = "anilist_failed"
	keptWalkPartial   = "walk_partial"
)

// Judgement is the view half of one publish: the copies a pass judged, the
// copies it judged on incomplete evidence, and what it may delete.
type Judgement struct {
	Now    time.Time
	Copies map[view.Key]view.Copy
	// Kept turns each named copy's judged row kept with its reason; a copy
	// with no row gets none.
	Kept map[view.Key]string
	// KeptIDs keeps every copy of each AniList id, as Kept does.
	KeptIDs map[int]string
	// Stand names the arrs whose stored copies stay when Prune deletes.
	Stand map[string]bool
	// notPlaced names the copies of a series in another episode order that
	// their translation did not place.
	notPlaced map[view.Key]bool
	// Ignore is the ignore set of the filters the judgement was made
	// under, which the alert ledger's firing set leaves out.
	Ignore map[int]struct{}
	// Build is the judgement build view_meta records, with the filters' tag
	// and the override set's version the judgement was made under.
	Build            string
	FiltersTag       string
	OverridesVersion uint64
	// Prune deletes every stored copy that Copies does not name and holds
	// does not keep.
	Prune bool
	// Sweep deletes, after the copy writes, every dismissal that no longer
	// stands, but for one whose copy is absent while holds keeps it; only a
	// full check's publish sets it.
	Sweep bool
}

// judgeInputs is what a judgement reads: the copies' matches and their
// comparison, over the library and catalogue they were made from.
type judgeInputs struct {
	Result *match.Result
	// Library is the library the matches were made over; nil judges no
	// copy SeaDex does not list.
	Library *library.Snapshot
	Index   *mapping.Index
	// Listed is every AniList id the catalogue lists.
	Listed map[int]bool
	Build  string
	Now    time.Time
	// StaleAt, when set, is the fetch time of the stored catalogue the
	// copies were judged against because this pass's fetch failed.
	StaleAt  time.Time
	Outcomes []compare.Outcome
	// FeedConfigured says a Torznab feed is served, so each copy's releases
	// name their feed item keys.
	FeedConfigured bool
}

// judge builds the judgement of in: each in-library match's verdict and
// action, each hidden copy, and with a library each not_on_seadex copy,
// keyed by every AniList id the mapping routes to that item and the
// catalogue does not list. A copy whose evidence is incomplete is kept.
func judge(a *audit.Auditor, in *judgeInputs) *Judgement {
	j := &Judgement{
		Now: in.Now, Build: in.Build, Copies: map[view.Key]view.Copy{}, Kept: map[view.Key]string{}, KeptIDs: map[int]string{},
	}
	for id := range in.Result.IncompleteIDs {
		j.KeptIDs[id] = keptAniListFailed
	}
	uncovered := j.judgeMatches(a.Verdicts(in.Result.Matches, in.Library, in.Index), in)
	for i := range in.Result.Hidden {
		h := &in.Result.Hidden[i]
		k := view.Key{Arr: h.Arr, AniListID: h.AniListID}
		if _, judged := j.Copies[k]; !judged {
			j.Copies[k] = view.Copy{Shape: view.ShapeHidden, HiddenReason: string(h.Reason), Title: h.Item.Title, Year: h.Item.Year, Item: h.Item.ArrID}
		}
	}
	if len(uncovered) > 0 {
		j.judgeNotListed(uncovered, routedIDs(in.Index), in.Listed)
	}
	return j
}

// judgeMatches adds the copy of each matched verdict and returns the
// verdicts of the items no match covers.
func (j *Judgement) judgeMatches(verdicts []audit.CopyVerdict, in *judgeInputs) (uncovered []*audit.CopyVerdict) {
	outcomes := make(map[view.Key]*compare.Outcome, len(in.Outcomes))
	for i := range in.Outcomes {
		o := &in.Outcomes[i]
		outcomes[view.Key{Arr: o.Arr, AniListID: o.AniListID}] = o
	}
	for i := range verdicts {
		cv := &verdicts[i]
		if cv.Match == nil {
			uncovered = append(uncovered, cv)
			continue
		}
		k := view.Key{Arr: cv.Match.Arr, AniListID: cv.Match.Entry.AniListID}
		if partial(cv.Match) {
			j.Kept[k] = keptWalkPartial
			continue
		}
		c := judgedCopy(cv, outcomes[k])
		if notPlaced(cv.Translated) {
			j.markNotPlaced(k)
		}
		c.Judged.Releases = feedReleases(cv.Match, in.FeedConfigured)
		if !in.StaleAt.IsZero() {
			c.Judged.StaleInputs = store.MillisOf(in.StaleAt)
		}
		j.Copies[k] = c
	}
	return uncovered
}

func (j *Judgement) markNotPlaced(k view.Key) {
	if j.notPlaced == nil {
		j.notPlaced = map[view.Key]bool{}
	}
	j.notPlaced[k] = true
}

// judgeNotListed adds a not_on_seadex copy of each uncovered item at every
// AniList id the mapping routes to it and the catalogue does not list.
func (j *Judgement) judgeNotListed(uncovered []*audit.CopyVerdict, r routes, listed map[int]bool) {
	for _, cv := range uncovered {
		for _, id := range r.of(cv.Item) {
			k := view.Key{Arr: cv.Item.Arr, AniListID: id}
			if _, taken := j.Copies[k]; taken || listed[id] || j.Kept[k] != "" {
				continue
			}
			if !cv.Item.Comparable() {
				j.Kept[k] = keptWalkPartial
				continue
			}
			j.Copies[k] = notListedCopy(cv)
		}
	}
}

// partial reports whether m's copy is judged on files the walk could not
// read (align.FilesUnknown), or its season-0 files for an entry placed there.
// A copy align withholds needs no file and is judged.
func partial(m *match.Match) bool {
	if align.Withholding(m.Item, m.AlignEntry()) != align.WithheldNone {
		return false
	}
	return align.FilesUnknown(m.Item, m.AlignEntry()) || m.SpecialsUnknown()
}

// feedReleases is each release m's entry lists with SeaDex's best mark and,
// when a feed is served, its feed item key. The releases are recorded with
// no feed too, because the alert ledger decides a finding's key gone from
// its copy's best releases.
func feedReleases(m *match.Match, feedServed bool) []view.FeedRelease {
	var out []view.FeedRelease
	seen := map[string]int{}
	for i := range m.Entry.Torrents {
		t := &m.Entry.Torrents[i]
		id := finding.ReleaseIdentity(t.InfoHash, t.URL)
		if at, ok := seen[id]; ok {
			out[at].Best = out[at].Best || t.IsBest
			continue
		}
		seen[id] = len(out)
		rel := view.FeedRelease{Release: id, Best: t.IsBest}
		if feedServed {
			rel.Item = indexer.ItemKey(t)
		}
		out = append(out, rel)
	}
	return out
}

func judgedCopy(cv *audit.CopyVerdict, o *compare.Outcome) view.Copy {
	m, it := cv.Match, cv.Item
	j := view.Judged{
		Verdict: string(cv.Verdict), Qualifier: string(cv.Qualifier), Withheld: cv.Withheld.String(),
		Action: string(wire.ActionNoneNotJudged), MatchedBy: matchedBy(m),
		Holds: holds(cv),
		Scope: scopeOf(cv), BySize: cv.BySize, Monitored: cv.Monitored,
	}
	if cv.Verdict == audit.VerdictUnattributed {
		j.PlaceCause = string(wire.PlaceNotPlaced)
	}
	if t := cv.Translated; t != nil {
		j.Numbering = t.Numbering.String()
		if t.Cause != align.Placed {
			j.PlaceCause = t.Cause.String()
		}
	}
	if it.Order != nil {
		j.OrderType, j.OrderName = it.Order.Type, it.Order.Name
		j.Aired = episodesAt(m.Placements, func(p mapping.Placement) view.Episode {
			return view.Episode{Season: p.Season, Episode: p.Episode}
		})
	}
	if cv.Withheld == align.WithheldAniList {
		j.SeriesAniListIDs = slices.Clone(it.AniListIDs)
	}
	bests := bestIdentities(&m.Entry)
	if o != nil {
		j.Action, j.ActionReason, j.Filter = o.Code(), string(o.NotJudged), string(o.Filter)
		j.Offers, j.HiddenAnimeBytes, j.Approx = offers(o.Options), o.HiddenBests, o.Approx
		if f := o.Finding; f != nil {
			j.Finding, j.Tier, j.Headline = finding.Identity(f), string(f.Tier), headline(f)
		}
		for i := range o.Unplaced {
			j.Unplaced = append(j.Unplaced, headline(&o.Unplaced[i]))
		}
	}
	if j.Finding != "" || len(bests) > 0 {
		j.ReleaseKey = finding.ReleaseKey(bests)
	}
	return view.Copy{Shape: view.ShapeJudged, Title: it.Title, Year: it.Year, Item: it.ArrID, Judged: j}
}

// headline is the torrent f recommends, zero when f names none.
func headline(f *compare.Finding) view.Headline {
	h := finding.Headline(f)
	if h == "" {
		return view.Headline{}
	}
	out := view.Headline{
		Release: h, URL: f.TorrentURL, Link: f.ReleaseURL, Tracker: f.Tracker,
		Group: f.RecommendedGroup, Revision: f.HeadlineRevision.String(),
		Resolution: f.Resolution, DualAudio: f.DualAudio, Bytes: f.ReleaseBytes, CurrentBytes: f.CurrentBytes,
	}
	if f.Kind != release.KindUnknown {
		out.Kind = string(f.Kind)
	}
	return out
}

// scopeOf is the scope cv was judged on: an episodes scope's episodes, and
// for a copy its translation did not place, how many of its aired episodes
// the series' order holds.
func scopeOf(cv *audit.CopyVerdict) view.Scope {
	sc := view.Scope{Kind: cv.Scope.String(), Season: cv.Season}
	if cv.Scope == align.ScopeEpisodes {
		at := func(p align.Pair) view.Episode { return view.Episode{Season: p.Season, Episode: p.Episode} }
		sc.Episodes, sc.Missing = episodesAt(cv.Pairs, at), episodesAt(cv.Missing, at)
	}
	if t := cv.Translated; notPlaced(t) {
		sc.Of, sc.Placed = t.Total, t.Found
	}
	return sc
}

func notPlaced(t *align.Translation) bool { return t != nil && t.Cause != align.Placed }

func episodesAt[T any](in []T, at func(T) view.Episode) []view.Episode {
	if len(in) == 0 {
		return nil
	}
	out := make([]view.Episode, len(in))
	for i, v := range in {
		out[i] = at(v)
	}
	return out
}

func notListedCopy(cv *audit.CopyVerdict) view.Copy {
	it := cv.Item
	return view.Copy{
		Shape: view.ShapeJudged, Title: it.Title, Year: it.Year, Item: it.ArrID,
		Judged: view.Judged{
			Verdict: string(cv.Verdict), Action: string(wire.ActionNoneNotJudged),
			Holds: holds(cv), Scope: view.Scope{Kind: cv.Scope.String()}, Monitored: cv.Monitored,
		},
	}
}

func matchedBy(m *match.Match) string {
	if m.Source == match.SourceID {
		return "mapping"
	}
	return string(m.Source)
}

// holds is what cv's item holds in the unit cv judged (audit.CopyVerdict's
// Held): its groups, their newest revision, its size, its episodes with a
// file and the item's specials, each marked unknown when the walk did not
// read it. A withheld verdict, or a copy its translation did not place,
// judged no unit, so it records only the groups.
func holds(cv *audit.CopyVerdict) view.Holds {
	it := cv.Item
	h := view.Holds{Groups: slices.Clone(cv.Groups)}
	if !it.Comparable() || cv.Withheld != align.WithheldNone || notPlaced(cv.Translated) {
		return h
	}
	if r := release.NewestRevision(slices.Collect(maps.Values(cv.Held.Revisions))...); r.Known() {
		h.Revision = r.String()
	}
	if cv.Listed.Known() {
		h.NewestRevision = cv.Listed.String()
	}
	h.Bytes, h.BytesKnown = heldBytes(it, &cv.Held)
	if cv.Scope != align.ScopeMovie && cv.Scope != align.ScopeOffered {
		h.Episodes, h.EpisodesKnown = cv.Held.EpisodesWithFile(it)
	}
	if it.Arr == library.ArrSonarr && !it.SpecialsUnknown() {
		h.SpecialsKnown = true
		for _, e := range it.Specials {
			if e.HasFile {
				h.Specials++
			}
		}
	}
	return h
}

// heldBytes is the size of the files held names on it, false when a file's
// size or which files the unit holds is unknown. An arr decodes an absent
// size as 0.
func heldBytes(it *library.Item, held *align.Held) (int64, bool) {
	files, ok := held.Files(it)
	if !ok {
		return 0, false
	}
	var total int64
	for _, id := range files {
		n := it.FileBytes[id]
		if n <= 0 || n > math.MaxInt64-total {
			return 0, false
		}
		total += n
	}
	return total, true
}

func offers(options []compare.Option) []view.Offer {
	out := make([]view.Offer, 0, len(options))
	for i := range options {
		o := &options[i]
		out = append(out, view.Offer{
			Release: finding.ReleaseIdentity(o.Torrent.InfoHash, o.Torrent.URL),
			Group:   o.Group, Tracker: o.Tracker, URL: o.URL, Bytes: o.Bytes, CurrentBytes: o.CurrentBytes, Pos: i, Best: o.Best, Notes: releaseNotes(o),
		})
	}
	return out
}

// releaseNotes is what the owner is told of o, in the order of the notes' values. A refused
// address stands before unobtainable, which it explains.
func releaseNotes(o *compare.Option) []wire.ReleaseNote {
	_, refusal := classify.PublishRefusal(o.Torrent)
	var out []wire.ReleaseNote
	for _, n := range []struct {
		note wire.ReleaseNote
		on   bool
	}{
		{wire.NoteBroken, classify.Tagged(o.Torrent.Tags, "broken")},
		{wire.NoteIncomplete, classify.Tagged(o.Torrent.Tags, "incomplete")},
		{wire.NoteURLError, refusal == trackerlink.RefusalUnvouchableURL},
		{wire.NoteUnknownTracker, refusal == trackerlink.RefusalUnknownTracker},
		{wire.NoteUnobtainable, !o.Obtainable},
		{wire.NoteFiltered, o.Filtered},
	} {
		if n.on {
			out = append(out, n.note)
		}
	}
	return out
}

// bestIdentities are the release identities of every best e lists.
func bestIdentities(e *seadex.Entry) []string {
	var ids []string
	for i := range e.Torrents {
		if t := &e.Torrents[i]; t.IsBest {
			ids = append(ids, finding.ReleaseIdentity(t.InfoHash, t.URL))
		}
	}
	return ids
}

// routes maps each arr id to the AniList ids whose mapping record routes to
// it. A special's record routes no copy SeaDex does not list.
type routes struct {
	tvdb map[int][]int
	tmdb map[int][]int
}

func routedIDs(idx *mapping.Index) routes {
	r := routes{tvdb: map[int][]int{}, tmdb: map[int][]int{}}
	idx.ForEachRecord(func(rec mapping.Record) {
		if rec.SonarrRoute() && !rec.SonarrSpecial() {
			r.tvdb[rec.TvdbID] = append(r.tvdb[rec.TvdbID], rec.AniListID)
		}
		for _, id := range rec.TmdbMovies {
			r.tmdb[id] = append(r.tmdb[id], rec.AniListID)
		}
	})
	return r
}

func (r routes) of(it *library.Item) []int {
	var ids []int
	switch it.Arr {
	case library.ArrSonarr:
		ids = r.tvdb[it.TvdbID]
	case library.ArrRadarr:
		ids = r.tmdb[it.TmdbID]
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
}

// listedIDs is every AniList id entries lists.
func listedIDs(entries []seadex.Entry) map[int]bool {
	out := make(map[int]bool, len(entries))
	for i := range entries {
		out[entries[i].AniListID] = true
	}
	return out
}

// written is what one judgement write did: whether it was a baseline, a
// publish into an empty view, the copy rows it wrote or deleted, the copies
// it deleted, and the copies whose state changed.
type written struct {
	changed  int
	removed  int
	states   int
	baseline bool
}

func (w *written) add(ch view.Change) {
	if ch.Wrote {
		w.changed++
	}
	if ch.StateChanged {
		w.states++
	}
}

// copyWriter is how scout writes the copies: each Put and Delete is
// remembered for the one alert ledger call that write ends with (gate).
type copyWriter struct {
	v       *view.Tables
	alerts  *AlertLedger
	touched map[view.Key]bool
}

func (cw copyWriter) put(tx *store.Tx, k view.Key, c *view.Copy, o view.PutOptions) (view.Change, error) {
	cw.touched[k] = true
	return cw.v.Put(tx, k, c, o)
}

func (cw copyWriter) delete(tx *store.Tx, k view.Key) (view.Change, error) {
	cw.touched[k] = true
	return cw.v.Delete(tx, k)
}

// gate hands every copy cw put or deleted to the alert ledger's Gate in one
// call, so a baseline publish logs one baselined line. s carries the time
// and the ignore set; gate sets its Copies.
func (cw copyWriter) gate(tx *store.Tx, s AlertScope) error {
	if cw.alerts == nil || cw.alerts.Gate == nil {
		return nil
	}
	s.Copies = slices.SortedFunc(maps.Keys(cw.touched), compareKeys)
	return cw.alerts.Gate(tx, s)
}

// writeJudgement writes j through cw in tx and reports what it wrote. A
// copy that becomes kept is kept from keptFrom, the finish of the run that
// judged its body.
func writeJudgement(tx *store.Tx, cw copyWriter, j *Judgement, keptFrom time.Time) (written, error) {
	var w written
	v := cw.v
	empty, err := v.Empty(tx.Read())
	if err != nil {
		return w, err
	}
	w.baseline = empty
	o := view.PutOptions{Now: j.Now, Baseline: empty}
	kept, err := keptKeys(tx, v, j)
	if err != nil {
		return w, err
	}
	if err := putCopies(tx, cw, j, kept, o, &w); err != nil {
		return w, err
	}
	if empty {
		tx.Log().Info("library.copies.baselined", "copies", len(j.Copies))
	}
	for _, k := range slices.SortedFunc(maps.Keys(kept), compareKeys) {
		if err := keep(tx, cw, k, kept[k], keptFrom, o, &w); err != nil {
			return w, err
		}
	}
	if err := v.PutMeta(tx, j.meta()); err != nil {
		return w, err
	}
	if j.Prune {
		if err := prune(tx, cw, j, &w); err != nil {
			return w, err
		}
	}
	return w, nil
}

// meta is the view_meta row j's write records.
func (j *Judgement) meta() *view.Meta {
	return &view.Meta{Build: j.Build, Overrides: j.OverridesVersion, Filters: j.FiltersTag}
}

// putCopies writes each judged or hidden copy of j that kept does not name.
func putCopies(tx *store.Tx, cw copyWriter, j *Judgement, kept map[view.Key]string, o view.PutOptions, w *written) error {
	for _, k := range slices.SortedFunc(maps.Keys(j.Copies), compareKeys) {
		if _, ok := kept[k]; ok {
			continue
		}
		c := j.Copies[k]
		ch, err := cw.put(tx, k, &c, o)
		if err != nil {
			return err
		}
		w.add(ch)
		if j.notPlaced[k] {
			tx.Log().Info("library.copy.unplaced", "anilist_id", k.AniListID, "arr", k.Arr, "title", logattr.Text(c.Title),
				"place_cause", c.Judged.PlaceCause, "order", logattr.Text(c.Judged.OrderName), "order_type", logattr.Text(c.Judged.OrderType))
		}
	}
	return nil
}

// keptKeys is j.Kept plus every stored copy of each j.KeptIDs id.
func keptKeys(tx *store.Tx, v *view.Tables, j *Judgement) (map[view.Key]string, error) {
	kept := maps.Clone(j.Kept)
	for id, reason := range j.KeptIDs {
		copies, err := v.Entry(tx.Read(), id)
		if err != nil {
			return nil, err
		}
		for k := range copies {
			if _, ok := kept[k]; !ok {
				kept[k] = reason
			}
		}
	}
	return kept, nil
}

// holds reports whether j keeps k's stored copy without judging it: k or
// its AniList id is kept, or its arr stands. The prune and the dismissal
// sweep both decide by it, so the sweep never ends the dismissal of an
// absent copy the prune would have kept.
func (j *Judgement) holds(k view.Key) bool {
	_, kept := j.Kept[k]
	_, keptID := j.KeptIDs[k.AniListID]
	return kept || keptID || j.Stand[k.Arr]
}

// prune deletes every stored copy j neither judged nor holds.
func prune(tx *store.Tx, cw copyWriter, j *Judgement, w *written) error {
	var gone []view.Key
	err := cw.v.Each(tx.Read(), func(k view.Key, _ *view.Copy) bool {
		if _, judged := j.Copies[k]; !judged && !j.holds(k) {
			gone = append(gone, k)
		}
		return true
	})
	if err != nil {
		return err
	}
	for _, k := range gone {
		ch, err := cw.delete(tx, k)
		if err != nil {
			return err
		}
		w.add(ch)
		w.removed++
	}
	return nil
}

// keep turns k's judged row kept for reason from keptFrom; a hidden or kept
// row, or no row, stays as it is.
func keep(tx *store.Tx, cw copyWriter, k view.Key, reason string, keptFrom time.Time, o view.PutOptions, w *written) error {
	c, found, err := cw.v.Get(tx.Read(), k)
	if err != nil || !found || c.Shape != view.ShapeJudged {
		return err
	}
	c.Shape, c.KeptReason, c.KeptFrom = view.ShapeKept, reason, keptFrom
	ch, err := cw.put(tx, k, &c, o)
	w.add(ch)
	return err
}

func compareKeys(a, b view.Key) int {
	return cmp.Or(cmp.Compare(a.Arr, b.Arr), cmp.Compare(a.AniListID, b.AniListID))
}
