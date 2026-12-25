package app

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
)

const (
	jobFullCheck = "full_check"
	jobQuick     = "quick_check"
	jobSend      = "send"
	laneChecks   = "checks" // no two checks at once
	// checkLimit ends a full check that hangs. A first one over a large
	// library takes some minutes, most of them waiting for AniList.
	checkLimit = 2 * time.Hour
	quickLimit = 15 * time.Minute
	copyLimit  = time.Hour
	sendLimit  = searchPatience + 5*time.Minute
	checkRetry = 15 * time.Minute
)

// Why a full check gave nothing new.
const (
	failNoServer = "no_library_server"
	failLibrary  = "library_away"
	failSeaDex   = "seadex_away"
	failIDMap    = "id_map_away"
	missPart     = "in_part"
	missSettings = "settings_changed" // the next check goes by the new ones
	missMany     = "too_many_changes" // the next full check reads them
)

// sources reads the world outside. The clients live as long as the app, so
// that each site keeps its pace and its connections.
type sources struct {
	log     *slog.Logger
	seadex  func(ctx context.Context) ([]seadex.Entry, error)
	changed func(ctx context.Context, since time.Time) ([]seadex.Entry, error)
	idMap   func(ctx context.Context, last *mapping.Cache) (mapping.Cache, error)
	anilist match.AniListClient
	// librarian is a library server for sending releases to it.
	librarian func(*LibraryServer) (librarian, error)
}

func newSources(log *slog.Logger, version string) *sources {
	seaDex := seadexapi.NewClient(httpclient.New(2*time.Minute), seadex.DefaultBaseURL, seadexapi.WithPageDelay(seadexapi.DefaultPageDelay), seadexapi.WithLogger(log))
	idMap := mapping.NewLoader(httpclient.New(2*time.Minute), mapread.Source{Repo: mapping.DefaultRepo},
		mapping.WithRefresh(mapping.DefaultRefresh), mapping.WithLogger(log), mapping.WithBuild(version))
	return &sources{
		log: log, seadex: seaDex.FetchEntries, changed: changesOf(seaDex), idMap: idMap.Load,
		librarian: librarianOf,
		anilist:   anilist.NewClient(httpclient.New(30*time.Second), anilist.DefaultURL, anilist.WithRate(anilist.DefaultRate), anilist.WithLogger(log)),
	}
}

// policy is the settings a check goes by, as they were when it began.
type policy struct {
	conn Connections
	out  LibraryFilters
	tag  string // of both, as they were saved
	// corrections of the ID map, by their entry.
	corrections []mapping.Record
}

// same reports whether a check that began under p still counts under q.
func (p *policy) same(q *policy) bool {
	return p.tag == q.tag && sameRecords(p.corrections, q.corrections)
}

func policyIn(r *bolttable.ReadTx) (policy, error) {
	conn, err := connections.In(r)
	if err != nil {
		return policy{}, err
	}
	out, err := filters.In(r)
	if err != nil {
		return policy{}, err
	}
	fixes, err := savedCorrections(r)
	return policy{conn: conn.Value, out: out.Value, tag: conn.Tag + " " + out.Tag, corrections: fixes}, err
}

func (a *App) policy(ctx context.Context) (p policy, err error) {
	err = a.db.View(ctx, func(r *bolttable.ReadTx) error {
		p, err = policyIn(r)
		return err
	})
	return p, err
}

// fullCheck reads the library, SeaDex and the ID map, compares them and puts
// the result in place of the last one, all in one save. A source that does
// not answer keeps what it had, and the list says so.
func (a *App) fullCheck(ctx context.Context, run *job.Run) error {
	p, err := a.policy(ctx)
	if err != nil {
		return err
	}
	servers := p.conn.Servers
	if len(servers) == 0 {
		return job.Fail(failNoServer, errors.New("no Sonarr or Radarr is set up"))
	}
	w, err := loadWorld(ctx, a.db, p.conn.ids())
	if err != nil {
		return err
	}
	last := w.readings
	w.readings = map[string]Reading{}

	if broken := a.settleSendings(ctx); broken != nil {
		return broken
	}
	run.Phase("library")
	a.readLibrary(ctx, &w, last, servers)
	run.Phase("id_map")
	index := a.readIDMap(ctx, &w, last[sourceIDMap], p.corrections)
	run.Phase("seadex")
	if gone := a.readSeaDex(ctx, &w, last[sourceSeaDex]); gone != nil {
		return gone
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if known := w.enough(servers); known != nil {
		// What was read is kept: the next try may miss another source.
		return cmp.Or(a.keep(ctx, run, &p, &w, nil, nil), known)
	}

	return a.finish(ctx, run, &p, &w, index, indexer.FullPass)
}

// finish compares what a check read, works out the feed and saves it all.
func (a *App) finish(ctx context.Context, run *job.Run, p *policy, w *world, index *mapping.Index, pass indexer.Pass) error {
	run.Phase("compare")
	snap := w.library(p.conn.Servers)
	rows, unknown := a.compare(ctx, w, &snap, index, p, a.outside.anilist)
	if ctx.Err() != nil {
		return ctx.Err() // an unfinished comparison would call titles missing
	}
	run.Phase("feed")
	feed, err := a.feed.renew(ctx, p.tag, w.entries, feedInfo(index, &snap, w.ownOrder(), w.names), pass)
	if err != nil {
		return err
	}
	if err := a.keep(ctx, run, p, w, rows, feed); err != nil {
		return err
	}
	a.log.Info("check done", "quick", pass == indexer.QuickPass, "titles", len(rows), "seadex_entries", len(w.entries), "library_items", len(snap.Items), "names_unknown", unknown)
	if len(freshness(w.readings).Missing) > 0 {
		return job.Miss(missPart, nil)
	}
	return nil
}

// keep saves what a check found, the library list and the feed in one, unless
// the settings or corrections it went by were changed meanwhile: then its result would be
// about servers or rules that are gone.
func (a *App) keep(ctx context.Context, run *job.Run, p *policy, w *world, rows map[string]Title, feed *indexer.Renewal) error {
	ctx, err := run.Saving(ctx)
	if err != nil {
		return err
	}
	if err := a.db.Update(ctx, func(tx *bolttable.Tx) error {
		now, err := policyIn(tx.Read())
		if err != nil {
			return err
		}
		if !now.same(p) {
			return job.Miss(missSettings, nil)
		}
		last := map[string]Reading{}
		if err := each(tx.Read(), readings, func(k string, v *Reading) { last[k] = *v }); err != nil {
			return err
		}
		if err := w.save(tx, rows); err != nil {
			return err
		}
		if err := a.tell(tx, w, last, p.conn.Servers); err != nil || feed == nil {
			return err
		}
		return feed.Save(tx)
	}); err != nil {
		return err
	}
	a.tellTroubles(w.readings, p.conn.Servers)
	return nil
}

// compare works out the library list and keeps the names AniList gave.
// unknown counts the entries it could not ask AniList for.
func (a *App) compare(ctx context.Context, w *world, snap *library.Snapshot, index *mapping.Index, p *policy, names match.AniListClient) (rows map[string]Title, unknown int) {
	result := match.New(match.Config{AniList: names, Logger: a.log, ExcludeSpecials: p.out.NoSpecials}).Match(ctx, w.entries, snap, index, w.names)
	if ctx.Err() != nil {
		return nil, 0
	}
	if w.fresh {
		match.PruneMemo(&result, w.entries)
	}
	w.names = result.Memo
	report := audit.New(audit.Config{TagFilter: p.out.tags(), ExcludeSpecials: p.out.NoSpecials, AnimeBytes: p.conn.AnimeBytes.Account}).
		Audit(result.Matches, snap, index, result.IncompleteIDs)
	rows = make(map[string]Title, len(report.Rows))
	for i := range report.Rows {
		t := titleOf(p.conn.of(report.Rows[i].Arr), &report.Rows[i])
		rows[t.ID] = t
	}
	at := time.Now().UTC()
	w.readings[comparison] = Reading{At: at, Count: len(rows), Settings: p.tag}
	if len(result.IncompleteIDs) > 0 {
		w.readings[sourceAniList] = Reading{At: at, Missed: missedPart}
	}
	return rows, len(result.IncompleteIDs)
}

// of is the number of the server of a kind.
func (c *Connections) of(kind string) string {
	for i := range c.Servers {
		if string(c.Servers[i].Kind) == kind {
			return c.Servers[i].ID
		}
	}
	return ""
}

func (w *world) ownOrder() []int {
	var out []int
	for _, r := range w.readings {
		out = append(out, r.OwnOrder...)
	}
	return out
}

// enough refuses to compare where a part was never read: nothing known is not
// the same as nothing there.
func (w *world) enough(servers []LibraryServer) error {
	known := func(source string) bool { return !w.readings[source].At.IsZero() }
	switch {
	case !slices.ContainsFunc(servers, func(s LibraryServer) bool { return known(s.ID) }):
		return job.Fail(failLibrary, errors.New("no library server was ever read"))
	case !known(sourceSeaDex):
		return job.Fail(failSeaDex, errors.New("SeaDex was never read"))
	case !known(sourceIDMap):
		return job.Fail(failIDMap, errors.New("the ID map was never read"))
	}
	return nil
}

// readLibrary reads every server, each for itself: one that is away or gives
// too little keeps its last list.
func (a *App) readLibrary(ctx context.Context, w *world, last map[string]Reading, servers []LibraryServer) {
	type answer struct {
		reading Reading
		items   []library.Item
	}
	answers := make([]answer, len(servers))
	var all sync.WaitGroup
	for i := range servers {
		all.Go(func() {
			s := &servers[i]
			answers[i].reading, answers[i].items = a.readServer(ctx, s, last[s.ID], w.items[s.ID])
		})
	}
	all.Wait()
	for i := range servers {
		w.readings[servers[i].ID], w.items[servers[i].ID] = answers[i].reading, answers[i].items
	}
}

func (a *App) readServer(ctx context.Context, s *LibraryServer, last Reading, had []library.Item) (Reading, []library.Item) {
	snap, orders, err := a.walk(ctx, s)
	// A list that shows a series in its own order counts at once. That it is
	// back in the aired order counts only from a list that is believed.
	last.OwnOrder = orders.Joined(last.OwnOrder)
	log := a.log.With("server", s.ID, "kind", s.Kind)
	if last.Missed = missed(err); err != nil {
		if ctx.Err() == nil {
			log.Warn("a library server was not read; its last list stays", "why", last.Missed, "error", httpclient.LogSafeError(err))
		}
		return last, had
	}
	if degradation.Shrunk(len(snap.Items), len(had)) && last.Shrunk+1 < degradation.ShrunkWalkAcceptThreshold {
		last.Shrunk++
		last.Missed = missedShrunk
		log.Warn("a library server lists less than half of what it had; its last list stays", "now", len(snap.Items), "before", len(had), "times", last.Shrunk)
		return last, had
	}
	read := Reading{At: snap.TakenAt, Count: len(snap.Items), OwnOrder: last.OwnOrder}
	if orders.Clean {
		read.OwnOrder = orders.Released(last.OwnOrder)
	}
	switch {
	case snap.Partial:
		read.Missed = missedPart // single series; their lines say so
	case len(snap.FilteredEmptyArrs) > 0:
		read.Missed = missedTags
		log.Warn("the tags in the settings leave no title of a library server", "only_tags", s.OnlyTags, "skip_tags", s.SkipTags)
	}
	return read, snap.Items
}

// walk reads the whole library of one server.
func (a *App) walk(ctx context.Context, s *LibraryServer) (library.Snapshot, arrwalk.SonarrOrders, error) {
	conf := arrwalk.Config{Logger: a.log, IncludeTags: s.OnlyTags, ExcludeTags: s.SkipTags}
	if s.Kind == Sonarr {
		c, err := s.sonarr(3)
		if err != nil {
			return library.Snapshot{}, arrwalk.SonarrOrders{}, err
		}
		conf.Sonarr, conf.SonarrURL = c, s.linkBase()
	} else {
		c, err := s.radarr(3)
		if err != nil {
			return library.Snapshot{}, arrwalk.SonarrOrders{}, err
		}
		conf.Radarr, conf.RadarrURL = c, s.linkBase()
	}
	return arrwalk.NewWalker(&conf).Walk(ctx)
}

func (a *App) readIDMap(ctx context.Context, w *world, last Reading, corrections []mapping.Record) *mapping.Index {
	cache, err := a.outside.idMap(ctx, &w.idMap)
	w.idMap = cache
	r := Reading{At: cache.FetchedAt, Count: len(cache.Records)}
	if err != nil {
		r.Missed = missedAway
		if len(cache.Records) == 0 {
			r = last
			r.Missed = missedAway
		}
		if ctx.Err() == nil {
			attrs := []any{"error", httpclient.LogSafeError(err), "entries", len(cache.Records)}
			if stale, ok := errors.AsType[*mapping.StaleMapError](err); ok {
				attrs = append(attrs, stale.LogAttrs()...)
			}
			a.log.Warn("the ID map was not renewed", attrs...)
		}
	}
	w.readings[sourceIDMap] = r
	return cache.Index(corrections)
}

// readSeaDex takes the whole of SeaDex or nothing of it.
func (a *App) readSeaDex(ctx context.Context, w *world, last Reading) (err error) {
	at := time.Now().UTC()
	list, away := a.outside.seadex(ctx)
	if away == nil && len(list) > 0 {
		w.entries, w.fresh = list, true
		w.readings[sourceSeaDex] = Reading{At: at, Count: len(list)}
		return nil
	}
	if ctx.Err() == nil {
		a.log.Warn("SeaDex was not read; its last list stays", "error", httpclient.LogSafeError(away))
	}
	last.Missed = missedAway
	w.readings[sourceSeaDex] = last
	w.entries, err = lastEntries(ctx, a.db)
	return err
}

func prowlarrClient() *http.Client {
	c := httpclient.New(time.Minute)
	c.CheckRedirect = httpclient.RedirectPolicy(httpclient.WithSameOrigin(true)) // the key stays with Prowlarr
	return c
}
