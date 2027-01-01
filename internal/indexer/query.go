package indexer

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/keyenc"
)

const (
	// maxItems caps a rendered feed as a safety bound. It evicts from the RENDERED
	// view only: the persisted journal is bounded by age alone, and Torznab paging
	// keeps every journaled item reachable across pages.
	maxItems = 1000
	// defaultCapsLimit is the default result count advertised in t=caps.
	defaultCapsLimit = 100
)

// bootstrapGUID and bootstrapDownloadURL are the placeholder's identity. The URL
// must be absolute and in an <enclosure>: with no <link>, servarr's parser drops
// an item without one and resolves a relative value against the indexer's URL
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Indexers/Torznab/TorznabRssParser.cs#L145-L155).
const (
	bootstrapGUID        = "seadex-scout:bootstrap"
	bootstrapDownloadURL = "http://seadex-scout.invalid/bootstrap.torrent"
)

// curation is the set of SeaDex-tracked releases, keyed by info hash and by
// tracker key, each mapping to what every owner of that signal agreed on. byPair
// records which hash/key combinations were observed on the SAME SeaDex torrent, so
// lookup can prove an item's two identity signals name one release; it is derived
// from the owner records (projectCuration), never persisted. A pair it does not
// hold, a nil byPair included, is missing proof: lookup FAILS CLOSED for an item
// carrying both signals, while an item with one signal needs no pair. twins is the
// twin catalogue a special search is answered from, keyed by seriesQueryKey.
type curation struct {
	byHash map[string]curatedSignal
	byKey  map[string]curatedSignal
	byPair map[string]bool
	twins  map[string][]catalogueTwin
}

// curatedSignal is what one identity signal's owners agreed on, folded at build
// time: whether any of them marks the release best or is not a film, and the
// tvdb id, Sonarr item title, search title and special they agree on, each as
// a vote keeping contradiction apart. A vote must carry "contradicted" as its
// own state, because a bare zero conflates it with "no owner supplied one" and
// then reads as abstention at the cross-signal fold, where an agreeing sibling
// signal would override the contradiction.
type curatedSignal struct {
	// identity is the release identity the signal is folded under.
	identity string
	twin     titleVote
	title    titleVote
	special  specialVote
	vote     tvdbVote
	isBest   bool
	nonFilm  bool
}

// pairKey joins a validated info hash and a tracker key into the byPair relation
// key. keyenc.Join is the app's ONE home for a composite key no field's content
// can forge, and escaping is element-wise, so two distinct hash/key pairs cannot
// collide whatever either component carries, where a bare-'|' join would be sound
// only while both producers' alphabets held. The relation is derived in
// memory on every load and never persisted, so the encoding is free to change.
func pairKey(hash, key string) string { return keyenc.Join(hash, key) }

// curationMatch accumulates the agreement state across an item's identity
// signals: accept admits a signal only when it resolves to a curated entry that
// agrees with every previously accepted one, and folds that signal's tvdb and
// title votes into the item's. Bookkeeping only; lookup owns policy.
type curationMatch struct {
	identity string
	twin     titleVote
	title    titleVote
	special  specialVote
	vote     tvdbVote
	isBest   bool
	nonFilm  bool
	matched  bool
}

// accept records one identity signal's curation result, reporting whether the
// signal keeps the item alive: a signal that missed the curation set or
// contradicts an earlier signal's best/alt value rejects it.
//
// Every vote is MERGED, conflict bit included, so a signal whose own holders
// disagreed vetoes the attribute instead of abstaining beside an agreeing sibling.
func (m *curationMatch) accept(sig *curatedSignal, ok bool) bool {
	if !ok || (m.matched && sig.isBest != m.isBest) {
		return false
	}
	m.isBest, m.matched, m.identity = sig.isBest, true, sig.identity
	m.nonFilm = m.nonFilm || sig.nonFilm
	m.vote.merge(sig.vote)
	m.twin.merge(sig.twin)
	m.title.merge(sig.title)
	m.special.merge(sig.special)
	return true
}

// curationVerdict is lookup's answer for one search result: whether the release
// is curated, best, or rejected by an identity CONTRADICTION rather than by
// not being curated, whether Sonarr may be offered its original
// (nonFilm: a holder has NonFilm),
// the identity, and
// the facts every holder of every accepted signal agrees on: the TVDB id (0
// when none or they disagree), the Sonarr item title and the search title
// ("" likewise), and beside that twin the special it answers.
type curationVerdict struct {
	sonarrTitle string
	title       string
	identity    string
	key         string
	hash        string
	special     specialRun
	tvdbID      int
	isBest      bool
	nonFilm     bool
	matched     bool
	conflict    bool
}

// lookup reports whether a release (by its info hash and page URLs) is SeaDex-
// curated, as a curationVerdict. Every identity signal the curation set KNOWS
// must agree with the others on best/alt, and an item carrying BOTH a curated
// hash and a curated tracker key must also prove the pair was observed on one
// SeaDex torrent (byPair), or A's hash cross-wired with B's key would pass
// whenever both are best. A rejection yields the zero verdict plus the conflict
// flag it earned.
func (c *curation) lookup(scope, hash, infoURL, guid string) curationVerdict {
	var match curationMatch

	// curatedHash is the hash only once the set has vouched for it; an unknown hash
	// leaves it empty so the pair relation below has no phantom signal to prove.
	var curatedHash string
	if h := validInfoHash(hash); h != "" {
		if sig, ok := c.byHash[h]; ok {
			// The first signal: nothing accepted before it can contradict it.
			match.accept(&sig, true)
			curatedHash = h
		}
	}
	key, ok, keyConflict := c.acceptScopedKeys(scope, []string{infoURL, guid}, &match)
	if !ok {
		return curationVerdict{conflict: match.matched || keyConflict}
	}
	// AnimeBytes exposes no info hash in Torznab, so a scoped tracker key is
	// mandatory there; Nyaa may still match a hash-only item.
	if scope == upstreamAB && key == "" {
		return curationVerdict{conflict: match.matched}
	}
	// Both signals present and individually curated: the observed pair
	// relation must prove they belong to one release.
	if !c.acceptsObservedPair(curatedHash, key) {
		return curationVerdict{conflict: match.matched}
	}
	twin := match.twin.resolve()
	v := curationVerdict{
		isBest: match.isBest, matched: match.matched, nonFilm: match.nonFilm,
		tvdbID: match.vote.resolve(), sonarrTitle: twin, title: match.title.resolve(), identity: match.identity,
		key: key, hash: curatedHash,
	}
	if twin != "" {
		v.special = match.special.resolve()
	}
	return v
}

// acceptsObservedPair applies lookup's dual-signal relation check: an item carrying
// BOTH a curated info hash and a curated scoped tracker key must prove the exact
// pair was observed on a single SeaDex torrent. With either signal absent there is
// no pair to prove. A nil byPair (a legacy snapshot an upgraded resident server is
// still serving) fails closed too: absence of the relation is not permission to
// fall back to the weaker per-signal checks. Single-signal legacy matching is
// unaffected, and the next cycle's rewrite restores dual-signal matching.
func (c *curation) acceptsObservedPair(hash, key string) bool {
	if hash == "" || key == "" {
		return true
	}
	return c.byPair != nil && c.byPair[pairKey(hash, key)]
}

// acceptScopedKeys applies lookup's tracker-key arm: every tracker key parsed from
// the given page URLs must belong to scope, must agree with every other parsed key
// on the SAME release identity (healthy Prowlarr emits the same tracker id in
// comments and guid, so two URLs naming different curated torrents are an invalid
// response and fail closed), and must pass m.accept. It reports the resolved scoped
// key, whether the item survives, and whether the rejection was a STRUCTURAL one
// the request line must count as an identity conflict on its own evidence.
func (c *curation) acceptScopedKeys(scope string, urls []string, m *curationMatch) (key string, ok, conflict bool) {
	var identity string
	for _, raw := range urls {
		k := trackerKeyFromURL(raw)
		if k == "" {
			continue
		}
		if scopeOfKey(k) != scope {
			// A key naming ANOTHER tracker is an untrusted-response shape, not an
			// uncurated release, and must be reported as one WITHOUT depending on a
			// curated hash having been accepted first: the likeliest producer is an
			// upstream wired to the wrong Prowlarr indexer, where every result is out
			// of scope - which used to read as a clean no-match on every search.
			return identity, false, true
		}
		if identity != "" && k != identity {
			return identity, false, true
		}
		identity = k
		sig, curated := c.byKey[k]
		if !m.accept(&sig, curated) {
			return identity, false, false
		}
	}
	return identity, true, false
}

// torznabFault is the one way query tells serve a request could not be answered
// with a feed, so an outcome that forgets to build one cannot degrade into the
// false-empty 200 a zero-valued flag would produce (an arr records that as a
// clean no-match). Its answer is a code-900 refusal at status.
type torznabFault struct {
	summary string
	detail  string
	status  int
}

// snapshotUnavailableFault is the one fault for "no snapshot to serve from": the
// start snapshot could not be read and no pass has published since.
func snapshotUnavailableFault() *torznabFault {
	return &torznabFault{
		summary: "feed snapshot unavailable",
		status:  http.StatusServiceUnavailable,
		detail:  "feed snapshot unavailable: the stored SeaDex feed could not be read; results unavailable until the next pass publishes",
	}
}

// queryStats summarizes one request for the per-request log line: whether the feed
// answered it, whether it came from the synthesized RSS feed, the upstream counts
// around the download-URL origin filter, the real items that survived curation or
// synthesis (before the category filter and paging), and whether the placeholder
// was served. An unanswerable request travels as a torznabFault, not as a field.
type queryStats struct {
	answered    bool
	feed        bool
	placeholder bool
	// upstreamFetched is the RAW parsed-item count of the upstream page, BEFORE
	// filterDownloadURLs' origin gate; upstream is the post-gate survivor count. A
	// gap between them is that filter dropping items, otherwise invisible.
	upstreamFetched int
	upstream        int
	curated         int
	catalogue       int
	// identityConflicts counts search results dropped because a curated identity
	// signal was CONTRADICTED by another signal on the same item, as opposed to the
	// ordinary not-curated drop. Without it a tampered or misbehaving upstream reads
	// exactly like a clean no-match.
	identityConflicts int
}

// query returns the feed items for a request (restricted to scope's tracker), a
// queryStats summary, and a non-nil torznabFault when the request could not be
// answered with a feed at all.
func (ix *Indexer) query(ctx context.Context, q url.Values, scope string, cfg *UpstreamConfig) ([]item, queryStats, *torznabFault) {
	if _, _, special := specialsRequest(q); !servesQuery(q) && !special {
		return nil, queryStats{}, nil
	}
	// A disabled tracker has NO feed to read and NO upstream to search, whatever the
	// snapshot's state, so neither off-switch response may be gated by snapshot
	// state: answering the snapshot-unavailable fault would fail a deliberately-off
	// tracker on an unrelated local fault - the Prowlarr save-test for the RSS leg,
	// and for the other every search the arr still sends, where an <error> counts
	// toward disabling this indexer, RSS included.
	enabled := cfg.Enabled(scope)
	if isFeedRequest(q) && !enabled {
		return nil, queryStats{answered: true, feed: true}, nil
	}
	// Nothing here LOADS. The served snapshot is installed off the request path, so a
	// request is one atomic read of whatever is current: no syscall, no gate, no
	// wait. That is why a wedged data folder can no longer strand a handler.
	if enabled && ix.unavailable() {
		return nil, queryStats{answered: true}, snapshotUnavailableFault()
	}

	var (
		items []item
		stats queryStats
		fault *torznabFault
	)
	class := requesterOf(q)
	if isFeedRequest(q) {
		items = ix.feedFor(scope, class, cfg)
		stats = queryStats{answered: true, feed: true, curated: len(items)}
	} else {
		items, stats, fault = ix.search(ctx, q, scope, class, cfg)
	}

	if stats.feed {
		// The category filter applies to the SYNTHESIZED feed only: those items carry
		// the app's own route-derived categories, so the client's cat list is meaningful
		// against them. Proxied results carry the TRACKER's categories and cat was
		// already forwarded upstream, so re-filtering would empty every Movies search.
		cats := parseCats(q.Get("cat"))
		items = filterByCats(items, cats)
		// The placeholder is decided AFTER the category filter and through it, so it
		// covers a scope whose journal holds only the other arr's category and still
		// reaches exactly the requests a real item could. Paging runs after it so a
		// second page never repeats it.
		substituted := len(items) == 0
		if substituted {
			items = filterByCats([]item{bootstrapItem()}, cats)
		}
		items = applyPaging(ix.log, items, q)
		stats.placeholder = substituted && len(items) > 0
	}
	if len(items) > maxItems {
		// The rendered view is capped; say so, so a short feed is never mistaken for a
		// short catalogue.
		ix.log.Warn("feed.answer.trimmed",
			"available", len(items), "max_items", maxItems)
		items = items[:maxItems]
	}
	return items, stats, fault
}

// search answers a query: the tracker's releases SeaDex lists, by way of
// Prowlarr, and for a question after a special those SeaDex lists for it.
func (ix *Indexer) search(ctx context.Context, q url.Values, scope string, class requester, cfg *UpstreamConfig) ([]item, queryStats, *torznabFault) {
	var (
		raw            []item
		first, fetched int
		failed         bool
	)
	if servesQuery(q) && strings.TrimSpace(q.Get("q")) != "" {
		raw, first, fetched, failed = ix.fetchRaw(ctx, q, scope, cfg)
	}
	set := ix.curation()
	results, own, conflicts := markAndDedupe(raw, first, &set, scope, class)
	curated, added := len(results), 0
	if limit := pageLimit(q); first < len(raw) && limit > 0 && len(results) >= limit && own < limit {
		// A full page makes an arr ask for the next one, which the second query
		// has no part in.
		results = results[:max(limit-1, 1)]
	}
	if cfg.Enabled(scope) && class != requesterMovies && firstPage(q) {
		results, added = set.answerSpecial(q, scope, cfg.ABPasskey, results)
	}
	items := servedResults(results, class)
	stats := queryStats{
		answered:        true,
		upstreamFetched: fetched, upstream: len(raw), curated: curated,
		catalogue:         added,
		identityConflicts: conflicts,
	}
	if !failed || len(items) > 0 {
		return items, stats, nil
	}
	return items, stats, &torznabFault{
		summary: "upstream query failed",
		status:  http.StatusOK,
		detail:  "upstream Prowlarr query failed; search results unavailable",
	}
}

// The functions that are named in more than one place, as tFunction folds them.
const (
	fnCaps     = "caps"
	fnTVSearch = "tvsearch"
	fnMovie    = "movie"
)

// tFunction returns the function a request's t names, folding every accepted
// spelling of a search function onto fnTVSearch or fnMovie.
func tFunction(q url.Values) string {
	switch t := strings.ToLower(strings.TrimSpace(q.Get("t"))); t {
	case "tv-search":
		return fnTVSearch
	case "movie-search", "moviesearch":
		return fnMovie
	default:
		return t
	}
}

// servedFunctions are the functions the feed answers: caps and the searches.
var servedFunctions = map[string]bool{fnCaps: true, "search": true, fnTVSearch: true, fnMovie: true}

// unofferedFunctions are the functions the Newznab specification defines that the
// caps do not offer (https://torznab.github.io/spec-1.3-draft/external/newznab/api.html).
var unofferedFunctions = map[string]bool{
	"register": true, "music": true, "book": true, "details": true, "getnfo": true, "get": true,
	"cartadd": true, "cartdel": true, "comments": true, "commentadd": true, "user": true,
}

// refuseFunction answers a request whose t the feed does not serve, reporting
// whether it did.
func refuseFunction(w http.ResponseWriter, q url.Values) bool {
	t := tFunction(q)
	switch {
	case servedFunctions[t]:
		return false
	case t == "":
		writeRefusal(w, http.StatusOK, codeMissingParameter, "Missing parameter: t")
	case unofferedFunctions[t]:
		writeRefusal(w, http.StatusOK, codeNotAvailable, "Function not available")
	default:
		writeRefusal(w, http.StatusOK, codeNoSuchFunction, "No such function")
	}
	return true
}

// isFeedRequest reports whether a request is the periodic RSS check served from
// the synthesized journal rather than a search: it carries no search term. The ONE
// home of that reading: query dispatches on it and rejectMissingABPasskey selects
// the same requests through it, so the passkey error covers exactly those requests.
func isFeedRequest(q url.Values) bool {
	for _, k := range searchTerms {
		for _, v := range q[k] {
			if strings.TrimSpace(v) != "" {
				return false
			}
		}
	}
	return true
}

// searchTerms are the Torznab params that make a request a search: the query
// text, season and episode the caps offer, and the ids, year and genre a client
// may send although the caps offer none of them.
var searchTerms = []string{
	"q", "season", "ep", "tvdbid", "tvmazeid", "rid", "imdbid", "tmdbid", "traktid", "doubanid", "year", "genre",
}

// bootstrapItem is an ungrabbable placeholder: the arrs' and Prowlarr's add/test
// fail a zero-item feed, and a fresh journal is empty by design. Grab safety is
// layered: no episode, season, year, id or marker; 0 seeders, which the
// minimum-seeders rule rejects; and a .invalid host (RFC 6761 section 6.4) whose
// failed fetch counts as an indexer failure, so it is only the last layer.
func bootstrapItem() item {
	return item{
		// Epoch keeps it older than any real item, so a re-arm adds no RSS gap.
		PubDate:     time.Unix(0, 0).UTC(),
		Title:       "seadex-scout online - no curated releases yet",
		GUID:        bootstrapGUID,
		DownloadURL: bootstrapDownloadURL,
		Categories:  []int{catAnime, catMovies},
	}
}

func (it *item) isPlaceholder() bool { return it.GUID == bootstrapGUID }

// applyPaging honors the Torznab offset/limit params (advertised in t=caps) on the
// synthesized feed. A request without a usable limit gets the advertised default,
// newest-first, so the caps document is honest; the arrs always send an explicit
// limit. An absent or invalid offset leaves the window anchored at the newest item,
// and the proxied search path pages at the UPSTREAM instead. A present-but-unusable
// value is logged at Debug so a misconfigured client is diagnosable.
func applyPaging(log *slog.Logger, items []item, q url.Values) []item {
	rawOffset := strings.TrimSpace(q.Get("offset"))
	off, offErr := strconv.Atoi(rawOffset)
	switch {
	case offErr == nil && off > 0:
		if off >= len(items) {
			return nil
		}
		items = items[off:]
	case rawOffset != "" && (offErr != nil || off < 0):
		// An empty or numeric-zero offset IS the first page, so only a
		// present-but-unusable value has a line: the window it asked for was
		// discarded and the response comes from the newest page instead.
		log.Debug("feed.offset.unusable", "detail", "the first page is used",
			"default", 0)
	}
	limit := pageLimit(q)
	if limit == 0 {
		limit = defaultCapsLimit
		if strings.TrimSpace(q.Get("limit")) != "" {
			// A present-but-unusable limit silently becomes the advertised
			// default; a line says so, so a misconfigured client is diagnosable.
			log.Debug("feed.limit.unusable", "detail", "the advertised default is used", "default", defaultCapsLimit)
		}
	}
	if limit < len(items) {
		items = items[:limit]
	}
	return items
}

// feedFor returns the synthesized RSS feed for a tracker scope under cfg: the
// serving Snapshot's items served now (servedAt), since an aged item stays
// stored until the next publish prunes it. An off scope (no Prowlarr Torznab
// URL) serves nothing, the same shape as a tracker with no data. An
// AnimeBytes item's download link holds the passkey, so it is built here from
// cfg's: the snapshot holds no credential and a passkey save applies at the
// next read; with no usable passkey the AnimeBytes feed serves nothing.
// Callers only read the returned slice.
func (ix *Indexer) feedFor(scope string, class requester, cfg *UpstreamConfig) []item {
	// The enablement gate is the request's configuration, not the snapshot's:
	// whether a tracker's feed may be served at all is config policy, while the
	// snapshot only answers what was published.
	if !cfg.Enabled(scope) {
		return nil
	}
	feed := ix.journal(scope)
	now := ix.now()
	// The serve boundary speaks the WIRE vocabulary only: strip the journal
	// bookkeeping by projecting each record onto its embedded item, so the render
	// path cannot depend on persisted-only fields.
	items := make([]item, 0, len(feed))
	for i := range feed {
		if !feed[i].servedAt(now) {
			continue
		}
		it := feed[i].item
		if scope == upstreamAB {
			dl, ok := downloadURLForScope(scope, it.GUID, cfg.ABPasskey)
			if !ok {
				continue
			}
			it.DownloadURL = dl
		}
		original, twin := class.twinsFor(feed[i].SonarrTitle != "", feed[i].NonFilm)
		if original {
			items = append(items, it)
		}
		if twin {
			items = append(items, twinItem(&it, it.SonarrTitle))
		}
	}
	return items
}

// fetchRaw asks scope's Prowlarr endpoint q, and after a question for a season
// once more without it, since many packs name none. first is how many of items
// answered q itself; only q's own failure is reported.
func (ix *Indexer) fetchRaw(ctx context.Context, q url.Values, scope string, cfg *UpstreamConfig) (items []item, first, fetched int, failed bool) {
	u := ix.wire.upstream(cfg, scope)
	if u == nil {
		level := slog.LevelDebug
		if ix.wire.warns[scope].off.CompareAndSwap(false, true) {
			level = slog.LevelWarn
		}
		ix.log.Log(ctx, level, "feed.search.unconfigured", "detail", "no Prowlarr address is set for this tracker, so the search finds nothing", "scope", scope)
		return nil, 0, 0, false
	}
	ix.wire.warns[scope].off.Store(false)
	start := time.Now()
	inTime, cancel := context.WithTimeout(ctx, searchReplyBudget)
	defer cancel()
	items, fetched, err := u.searchAgain(inTime, upstreamParams(q))
	if err != nil {
		if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, ctx.Err())) {
			ix.log.Debug("feed.search.abandoned",
				"upstream", u.name, "scope", scope)
			return nil, 0, 0, false
		}
		ix.log.Warn("feed.search.failed", u.failureAttrs(err)...)
		return nil, 0, 0, true
	}
	first = len(items)
	if broad := broadParams(q); broad != nil {
		more, n := ix.broadResults(ctx, u, broad, start)
		items, fetched = append(items, more...), fetched+n
	}
	return items, first, fetched, false
}

// searchReplyBudget is the time a search may take: Sonarr and Prowlarr wait 100
// seconds for an indexer. minBroadTime is the least the second query is tried in.
const (
	searchReplyBudget = 90 * time.Second
	minBroadTime      = 5 * time.Second
)

// broadResults is the answer to the second query, in what is left of the budget
// since start. Its failure only leaves its releases out.
func (ix *Indexer) broadResults(ctx context.Context, u *upstream, params url.Values, start time.Time) (items []item, fetched int) {
	left := searchReplyBudget - time.Since(start)
	if left < minBroadTime {
		ix.log.Debug("feed.broad_search.skipped", "detail", "the search without the season was left out, because the first query took too long", "upstream", u.name)
		return nil, 0
	}
	ctx, cancel := context.WithTimeout(ctx, left)
	defer cancel()
	items, fetched, err := u.searchAgain(ctx, params)
	if err != nil {
		ix.log.Warn("feed.broad_search.failed", append(u.failureAttrs(err), "detail", "the search without the season failed")...)
		return nil, 0
	}
	return items, fetched
}

// markAndDedupe keeps the curated releases, stamps each with its marker and
// agreed tvdb id, drops duplicates by identity (item.guid) and routes each
// to its results per requester (twinsFor), with no read. own counts the
// results from raw's first prefix results, which search pages on; conflicts
// counts the results an identity contradiction dropped, shown on the request
// line.
func markAndDedupe(raw []item, prefix int, set *curation, scope string, class requester) (out []searchResult, own, conflicts int) {
	m := marking{set: set, seen: make(map[string]struct{}, len(raw)), scope: scope, out: make([]searchResult, 0, len(raw)), class: class}
	head, tail := raw[:min(prefix, len(raw))], raw[min(prefix, len(raw)):]
	for i := range head {
		m.mark(&head[i])
	}
	own = len(m.out)
	for i := range tail {
		m.mark(&tail[i])
	}
	return m.out, own, m.conflicts
}

// marking is one markAndDedupe traversal: what it kept so far, the GUIDs it
// has seen, and the identity conflicts it counted.
type marking struct {
	set       *curation
	seen      map[string]struct{}
	scope     string
	out       []searchResult
	conflicts int
	class     requester
}

// searchResult is one result a search may serve: the item as marked, its release
// identity, and, on a curated original (original), the title its holders agree on
// (agreed), or on a twin the special it answers, which answerSpecial orders by.
type searchResult struct {
	agreed   string
	identity string
	special  specialRun
	item
	original bool
}

// servedResults is the reply's items: each curated original under its search
// title (servedTitle), each twin as rendered.
func servedResults(results []searchResult, class requester) []item {
	items := make([]item, len(results))
	for i := range results {
		items[i] = results[i].item
		if results[i].original && class != requesterMovies {
			items[i].Title = results[i].servedTitle()
		}
	}
	return items
}

// servedTitle is the title an original is served to Sonarr under: the one its
// holders agree on, completed from the tracker's, else the tracker's. Of 4,800
// releases a real Sonarr 4 read (December 2026) it placed 4,190 rightly and 20
// wrongly by this app's titles, 2,969 and 52 by the trackers'.
func (r *searchResult) servedTitle() string {
	if r.agreed == "" {
		return r.Title
	}
	return completed(r.agreed, r.Title, false)
}

// mark keeps a copy of the raw result r when the curation holds it
// (markAndDedupe).
func (m *marking) mark(r *item) {
	it := *r
	verdict := m.set.lookup(m.scope, it.InfoHash, it.InfoURL, it.GUID)
	if !verdict.matched {
		if verdict.conflict {
			m.conflicts++
		}
		return
	}
	it.DownloadVolumeFactor = dvfAlt
	if verdict.isBest {
		it.DownloadVolumeFactor = dvfBest
	}
	// The id rides beside the marker: a proxied result is the only path that
	// reaches a curation older than the 14-day journal, which is exactly what a
	// Wanted -> Cutoff Unmet search walks.
	it.TvdbID = verdict.tvdbID
	it.GUID, it.InfoURL = searchIdentity(verdict.key, verdict.hash, it.GUID)
	id := it.GUID
	if _, dup := m.seen[id]; dup {
		return
	}
	m.seen[id] = struct{}{}
	original, twin := m.class.twinsFor(verdict.sonarrTitle != "", verdict.nonFilm)
	if original {
		m.out = append(m.out, searchResult{
			item: it, agreed: verdict.title, identity: verdict.identity, original: true,
		})
	}
	if twin {
		m.out = append(m.out, searchResult{item: twinItem(&it, completed(verdict.sonarrTitle, it.Title, false)), identity: verdict.identity, special: verdict.special})
	}
}

// pageLimit is the page size a request asks for, at which its client asks for
// the next page; 0 when it names none or an unusable one.
func pageLimit(q url.Values) int {
	if limit, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil && limit > 0 {
		return limit
	}
	return 0
}

// upstreamParams selects the Torznab query params to forward to Prowlarr, dropping
// our own apikey. It defaults the search type to a basic search and always asks the
// upstream for the FULL window the decoder accepts (maxItems).
func upstreamParams(q url.Values) url.Values {
	out := url.Values{}
	for _, k := range []string{"t", "q", "cat", "season", "ep", "offset"} {
		if v := q.Get(k); v != "" {
			out.Set(k, v)
		}
	}
	if out.Get("t") == "" {
		out.Set("t", "search")
	}
	out.Set("limit", strconv.Itoa(maxItems))
	return out
}

// broadParams is the second tracker query a season search sends: the same query
// without its season, since a query with the season finds only titles that spell
// it. nil unless the request names a season of 1 or more, no episode, and the
// first page: a later page sends its one query, because two queries' results
// cannot be paged together.
func broadParams(q url.Values) url.Values {
	season, err := strconv.Atoi(strings.TrimSpace(q.Get("season")))
	if err != nil || season < 1 || strings.TrimSpace(q.Get("ep")) != "" || !firstPage(q) {
		return nil
	}
	p := upstreamParams(q)
	p.Del("season")
	return p
}

// firstPage reports whether a search asks for its first page, the only one
// answerSpecial serves: the curation has no pages, so a later one would repeat it.
func firstPage(q url.Values) bool {
	off, err := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
	return err != nil || off <= 0
}

// upstreamForScope returns the upstream a scope targets, or nil when no configured
// upstream matches. Scope is always a specific tracker here and wiring.upstreams
// builds at most one upstream per scope, so a single match is the only case.
func upstreamForScope(all []*upstream, scope string) *upstream {
	for _, u := range all {
		if u.name == scope {
			return u
		}
	}
	return nil
}

// servesQuery reports whether the feed answers a request by querying the trackers, or
// returns empty without contacting them.
func servesQuery(q url.Values) bool {
	switch tFunction(q) {
	case fnMovie:
		return true
	case fnTVSearch:
		// Season 0 is Sonarr's specials bucket: specials are single releases, so a
		// season-0 per-episode search is always answered rather than skipped.
		return strings.TrimSpace(q.Get("ep")) == "" || isSpecialsSeason(q.Get("season"))
	default: // "search", "", specials, generic, RSS
		// A Movies-category search is a film (single release), always answered. It must
		// not fall through to the episode-skip below: a movie query ends in its year,
		// which trailingEpisode would misread as a per-episode number.
		if requestsMovies(q.Get("cat")) {
			return true
		}
		return !trailingEpisode.MatchString(strings.TrimSpace(q.Get("q")))
	}
}

// isSpecialsSeason reports whether a season param names season 0, in any
// spelling: Sonarr and Prowlarr send it as "00"
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Indexers/Newznab/NewznabRequestGenerator.cs#L633).
func isSpecialsSeason(season string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(season))
	return err == nil && n == 0
}

// requestsMovies reports whether the Torznab category list targets Movies
// (2000-2999) - a film search, which is a single release and always answered.
func requestsMovies(cat string) bool {
	for c := range parseCats(cat) {
		if c >= catMovies && c < catMovies+1000 {
			return true
		}
	}
	return false
}

// trailingEpisode matches the absolute episode number Sonarr appends to an anime
// title query (a space then a 2-4 digit number), which marks a per-episode search
// the feed does not answer on the basic-search path. NOTE: it cannot tell an
// appended episode from a title that itself ends in a 2-4 digit number, so "Mob
// Psycho 100" is also skipped there. That is safe for the whole-season grab, which
// arrives as t=tvsearch and is always answered.
var trailingEpisode = regexp.MustCompile(`\s+\d{2,4}$`)

// filterByCats keeps items whose category is requested (an anime item satisfies
// a request for its TV parent). An empty request keeps everything; an item with
// no categories is kept (Prowlarr already applied the forwarded cat filter).
func filterByCats(items []item, cats map[int]bool) []item {
	if len(cats) == 0 {
		return items
	}
	out := make([]item, 0, len(items))
	for i := range items {
		if categoryMatch(items[i].Categories, cats) {
			out = append(out, items[i])
		}
	}
	return out
}

// categoryMatch reports whether an item's categories satisfy the requested set: an
// item category matches when requested exactly or by its Torznab parent category
// (the multiple-of-1000 floor, e.g. anime 5070's parent is TV 5000).
func categoryMatch(itemCats []int, want map[int]bool) bool {
	if len(itemCats) == 0 {
		return true
	}
	for _, c := range itemCats {
		// The parent leg needs no domain guard: parseCats admits only positive ids, so
		// want[0] is always false and the ids a `c >= 1000` guard would exclude are
		// already refused by the lookup itself.
		if want[c] || want[c-c%1000] {
			return true
		}
	}
	return false
}

type requester int

const (
	requesterAny requester = iota
	requesterTV
	requesterMovies
)

// class is r's reader class, "" for a request no arr is named by.
func (r requester) class() Class {
	switch r {
	case requesterTV:
		return classTV
	case requesterMovies:
		return classMovies
	default:
		return ""
	}
}

// isCaps reports a t=caps capabilities request.
func isCaps(q url.Values) bool { return strings.EqualFold(strings.TrimSpace(q.Get("t")), "caps") }

// requesterOf classifies a request by its categories, every one TV (5000-5999)
// or every one Movies (2000-2999), and only without any by its search type.
// The type cannot lead: Prowlarr rewrites an id-less TV or movie search to
// t=search, while the categories it forwards are the ones the arr synced
// (https://github.com/Prowlarr/Prowlarr/blob/3c6e1d97ac485a70cc9d4063dd5d17af7a77584d/src/NzbDrone.Core/Indexers/Definitions/Newznab/NewznabRequestGenerator.cs#L52).
// A malformed category token makes the list unknown, so it is attributed to
// neither.
func requesterOf(q url.Values) requester {
	named, tv, movies := false, true, true
	for part := range strings.SplitSeq(q.Get("cat"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		c, err := strconv.Atoi(part)
		if err != nil {
			return requesterAny
		}
		named = true
		tv = tv && c >= catTV && c < catTV+1000
		movies = movies && c >= catMovies && c < catMovies+1000
	}
	switch {
	case named && tv:
		return requesterTV
	case named && movies:
		return requesterMovies
	case named:
		return requesterAny
	}
	switch tFunction(q) {
	case fnTVSearch:
		return requesterTV
	case fnMovie:
		return requesterMovies
	}
	return requesterAny
}

// twinsFor reports which of a release's two items this requester is served,
// given whether it has a twin and whether its original is offered to Sonarr at
// all (a film's is not). Radarr never gets a twin. Sonarr gets the twin in
// place of the original, and never a film's own title: Sonarr can attribute
// one only by guessing an episode from it, one part of a multi-part special
// (https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/Parser/ParsingService.cs#L259).
func (r requester) twinsFor(hasTwin, sonarrOriginal bool) (original, twin bool) {
	switch r {
	case requesterTV:
		return !hasTwin && sonarrOriginal, hasTwin
	case requesterMovies:
		return true, false
	case requesterAny:
	}
	return true, hasTwin
}

// parseCats parses a comma-separated torznab category list into a set.
func parseCats(s string) map[int]bool {
	out := make(map[int]bool)
	for part := range strings.SplitSeq(s, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && n > 0 {
			out[n] = true
		}
	}
	return out
}
