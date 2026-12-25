package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

// savedFix is what a person says an entry is, in place of the ID map.
type savedFix struct {
	Record mapping.Record `json:"record"`
	At     time.Time      `json:"at"`
}

// SeasonKind says whether an entry stands in a season of its series.
type seasonKind string

// Values lists the kinds.
func (seasonKind) Values() []string { return []string{"", "present", "absent"} }

// place is where an entry of SeaDex stands in Sonarr and Radarr.
type place struct {
	// The number of the series at TVDB.
	TvdbID int `json:"tvdb_id,omitempty" min:"0" max:"999999999"`
	// The season there. 0 with season_kind present is the specials.
	SeasonTvdb int `json:"season_tvdb,omitempty" min:"0" max:"9999"`
	// present when the entry is one season, absent when it is the whole
	// series. Left out, a season above 0 counts.
	SeasonKind seasonKind `json:"season_kind,omitempty"`
	// The numbers of the films at TMDB, for Radarr.
	TmdbMovies []int `json:"tmdb_movies,omitempty" max:"50"`
	// The number at AniDB. With it the entry keeps what the ID map knows about
	// the episodes of that anime.
	AniDBID int `json:"anidb_id,omitempty" min:"0" max:"999999999"`
}

// correction is a place somebody gave an entry in place of the ID map's.
type correction struct {
	// The entry's number at AniList, as in the address of its SeaDex page.
	AniListID int `json:"anilist_id" min:"1" max:"999999999"`
	place
}

// savedCorrection is a correction beside what it corrects.
type savedCorrection struct {
	correction
	Saved time.Time `json:"saved"`
	// What the ID map says by itself, null when it does not know the entry.
	Map *place `json:"map"`
}

func placeOf(r *mapping.Record) place {
	return place{TvdbID: r.TvdbID, SeasonTvdb: r.SeasonTvdb, SeasonKind: seasonKind(r.SeasonKind), TmdbMovies: r.TmdbMovies, AniDBID: r.AniDBID}
}

func (c *correction) record() mapping.Record {
	return mapping.Record{
		AniListID: c.AniListID, TvdbID: c.TvdbID, SeasonTvdb: c.SeasonTvdb, SeasonKind: mapping.SeasonKind(c.SeasonKind), TmdbMovies: c.TmdbMovies, AniDBID: c.AniDBID,
	}
}

// faultNowhere is the fault of a correction that leads to no server.
const faultNowhere = "names_nothing"

// check refuses a correction that would only make its entry disappear.
func (c *correction) check(path string) error {
	if i := slices.IndexFunc(c.TmdbMovies, func(id int) bool { return id < 1 }); i >= 0 {
		return api.Faulty(fmt.Sprintf("%stmdb_movies[%d]", path, i), "out_of_range")
	}
	if r := c.record(); !r.HasRoute() {
		return api.Faulty(path+"tvdb_id", faultNowhere)
	}
	return nil
}

// judged is what a correction does to the library list.
type judged struct {
	// The lines it touches as they stand in the list.
	Before []Title `json:"before"`
	// The same with the correction. An entry whose title is not in the library
	// has no line.
	After []Title `json:"after"`
	// Lines of other entries that stand in the same season or film already and
	// stay as they are.
	Beside []Title `json:"beside"`
}

type correctionRef struct {
	AniListID int `path:"anilist_id" min:"1" max:"999999999"`
}

type correctionSave struct {
	AniListID int `path:"anilist_id" min:"1" max:"999999999"`
	Body      place
}

type correctionTry struct{ Body correction }

type correctionImport struct{ Body correctionList }

// correctionList are many of them.
type correctionList struct {
	// All of them are saved, or none. What is there for the same entry goes.
	Items []correction `json:"items" min:"1" max:"2000"`
}

// imported says how many corrections came in.
type imported struct {
	Saved int `json:"saved"`
}

// The refusals of the corrections.
var (
	noEntry      = api.Code{Name: "not_on_seadex", Status: http.StatusNotFound, About: "SeaDex has no entry with this AniList number, or it was not read yet."}
	noCorrection = api.Code{Name: "no_such_correction", Status: http.StatusNotFound, About: "This entry has no correction."}
	listMoved    = api.Code{Name: "list_changed", Status: http.StatusConflict, About: "A check changed the library list meanwhile. Nothing was saved; send it again."}
)

func (a *App) correctionCalls() []api.Call {
	return []api.Call{
		{
			Name: "corrections.list", Method: http.MethodGet, Path: "/api/corrections", Needs: libraryRead, Shows: []string{kindCorrections},
			About:  "Lists the corrections of the ID map. corrections.import takes the items as they are given here.",
			Handle: api.Do(a.listCorrections),
		},
		{
			Name: "corrections.try", Method: http.MethodPost, Path: "/api/corrections/try", Needs: correctionsEdit, MayNeed: []string{libraryRead}, Codes: []api.Code{noEntry},
			About: "Shows what a correction would do to the library list, and saves nothing.",
			Handle: api.Do(showing(func(ctx context.Context, in correctionTry) (judged, error) {
				if err := in.Body.check(""); err != nil {
					return judged{}, err
				}
				return a.tryCorrection(ctx, in.Body.record())
			})),
		},
		{
			Name: "corrections.save", Method: http.MethodPut, Path: "/api/corrections/{anilist_id}", Needs: correctionsEdit, MayNeed: []string{libraryRead}, Codes: []api.Code{listMoved},
			About: "Says where an entry of SeaDex stands in Sonarr and Radarr, in place of all the ID map says about it. The library list follows at once, the feed with the next full check.",
			Handle: api.Do(showing(func(ctx context.Context, in correctionSave) (judged, error) {
				c := correction{AniListID: in.AniListID, place: in.Body}
				if err := c.check(""); err != nil {
					return judged{}, err
				}
				return a.changeCorrections(ctx, []mapping.Record{c.record()}, nil)
			})),
		},
		{
			Name: "corrections.remove", Method: http.MethodDelete, Path: "/api/corrections/{anilist_id}", Needs: correctionsEdit, MayNeed: []string{libraryRead}, Codes: []api.Code{noCorrection, listMoved},
			About: "Takes a correction back. The ID map counts again.",
			Handle: api.Do(showing(func(ctx context.Context, in correctionRef) (judged, error) {
				return a.changeCorrections(ctx, nil, []int{in.AniListID})
			})),
		},
		{
			Name: "corrections.import", Method: http.MethodPost, Path: "/api/corrections/import", Needs: correctionsEdit, Codes: []api.Code{listMoved},
			About: "Saves many corrections at once. The records of an overrides.json of version 2 fit as they are.",
			Handle: api.Do(func(ctx context.Context, in correctionImport) (imported, error) {
				records, seen := make([]mapping.Record, len(in.Body.Items)), map[int]bool{}
				for i := range in.Body.Items {
					c := &in.Body.Items[i]
					path := fmt.Sprintf("items[%d].", i)
					if err := c.check(path); err != nil {
						return imported{}, err
					}
					if seen[c.AniListID] {
						return imported{}, api.Faulty(path+"anilist_id", "repeated")
					}
					seen[c.AniListID], records[i] = true, c.record()
				}
				_, err := a.changeCorrections(ctx, records, nil)
				return imported{Saved: len(records)}, err
			}),
		},
	}
}

// showing asks for the right to see the library before f answers with lines of
// it.
func showing[In any](f func(context.Context, In) (judged, error)) func(context.Context, In) (judged, error) {
	return func(ctx context.Context, in In) (judged, error) {
		if err := api.May(ctx, libraryRead); err != nil {
			return judged{}, err
		}
		return f(ctx, in)
	}
}

func (a *App) listCorrections(ctx context.Context, _ struct{}) (list api.List[savedCorrection], err error) {
	list.Items = []savedCorrection{}
	var own mapping.Cache
	err = a.db.View(ctx, func(r *bolttable.ReadTx) (err error) {
		if own, _, err = idMaps.Get(r, sourceIDMap); err != nil {
			return err
		}
		return each(r, corrections, func(_ int64, c *savedFix) {
			fix := correction{AniListID: c.Record.AniListID, place: placeOf(&c.Record)}
			list.Items = append(list.Items, savedCorrection{correction: fix, Saved: c.At})
		})
	})
	index := own.Index(nil)
	for i := range list.Items {
		if r, there := index.Lookup(list.Items[i].AniListID); there {
			p := placeOf(&r)
			list.Items[i].Map = &p
		}
	}
	return list, err
}

// savedCorrections are all corrections by their entry.
func savedCorrections(r *bolttable.ReadTx) (list []mapping.Record, err error) {
	err = each(r, corrections, func(_ int64, c *savedFix) { list = append(list, c.Record) })
	return list, err
}

func sameRecords(a, b []mapping.Record) bool {
	return slices.EqualFunc(a, b, func(x, y mapping.Record) bool {
		return x.AniListID == y.AniListID && x.TvdbID == y.TvdbID && x.SeasonTvdb == y.SeasonTvdb && x.SeasonKind == y.SeasonKind && x.AniDBID == y.AniDBID && slices.Equal(x.TmdbMovies, y.TmdbMovies)
	})
}

// corrected is all with put laid over it and without gone.
func corrected(all, put []mapping.Record, gone []int) []mapping.Record {
	out := slices.DeleteFunc(slices.Clone(all), func(r mapping.Record) bool {
		return slices.Contains(gone, r.AniListID) || slices.ContainsFunc(put, func(p mapping.Record) bool { return p.AniListID == r.AniListID })
	})
	return append(out, put...)
}

// anew is the library list worked out from what is stored.
type anew struct {
	policy policy
	at     time.Time // the comparison the stored list is from
	rows   map[string]Title
	listed []int // the entries of SeaDex
}

// judge works out the library list anew with the corrections change makes of
// the saved ones. All of it: an entry that moves leaves one title without an
// entry and may take the place of another. It reads nothing from outside; an
// entry whose name nobody knows waits for the next full check.
func (a *App) judge(ctx context.Context, change func([]mapping.Record) []mapping.Record) (n anew, err error) {
	a.judging.Lock() // each holds all of SeaDex in memory
	defer a.judging.Unlock()
	if ctx.Err() != nil {
		return n, ctx.Err() // nobody waits for it any more
	}
	if n.policy, err = a.policy(ctx); err != nil {
		return n, err
	}
	w, err := loadWorld(ctx, a.db, n.policy.conn.ids())
	if err != nil {
		return n, err
	}
	n.at = w.readings[comparison].At
	if w.entries, err = lastEntries(ctx, a.db); err != nil || n.at.IsZero() {
		return n, err // without a list there is nothing to change in it
	}
	for i := range w.entries {
		n.listed = append(n.listed, w.entries[i].AniListID)
	}
	snap := w.library(n.policy.conn.Servers)
	n.rows, _ = a.compare(ctx, &w, &snap, w.idMap.Index(change(n.policy.corrections)), &n.policy, nobody{})
	return n, ctx.Err()
}

// nobody stands for AniList where nothing outside is asked.
type nobody struct{}

func (nobody) Fetch(context.Context, int) (anilist.Media, error) { return anilist.Media{}, errNotAsked }

func (nobody) FetchMany(context.Context, []int) (anilist.BatchResult, error) {
	return anilist.BatchResult{}, errNotAsked
}

var errNotAsked = errors.New("AniList is asked in a full check only")

func (a *App) tryCorrection(ctx context.Context, c mapping.Record) (judged, error) {
	n, err := a.judge(ctx, func(all []mapping.Record) []mapping.Record { return corrected(all, []mapping.Record{c}, nil) })
	if err != nil {
		return judged{}, err
	}
	if !slices.Contains(n.listed, c.AniListID) {
		return judged{}, api.Refuse(noEntry, "")
	}
	var j judged
	err = a.db.View(ctx, func(r *bolttable.ReadTx) (err error) {
		j, err = n.beside(r, []int{c.AniListID})
		return err
	})
	return j, err
}

// changeCorrections saves put and removes gone, and with them the list they
// make. When a check saved another list meanwhile, it is worked out again.
func (a *App) changeCorrections(ctx context.Context, put []mapping.Record, gone []int) (judged, error) {
	ids := slices.Clone(gone)
	for i := range put {
		ids = append(ids, put[i].AniListID)
	}
	for range 3 {
		n, err := a.judge(ctx, func(all []mapping.Record) []mapping.Record { return corrected(all, put, gone) })
		if err != nil {
			return judged{}, err
		}
		var j judged
		err = a.db.Update(ctx, func(tx *bolttable.Tx) (err error) {
			j, err = n.save(tx, put, gone, ids)
			return err
		})
		if !errors.Is(err, errOutOfStep) {
			return j, err
		}
	}
	return judged{}, api.Refuse(listMoved, "")
}

// save writes the corrections and the list they make, and shows what changes
// for the entries ids.
func (n *anew) save(tx *bolttable.Tx, put []mapping.Record, gone, ids []int) (judged, error) {
	if err := n.current(tx.Read()); err != nil {
		return judged{}, err
	}
	j, err := n.beside(tx.Read(), ids)
	if err != nil {
		return judged{}, err
	}
	if err := saveCorrections(tx, put, gone); err != nil || n.at.IsZero() {
		return j, err
	}
	return j, replace(tx, titles, n.rows)
}

// current is errOutOfStep when the store moved on since n was worked out.
func (n *anew) current(r *bolttable.ReadTx) error {
	now, err := policyIn(r)
	if err != nil {
		return err
	}
	last, _, err := readings.Get(r, comparison)
	if err == nil && (!now.same(&n.policy) || !last.At.Equal(n.at)) {
		return errOutOfStep
	}
	return err
}

var errOutOfStep = errors.New("the list changed meanwhile")

func saveCorrections(tx *bolttable.Tx, put []mapping.Record, gone []int) error {
	at := time.Now().UTC()
	for i := range put {
		if err := corrections.Put(tx, int64(put[i].AniListID), &savedFix{Record: put[i], At: at}); err != nil {
			return err
		}
	}
	for _, id := range gone {
		if there, err := corrections.Delete(tx, int64(id)); err != nil {
			return err
		} else if !there {
			return api.Refuse(noCorrection, "")
		}
	}
	return nil
}

// beside puts the stored list and n side by side: the lines that differ, and
// those of the entries ids in any case.
func (n *anew) beside(r *bolttable.ReadTx, ids []int) (judged, error) {
	before, after := map[string]Title{}, maps.Clone(n.rows)
	err := each(r, titles, func(id string, t *Title) {
		if now, stays := n.rows[id]; stays && reflect.DeepEqual(now, *t) && !slices.Contains(ids, t.AniListID) {
			delete(after, id)
			return
		}
		before[id] = *t
	})
	beside := map[string]Title{}
	for _, t := range after {
		for id, other := range n.rows {
			if _, moves := after[id]; !moves && slices.Contains(ids, t.AniListID) && other.Season == t.Season && sameItem(id, t.ID) {
				beside[id] = other
			}
		}
	}
	return judged{Before: inOrder(before), After: inOrder(after), Beside: inOrder(beside)}, err
}

// sameItem reports whether two lines are of one series or film: all but the
// entry at the end is the same.
func sameItem(a, b string) bool {
	return a[:strings.LastIndexByte(a, ':')] == b[:strings.LastIndexByte(b, ':')]
}

func inOrder(rows map[string]Title) []Title {
	out := make([]Title, 0, len(rows))
	for _, t := range rows {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b Title) int { return strings.Compare(a.sortKey(), b.sortKey()) })
	return out
}

// library is what the servers hold, in one.
func (w *world) library(servers []LibraryServer) library.Snapshot {
	snap := library.Snapshot{TakenAt: time.Now().UTC()}
	for i := range servers {
		snap.Items = append(snap.Items, w.items[servers[i].ID]...)
	}
	return snap
}
