package scout

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// verifyArr is a Sonarr that serves both the full walk and the by-id reads,
// and counts every call. Its methods are the arr's GETs only.
type verifyArr struct {
	byIDErr  error
	filesErr error
	// onByID runs inside SeriesByID, before it answers.
	onByID   func()
	files    map[int][]sonarr.EpisodeFile
	episodes map[int][]sonarr.Episode
	// filesErrFor fails EpisodeFiles for the series it names.
	filesErrFor map[int]error
	// hang makes SeriesByID answer only when its context ends, with byIDErr
	// when set, else the context's error.
	hang   bool
	calls  map[string]int
	series []sonarr.Series
	mu     sync.Mutex
	gone   bool
}

func (a *verifyArr) count(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.calls == nil {
		a.calls = map[string]int{}
	}
	a.calls[name]++
}

func (a *verifyArr) callCount(name string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls[name]
}

// aired is s in the order it is set to, aired order when none is.
func aired(s sonarr.Series) sonarr.Series {
	if s.Order.Type == "" {
		s.Order = sonarr.Order{Type: "official", Name: "Aired Order", Official: true}
	}
	return s
}

func (a *verifyArr) Pin(context.Context) (arrwalk.SonarrPass, error) { return a, nil }

func (*verifyArr) Binding() *callgate.Binding { return testBinding() }

func (a *verifyArr) PinItems(context.Context) (arrwalk.SonarrItemPass, error) {
	a.count("PinItems")
	return a, nil
}

func (a *verifyArr) Series(context.Context) ([]sonarr.Series, error) {
	a.count("Series")
	out := make([]sonarr.Series, 0, len(a.series))
	for _, s := range a.series {
		out = append(out, aired(s))
	}
	return out, nil
}

func (a *verifyArr) SeriesByID(ctx context.Context, id int) (sonarr.Series, bool, error) {
	a.count("SeriesByID")
	if a.onByID != nil {
		a.onByID()
	}
	if a.hang {
		<-ctx.Done()
		if a.byIDErr != nil {
			return sonarr.Series{}, false, a.byIDErr
		}
		return sonarr.Series{}, false, ctx.Err()
	}
	if a.byIDErr != nil {
		return sonarr.Series{}, false, a.byIDErr
	}
	if a.gone {
		return sonarr.Series{}, false, nil
	}
	for _, s := range a.series {
		if s.ID == id {
			return aired(s), true, nil
		}
	}
	return sonarr.Series{}, false, nil
}

func (a *verifyArr) EpisodeFiles(_ context.Context, id int) ([]sonarr.EpisodeFile, error) {
	a.count("EpisodeFiles")
	if err := a.filesErrFor[id]; err != nil {
		return nil, err
	}
	if a.filesErr != nil && a.callCount("SeriesByID") > 0 {
		return nil, a.filesErr
	}
	return a.files[id], nil
}

func (a *verifyArr) Episodes(_ context.Context, id int) ([]sonarr.Episode, error) {
	a.count("Episodes")
	return a.episodes[id], nil
}

func (a *verifyArr) Tags(context.Context) ([]arrapi.Tag, error) { return nil, nil }

var (
	frierenCopy = view.Key{Arr: library.ArrSonarr, AniListID: 154587}
	// frierenS2Copy is the second AniList entry mapped to Frieren's one
	// Sonarr series, on its season 2.
	frierenS2Copy = view.Key{Arr: library.ArrSonarr, AniListID: 182255}
	// sharedCopy is an entry on its own series 8 that also lists frierenAlt.
	sharedCopy = view.Key{Arr: library.ArrSonarr, AniListID: 300}
	// otherShowCopy is otherShow's entry on its own series 9.
	otherShowCopy = view.Key{Arr: library.ArrSonarr, AniListID: otherShow.AniListID}
)

// opFixtureWrite is a test's own write to the fixture's store.
var opFixtureWrite = store.Op{Name: "test.fixture", Kind: store.KindAction}

// verifyFixture is a scout whose one full check stored Frieren's Sonarr
// copy holding Erai-raws, against SeaDex's SubsPlease best.
type verifyFixture struct {
	scout  *Scout
	st     *StoreState
	arr    *verifyArr
	served *indexer.Feed
	feed   *indexer.Tables
	sd     *fakeSeaDex
	// feedAge moves the feed writer's clock ahead of the wall clock.
	feedAge time.Duration
}

// frierenAlt and otherShow are curated after the baseline, so the second
// full check journals both; frierenS2Alt is frierenAlt's twin on season 2.
var (
	frierenAlt = seadex.Torrent{
		ReleaseGroup: "SubsPlease", Tracker: "Nyaa", InfoHash: "def", URL: "https://nyaa.si/view/3",
		Files: []seadex.File{{Name: "Frieren S01E02 1080p.mkv", Length: 1}},
	}
	frierenS2Alt = seadex.Torrent{
		ReleaseGroup: "SubsPlease", Tracker: "Nyaa", InfoHash: "s2b", URL: "https://nyaa.si/view/6",
		Files: []seadex.File{{Name: "Frieren S02E02 1080p.mkv", Length: 1}},
	}
	otherShow = seadex.Entry{AniListID: 999, Torrents: []seadex.Torrent{{
		ReleaseGroup: "Okay-Subs", Tracker: "Nyaa", InfoHash: "fed", URL: "https://nyaa.si/view/4", IsBest: true,
		Files: []seadex.File{{Name: "Other Show S01E01 1080p.mkv", Length: 1}},
	}}}
)

// verifyOptions shape a verifyFixture.
type verifyOptions struct {
	// feed serves a Nyaa feed whose journal holds frierenAlt and otherShow's
	// release (and frierenS2Alt with sibling).
	feed bool
	// sibling maps frierenS2Copy's entry to the same series, holding
	// Erai-raws on season 2 against a SubsPlease best.
	sibling bool
	// shared maps sharedCopy's entry to series 8 "Other", whose entry lists
	// frierenAlt too, so its holder titles that release.
	shared bool
	// otherSeries maps otherShow to series 9 "Other Show".
	otherSeries bool
	// excludeBroken keeps a release SeaDex tags Broken out of the feed.
	excludeBroken bool
	// dvdOrder serves Frieren in DVD order, its one file on DVD S1E1, which
	// animap places as aired S1E1 (TVDB episode 9001) beside aired S1E2 (9002).
	dvdOrder bool
}

func newVerifyFixture(t *testing.T) *verifyFixture {
	t.Helper()
	return newVerifyFixtureWith(t, verifyOptions{})
}

func newFeedVerifyFixture(t *testing.T) *verifyFixture {
	t.Helper()
	return newVerifyFixtureWith(t, verifyOptions{feed: true})
}

func newVerifyFixtureWith(t *testing.T, o verifyOptions) *verifyFixture {
	t.Helper()
	arr := &verifyArr{
		series:   []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files:    map[int][]sonarr.EpisodeFile{7: {{ID: 70, Season: 1, ReleaseGroup: "Erai-raws", Size: 100}}},
		episodes: map[int][]sonarr.Episode{7: {{ID: 700, Season: 1, Number: 1, HasFile: true, FileID: 70, TVDBID: 9001}}},
	}
	cache := frierenMappingCache()
	entries := seadexFrierenEntry()
	if o.sibling {
		arr.files[7] = append(arr.files[7], sonarr.EpisodeFile{ID: 72, Season: 2, ReleaseGroup: "Erai-raws", Size: 100})
		arr.episodes[7] = append(arr.episodes[7], sonarr.Episode{ID: 720, Season: 2, Number: 1, HasFile: true, FileID: 72, TVDBID: 9201})
		cache.Records = append(cache.Records, mapping.Record{AniListID: frierenS2Copy.AniListID, TvdbID: 123, SeasonTvdb: 2})
		entries = append(entries, seadex.Entry{AniListID: frierenS2Copy.AniListID, Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease", Tracker: "Nyaa", InfoHash: "s2a", URL: "https://nyaa.si/view/5", IsBest: true,
			Files: []seadex.File{{Name: "Frieren S02E01 1080p.mkv", Length: 1}},
		}}})
	}
	if o.shared {
		arr.series = append(arr.series, sonarr.Series{ID: 8, Title: "Other", IDs: sonarr.ExternalIDs{TVDB: 456}, Year: 2020})
		arr.files[8] = []sonarr.EpisodeFile{{ID: 80, Season: 1, ReleaseGroup: "Erai-raws", Size: 100}}
		arr.episodes[8] = []sonarr.Episode{{ID: 800, Season: 1, Number: 1, HasFile: true, FileID: 80, TVDBID: 9801}}
		cache.Records = append(cache.Records, mapping.Record{AniListID: sharedCopy.AniListID, TvdbID: 456, SeasonTvdb: 1})
		entries = append(entries, seadex.Entry{AniListID: sharedCopy.AniListID, Torrents: []seadex.Torrent{{
			ReleaseGroup: "SubsPlease", Tracker: "Nyaa", InfoHash: "o1", URL: "https://nyaa.si/view/8", IsBest: true,
			Files: []seadex.File{{Name: "Other S01E01 1080p.mkv", Length: 1}},
		}}})
	}
	if o.otherSeries {
		arr.series = append(arr.series, sonarr.Series{ID: 9, Title: "Other Show", IDs: sonarr.ExternalIDs{TVDB: 789}, Year: 2021})
		arr.files[9] = []sonarr.EpisodeFile{{ID: 90, Season: 1, ReleaseGroup: "Erai-raws", Size: 100}}
		arr.episodes[9] = []sonarr.Episode{{ID: 900, Season: 1, Number: 1, HasFile: true, FileID: 90, TVDBID: 9901}}
		cache.Records = append(cache.Records, mapping.Record{AniListID: otherShow.AniListID, TvdbID: 789, SeasonTvdb: 1})
	}
	if o.dvdOrder {
		arr.series[0].Order = sonarr.Order{Type: "dvd", Name: "DVD Order"}
		arr.episodes[7] = append(arr.episodes[7], sonarr.Episode{ID: 701, Season: 1, Number: 2, TVDBID: 9002})
		cache.Records[0].AniDBID, cache.Records[0].SeasonKind = 17617, mapping.SeasonPresent
		cache.Mappings = map[int]mapping.Mapping{17617: {
			Placements: []mapping.Placement{{Season: 1, Episode: 1, TVDBID: 9001}, {Season: 1, Episode: 2, TVDBID: 9002}}, PlacementsTvdb: 123,
		}}
	}
	var feedTables *indexer.Tables
	var st *StoreState
	if o.feed {
		st, feedTables = openFeedStoreState(t, filepath.Join(t.TempDir(), "seadex-scout.db"))
	} else {
		st = openStoreState(t, filepath.Join(t.TempDir(), "seadex-scout.db"))
	}
	if err := st.Save(t.Context(), asLoaded(t, st, &State{Mapping: cache})); err != nil {
		t.Fatal(err)
	}
	logger := scoutTestLogger()
	sd := &fakeSeaDex{entries: entries}
	deps := &Deps{
		Logger:             logger,
		Store:              st,
		Library:            arrwalk.NewWalker(&arrwalk.Config{Sonarr: arr, Logger: logger}),
		ConnectionsVersion: storedConnections(t, st),
		Mapping:            fakeMapping{},
		SeaDex:             sd,
		Matcher:            match.New(match.Config{AniList: notFoundAniList{}, Logger: logger}),
	}
	if o.dvdOrder {
		deps.Mapping = placedMapping{}
	}
	f := &verifyFixture{st: st, arr: arr, sd: sd, feed: feedTables}
	if o.feed {
		f.served = &indexer.Feed{}
		cfg := &indexer.FeedWriterConfig{
			Store:  st.db,
			Tables: feedTables,
			Feed:   f.served,
			Now:    func() time.Time { return time.Now().Add(f.feedAge) },
			Live: func() *indexer.UpstreamConfig {
				c := indexer.UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api"}
				return &c
			},
		}
		if o.excludeBroken {
			saveFilters(t, st, &settings.Filters{ExcludeTags: map[string][]string{"broken": {"feed"}}})
		}
		deps.Feed = indexer.NewFeedWriter(cfg, logger, nil)
		deps.Indexer = feedOn
		sd.entries = append(sd.entries, seadex.Entry{AniListID: otherShow.AniListID})
	}
	f.scout = New(deps)
	full := func(what string) {
		if f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}).Failed {
			t.Fatalf("the %s full check failed", what)
		}
	}
	full("seeding")
	if o.feed {
		journaled := []*seadex.Torrent{&frierenAlt, &otherShow.Torrents[0]}
		sd.entries[0].Torrents = append(sd.entries[0].Torrents, frierenAlt)
		sd.entries[len(sd.entries)-1] = otherShow
		for i := range sd.entries {
			switch id := sd.entries[i].AniListID; {
			case o.sibling && id == frierenS2Copy.AniListID:
				sd.entries[i].Torrents = append(sd.entries[i].Torrents, frierenS2Alt)
				journaled = append(journaled, &frierenS2Alt)
			case o.shared && id == sharedCopy.AniListID:
				sd.entries[i].Torrents = append(sd.entries[i].Torrents, frierenAlt)
			}
		}
		full("journaling")
		items, _ := feedSubjects(t, st, 0)
		for _, tr := range journaled {
			if !slices.Contains(items, indexer.Identities(tr)[0]) {
				t.Fatalf("the journal holds %q, want %s journaled", items, tr.URL)
			}
		}
	}
	seeded := []view.Key{frierenCopy}
	if o.sibling {
		seeded = append(seeded, frierenS2Copy)
	}
	if o.shared {
		seeded = append(seeded, sharedCopy)
	}
	for _, k := range seeded {
		if c, found := f.copyOf(t, k); !found || c.Judged.Action != string(wire.ActionBetterRelease) {
			t.Fatalf("seeded copy %v = %+v (found %v), want a better_release finding", k, c, found)
		}
	}
	arr.calls = nil
	return f
}

// revHead is the store's newest commit revision.
func revHead(t *testing.T, s *StoreState) uint64 {
	t.Helper()
	var rev uint64
	err := s.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(0, 1<<20)
		for _, c := range page.Changes {
			rev = max(rev, c.Rev)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

// feedSubjects are the feed.items keys and feed.owners AniList ids the
// commits after revision after wrote.
func feedSubjects(t *testing.T, s *StoreState, after uint64) (items []string, owners []uint64) {
	t.Helper()
	err := s.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(after, 1<<20)
		for _, c := range page.Changes {
			for _, sub := range c.Subjects {
				switch sub[0] {
				case store.FeedItems.Prefix:
					items = append(items, string(sub[1:]))
				case store.FeedOwners.Prefix:
					owners = append(owners, binary.BigEndian.Uint64(sub[1:]))
				}
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return items, owners
}

func (f *verifyFixture) copy(t *testing.T) (view.Copy, bool) {
	t.Helper()
	return f.copyOf(t, frierenCopy)
}

func (f *verifyFixture) copyOf(t *testing.T, k view.Key) (view.Copy, bool) {
	t.Helper()
	var c view.Copy
	var found bool
	if err := f.st.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { c, found, err = f.st.t.View.Get(r, k); return err }); err != nil {
		t.Fatal(err)
	}
	return c, found
}

// dismiss dismisses each of keys against its stored release_key.
func (f *verifyFixture) dismiss(t *testing.T, keys ...view.Key) {
	t.Helper()
	for _, k := range keys {
		c, _ := f.copyOf(t, k)
		err := f.st.db.Write(t.Context(), opFixtureWrite, func(tx *store.Tx) error {
			return f.st.t.Triage.Dismiss(tx, k, c.Judged.ReleaseKey, time.Now())
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// dismissed reports whether k's dismissal stands.
func (f *verifyFixture) dismissed(t *testing.T, k view.Key) bool {
	t.Helper()
	var found bool
	if err := f.st.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { _, found, err = f.st.t.Triage.Dismissal(r, k); return err }); err != nil {
		t.Fatal(err)
	}
	return found
}

func (f *verifyFixture) head(t *testing.T) uint64 {
	t.Helper()
	var head uint64
	if err := f.st.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { head, err = f.st.db.SeqHead(r); return err }); err != nil {
		t.Fatal(err)
	}
	return head
}

func (f *verifyFixture) verify(t *testing.T) CopyCheck {
	t.Helper()
	return f.verifyCopy(t, frierenCopy)
}

// verifyCopy is the open check of k's entry, which holds k alone.
func (f *verifyFixture) verifyCopy(t *testing.T, k view.Key) CopyCheck {
	t.Helper()
	got, err := f.scout.VerifyEntry(t.Context(), f.st, k.AniListID)
	if err != nil {
		t.Fatalf("VerifyEntry: %v", err)
	}
	if len(got) != 1 || got[0].Key != k {
		t.Fatalf("VerifyEntry answered %+v, want one answer for %v", got, k)
	}
	return got[0]
}

// openAndRecheck is the open check of k's entry answering updated, then the
// entry re-check the route queues for it, published.
func (f *verifyFixture) openAndRecheck(t *testing.T, k view.Key) {
	t.Helper()
	if got := f.verifyCopy(t, k); got.Answer != CheckUpdated {
		t.Fatalf("the open check of %v = %+v, want updated", k, got)
	}
	if rep := f.recheck(t, k.AniListID); rep.Failed || rep.Degraded != "" {
		t.Fatalf("the entry re-check of %d = %+v, want a clean pass", k.AniListID, rep)
	}
}

// offering is k's stored feed offering of tr, nil when it has none.
func (f *verifyFixture) offering(t *testing.T, k view.Key, tr *seadex.Torrent) *view.FeedOffering {
	t.Helper()
	c, _ := f.copyOf(t, k)
	id := finding.ReleaseIdentity(tr.InfoHash, tr.URL)
	if i := slices.IndexFunc(c.Judged.Feed, func(o view.FeedOffering) bool { return o.Release == id }); i >= 0 {
		return &c.Judged.Feed[i]
	}
	return nil
}

// readsOnly fails when the check read a copy's series more than once or
// listed the whole library.
func (f *verifyFixture) readsOnly(t *testing.T) {
	t.Helper()
	if n := f.arr.callCount("SeriesByID"); n != 1 {
		t.Errorf("SeriesByID calls = %d, want one per copy", n)
	}
	if n := f.arr.callCount("Series"); n != 0 {
		t.Errorf("the open check listed the whole library %d times", n)
	}
}

func TestVerifyEntryReadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newVerifyFixture(t)
		f.arr.hang = true
		start := time.Now()
		got := f.verify(t)
		want := arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 10_000}
		if got.Answer != CheckError || got.Failure != want {
			t.Errorf("answer = %+v, want error with %+v", got, want)
		}
		if waited := time.Since(start); waited != 10*time.Second {
			t.Errorf("the check waited %v for the arr, want 10s", waited)
		}
		if _, found := f.copy(t); !found {
			t.Error("a timed-out read deleted the copy")
		}
	})
}

func TestVerifyEntryClassifiesALateError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newVerifyFixture(t)
		f.arr.hang = true
		f.arr.byIDErr = &arrapi.StatusError{Code: http.StatusUnauthorized}
		got := f.verify(t)
		want := arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: http.StatusUnauthorized}
		if got.Answer != CheckError || got.Failure != want {
			t.Errorf("answer = %+v, want error with %+v", got, want)
		}
	})
}

func TestEntryRecheckRejudgesAnOrderTranslatedSeries(t *testing.T) {
	f := newVerifyFixtureWith(t, verifyOptions{dvdOrder: true})
	before, _ := f.copy(t)
	if before.Judged.OrderType != "dvd" || before.Judged.Numbering != "same" {
		t.Fatalf("seeded copy order %q numbering %q, want dvd and same", before.Judged.OrderType, before.Judged.Numbering)
	}
	// Sonarr's DVD order now puts the season's two episodes, TVDB 9001 and
	// 9002, in DVD season 2, and the file sits on DVD S2E1.
	f.arr.files[7] = []sonarr.EpisodeFile{{ID: 71, Season: 2, ReleaseGroup: "Erai-raws", Size: 100}}
	f.arr.episodes[7] = []sonarr.Episode{
		{ID: 700, Season: 2, Number: 1, HasFile: true, FileID: 71, TVDBID: 9001},
		{ID: 701, Season: 2, Number: 2, TVDBID: 9002},
	}
	f.openAndRecheck(t, frierenCopy)
	after, _ := f.copy(t)
	j := after.Judged
	wantAired := []view.Episode{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}}
	if j.OrderType != "dvd" || j.Numbering != "differs" || j.Scope.Kind != "season" || j.Scope.Season != 2 || !slices.Equal(j.Aired, wantAired) {
		t.Errorf("re-judged copy order %q numbering %q scope %+v aired %v, want dvd, differs, season 2, aired %v",
			j.OrderType, j.Numbering, j.Scope, j.Aired, wantAired)
	}
}

func TestVerifyEntry(t *testing.T) {
	t.Run("changed files answer updated with what the arr returned and commit nothing", func(t *testing.T) {
		f := newVerifyFixture(t)
		before, _ := f.copy(t)
		f.arr.files[7] = []sonarr.EpisodeFile{{Season: 1, ReleaseGroup: "SubsPlease"}}
		changes := storeChanges(t, f.st)
		got := f.verify(t)
		subsPlease := release.NormalizeGroup("SubsPlease")
		if got.Answer != CheckUpdated || !slices.Contains(got.Item.Groups, subsPlease) {
			t.Errorf("answer = %+v, want updated with the arr's groups", got)
		}
		if after := storeChanges(t, f.st); after != changes {
			t.Errorf("the open check recorded %d changes, want none", after-changes)
		}
		if items := libraryRows(t, f.st); len(items) != 1 || slices.Contains(items[0].Groups, subsPlease) {
			t.Errorf("stored library = %+v, want the row the full check stored", items)
		}
		if c, _ := f.copy(t); c.Version != before.Version {
			t.Errorf("the copy's version = %d, want %d unchanged", c.Version, before.Version)
		}
		f.readsOnly(t)
	})

	t.Run("an item the arr no longer has answers gone and commits nothing", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{sibling: true})
		f.dismiss(t, frierenCopy, frierenS2Copy)
		f.arr.gone = true
		changes := storeChanges(t, f.st)
		if got := f.verify(t); got.Answer != CheckGone {
			t.Errorf("answer = %+v, want gone", got)
		}
		if after := storeChanges(t, f.st); after != changes {
			t.Errorf("the open check recorded %d changes, want none", after-changes)
		}
		for _, k := range []view.Key{frierenCopy, frierenS2Copy} {
			if _, found := f.copyOf(t, k); !found || !f.dismissed(t, k) {
				t.Errorf("copy %v: stored %v, dismissed %v; want both kept", k, found, f.dismissed(t, k))
			}
		}
		if items := libraryRows(t, f.st); len(items) != 1 {
			t.Errorf("stored library = %+v, want the series' row kept", items)
		}
	})

	t.Run("an unchanged aired-order series answers same and writes nothing", func(t *testing.T) {
		f := newVerifyFixture(t)
		changes := storeChanges(t, f.st)
		got := f.verify(t)
		if got.Answer != CheckSame {
			t.Errorf("answer = %+v, want same", got)
		}
		if after := storeChanges(t, f.st); after != changes {
			t.Errorf("a same answer recorded %d changes", after-changes)
		}
		f.readsOnly(t)
	})

	t.Run("an aired-order series whose files changed answers same once a full check walked it", func(t *testing.T) {
		f := newVerifyFixture(t)
		f.arr.files[7] = []sonarr.EpisodeFile{{ID: 71, Season: 1, ReleaseGroup: "SubsPlease", Size: 200}}
		f.arr.episodes[7] = []sonarr.Episode{
			{ID: 700, Season: 1, Number: 1, HasFile: true, FileID: 71, TVDBID: 9001},
			{ID: 701, Season: 1, Number: 2, TVDBID: 9002},
		}
		if got := f.verify(t); got.Answer != CheckUpdated || got.Item.EpisodeTVDB[1][2] != 9002 {
			t.Fatalf("answer = %+v, want updated with the arr's episode list", got)
		}
		if !timerPass(t.Context(), f.scout) {
			t.Fatal("the full check failed")
		}
		if got := f.verify(t); got.Answer != CheckSame {
			t.Errorf("answer after the full walk = %+v, want same", got)
		}
	})

	errorCases := []struct {
		arr  func(a *verifyArr)
		want arrwalk.ArrFailure
		name string
	}{
		{
			name: "the series is found and its file list answers 404",
			arr:  func(a *verifyArr) { a.filesErr = &arrapi.StatusError{Code: http.StatusNotFound} },
			want: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: http.StatusNotFound},
		},
		{
			name: "the arr cannot be reached",
			arr:  func(a *verifyArr) { a.byIDErr = errors.New("dial tcp: connection refused") },
			want: arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable},
		},
	}
	for _, tc := range errorCases {
		t.Run(tc.name+" answers error and stores nothing", func(t *testing.T) {
			f := newVerifyFixture(t)
			tc.arr(f.arr)
			changes := storeChanges(t, f.st)
			got := f.verify(t)
			if got.Answer != CheckError || got.Failure.Code != tc.want.Code || got.Failure.Status != tc.want.Status {
				t.Errorf("answer = %+v, want error with %+v", got, tc.want)
			}
			if after := storeChanges(t, f.st); after != changes {
				t.Errorf("an error answer recorded %d changes", after-changes)
			}
			if _, found := f.copy(t); !found {
				t.Error("an error answer deleted the copy")
			}
		})
	}

	t.Run("an entry with no stored copy answers nothing and calls no arr", func(t *testing.T) {
		f := newVerifyFixture(t)
		got, err := f.scout.VerifyEntry(t.Context(), f.st, 999)
		if err != nil || len(got) != 0 {
			t.Errorf("VerifyEntry(999) = %+v, %v; want no answers", got, err)
		}
		if n := f.arr.callCount("PinItems"); n != 0 {
			t.Errorf("the arr saw %d pins", n)
		}
	})
}
