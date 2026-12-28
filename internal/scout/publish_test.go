package scout

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// copyState is how a drawn match's item reads to the walk.
type copyState string

const (
	stateRead            copyState = "read"
	stateFailed          copyState = "failed"
	stateSpecialsUnknown copyState = "specials unknown"
)

// TestFailedSaveIsNotReady runs a full check whose publish fails: the pass
// is not ready, so the next quick check runs a full check again.
func TestFailedSaveIsNotReady(t *testing.T) {
	sea := &fakeSeaDex{entries: []seadex.Entry{placedOVAEntry()}}
	deps := placedOVADeps(scoutTestLogger(), placedOVASonarr(), sea, 96)
	st := deps.Store.(*fakeStore)
	st.saveErr = errors.New("disk full")
	s := newScout(deps)
	s.Run(t.Context(), passes.Request{Kind: passes.KindFull})
	if s.ready {
		t.Error("ready after a full check whose save failed, want the finding set not established")
	}

	st.saveErr = nil
	s.Run(t.Context(), passes.Request{Kind: passes.KindQuick})
	if full, _ := countWindowModes(sea); full != 2 {
		t.Errorf("full fetches = %d, want 2 (the quick check runs the full check the failed save did not establish)", full)
	}
	if got := judgedFindings(st.st.Judgement); len(got) == 0 {
		t.Error("the committed full check judged no finding; the fixture must judge one")
	}
}

// TestHoldsCoverTheJudgedUnit judges one copy per scope kind and reads what
// its row holds: the size, revision and episodes of the unit the scope
// judged, never of the whole item, and nothing where the walk read nothing.
func TestHoldsCoverTheJudgedUnit(t *testing.T) {
	const gib = int64(1) << 30
	rev := func(v int) release.Revision { return release.ParseRevision("[v" + strconv.Itoa(v) + "]") }
	ep := func(file int) library.Episode { return library.Episode{File: file} }
	onFile := func(group string, r release.Revision) library.ListedEpisode {
		return library.ListedEpisode{Group: group, Revision: r, HasFile: true}
	}
	sizes := map[int]int64{1: gib, 2: gib, 3: gib, 4: gib}
	present := mapping.SeasonPresent
	// twoSeasons holds kw at v1 on season 1's one file and oz at v2 on season
	// 2's two files.
	twoSeasons := func() library.Item {
		return library.Item{
			Arr: library.ArrSonarr, HasFile: true, TvdbID: 100, Groups: []string{"kw", "oz"},
			SeasonGroups:    map[int][]string{1: {"kw"}, 2: {"oz"}},
			SeasonRevisions: map[int]map[string]release.Revision{1: {"kw": rev(1)}, 2: {"oz": rev(2)}},
			SeasonEpisodes:  map[int]map[int]library.Episode{1: {1: ep(1)}, 2: {1: ep(2), 2: ep(3)}},
			Revisions:       map[string]release.Revision{"kw": rev(1), "oz": rev(2)},
			FileBytes:       sizes,
		}
	}
	withSpecial := twoSeasons()
	withSpecial.Groups = []string{"kw", "nc", "oz"}
	withSpecial.SeasonGroups[0] = []string{"nc"}
	withSpecial.SeasonRevisions[0] = map[string]release.Revision{"nc": rev(3)}
	withSpecial.SeasonEpisodes[0] = map[int]library.Episode{1: ep(4)}
	withSpecial.Specials = map[int]library.ListedEpisode{1: onFile("nc", rev(3))}
	withSpecial.Revisions["nc"] = rev(3)
	for _, tc := range []struct {
		item     library.Item
		want     view.Holds
		name     string
		rec      mapping.Record
		arr      string
		place    []int
		siblings []int
		// unlisted judges the item through the library alone, with no match.
		unlisted bool
	}{
		{
			// The series also holds season 1 whole; the special's unit is the
			// season-0 bucket alone, which holds no episode of a season.
			name: "an offered special", arr: library.ArrSonarr, rec: mapping.Record{SeasonKind: present},
			item: library.Item{
				Arr: library.ArrSonarr, HasFile: true,
				SeasonGroups:    map[int][]string{0: {"oz"}, 1: {"kw"}},
				SeasonRevisions: map[int]map[string]release.Revision{0: {"oz": rev(2)}, 1: {"kw": rev(1)}},
				SeasonEpisodes:  map[int]map[int]library.Episode{0: {1: ep(1)}, 1: {1: ep(2), 2: ep(3)}},
				Specials:        map[int]library.ListedEpisode{1: onFile("oz", rev(2))},
				Revisions:       map[string]release.Revision{"oz": rev(2), "kw": rev(1)},
				FileBytes:       sizes,
			},
			want: view.Holds{Groups: []string{"oz"}, Revision: "v2", Bytes: gib, BytesKnown: true, Specials: 1, SpecialsKnown: true},
		},
		{
			// The placed episode's file is at v1; the season's other file, which
			// the entry is not placed on, is at v3 and is not the copy's.
			name: "an episodes copy", arr: library.ArrSonarr, rec: mapping.Record{SeasonKind: present, SeasonTvdb: 1}, place: []int{1},
			item: library.Item{
				Arr: library.ArrSonarr, HasFile: true,
				SeasonGroups:    map[int][]string{1: {"kw"}},
				SeasonRevisions: map[int]map[string]release.Revision{1: {"kw": rev(3)}},
				SeasonEpisodes:  map[int]map[int]library.Episode{1: {1: ep(1), 2: ep(2)}},
				Listed:          map[int]map[int]library.ListedEpisode{1: {1: onFile("kw", rev(1)), 2: onFile("kw", rev(3))}},
				FileBytes:       sizes,
			},
			want: view.Holds{
				Groups: []string{"kw"}, Revision: "v1", Bytes: gib, BytesKnown: true, Episodes: 1, EpisodesKnown: true, SpecialsKnown: true,
			},
		},
		{
			name: "a season copy of a multi-season series", arr: library.ArrSonarr, rec: mapping.Record{SeasonKind: present, SeasonTvdb: 2},
			item: library.Item{
				Arr: library.ArrSonarr, HasFile: true,
				SeasonGroups:    map[int][]string{1: {"kw"}, 2: {"oz"}},
				SeasonRevisions: map[int]map[string]release.Revision{1: {"kw": rev(1)}, 2: {"oz": rev(2)}},
				SeasonEpisodes:  map[int]map[int]library.Episode{1: {1: ep(1)}, 2: {1: ep(2), 2: ep(3)}},
				FileBytes:       sizes,
			},
			want: view.Holds{
				Groups: []string{"oz"}, Revision: "v2", Bytes: 2 * gib, BytesKnown: true, Episodes: 2, EpisodesKnown: true, SpecialsKnown: true,
			},
		},
		{
			// The episode-list read failed: the file list still gives the
			// groups and revisions, but no episode, size or special is known.
			name: "a failed episode read", arr: library.ArrSonarr, rec: mapping.Record{SeasonKind: mapping.SeasonAbsent},
			item: library.Item{
				Arr: library.ArrSonarr, HasFile: true,
				SeasonGroups:    map[int][]string{0: {"oz"}, 1: {"kw"}},
				SeasonRevisions: map[int]map[string]release.Revision{0: {"oz": rev(1)}, 1: {"kw": rev(1)}},
				Revisions:       map[string]release.Revision{"oz": rev(1), "kw": rev(1)},
				FileBytes:       sizes,
			},
			want: view.Holds{Groups: []string{"kw"}, Revision: "v1"},
		},
		{
			// Season 2 is a sibling record's, so the whole series is season 1.
			name: "a whole series beside a sibling season", arr: library.ArrSonarr,
			rec: mapping.Record{SeasonKind: mapping.SeasonAbsent}, siblings: []int{2}, item: twoSeasons(),
			want: view.Holds{
				Groups: []string{"kw"}, Revision: "v1", Bytes: gib, BytesKnown: true, Episodes: 1, EpisodesKnown: true, SpecialsKnown: true,
			},
		},
		{
			// Every positive season is the copy's; the season-0 file, nc at v3,
			// is counted only as a special.
			name: "a series SeaDex does not list", arr: library.ArrSonarr, unlisted: true,
			rec: mapping.Record{AniListID: 1, TvdbID: 100, SeasonKind: mapping.SeasonAbsent}, item: withSpecial,
			want: view.Holds{
				Groups: []string{"kw", "oz"}, Revision: "v2", Bytes: 3 * gib, BytesKnown: true,
				Episodes: 3, EpisodesKnown: true, Specials: 1, SpecialsKnown: true,
			},
		},
		{
			name: "a movie", arr: library.ArrRadarr, rec: mapping.Record{TmdbMovies: []int{9}},
			item: library.Item{
				Arr: library.ArrRadarr, HasFile: true, Groups: []string{"oz"},
				Revisions: map[string]release.Revision{"oz": rev(1)}, FileBytes: map[int]int64{4: gib},
			},
			want: view.Holds{Groups: []string{"oz"}, Revision: "v1", Bytes: gib, BytesKnown: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &JudgeInputs{Result: &match.Result{}}
			if tc.unlisted {
				in.Library = &library.Snapshot{Items: []library.Item{tc.item}}
				in.Index = mapping.NewIndex(mapping.Source{Records: []mapping.Record{tc.rec}})
			} else {
				in.Result.Matches = []match.Match{{
					Entry: seadex.Entry{AniListID: 1}, Item: &tc.item, Arr: tc.arr, Record: tc.rec, Episodes: tc.place, SiblingSeasons: tc.siblings,
				}}
			}
			j := Judge(audit.New(audit.Config{}), in)
			c, ok := j.Copies[view.Key{Arr: tc.arr, AniListID: 1}]
			if !ok || c.Shape != view.ShapeJudged {
				t.Fatalf("Judge wrote %+v, want one judged copy", j.Copies)
			}
			if tc.unlisted && c.Judged.Verdict != string(audit.VerdictNotOnSeaDex) {
				t.Errorf("verdict = %q, want %q", c.Judged.Verdict, audit.VerdictNotOnSeaDex)
			}
			if got := c.Judged.Holds; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("holds = %s, want %s", holdsJSON(t, got), holdsJSON(t, tc.want))
			}
		})
	}
}

func holdsJSON(t *testing.T, h view.Holds) string {
	t.Helper()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCancelledPassPublishesNothing(t *testing.T) {
	f := newVerifyFixture(t)
	storetest.Write(t, f.st.db, func(tx *store.Tx) error {
		f.eraiBest()
		_, err := f.st.t.Inputs.PutEntries(tx, f.sd.entries)
		return err
	})
	ids := make(chan uint64, 1)
	var ex *passes.Executor
	cancelling := &cancelOnLoad{StoreState: f.st, cancel: func() {
		if _, err := ex.Cancel(context.Background(), <-ids); err != nil {
			t.Errorf("Cancel: %v", err)
		}
	}}
	logger := scoutTestLogger()
	sc := newScout(&Deps{
		Logger: logger, Store: cancelling, Library: f.scout.library, ConnectionsVersion: storedConnections(t, f.st),
		Mapping: fakeMapping{}, SeaDex: f.sd, Matcher: f.scout.matcher,
	})
	ex = f.executor(t, sc)
	before, _ := f.copy(t)
	tk, err := ex.Submit(passes.Request{Kind: passes.KindReevaluate, Source: passes.SourceUI})
	if err != nil {
		t.Fatal(err)
	}
	ids <- tk.ID
	if out := awaitResult(t, tk); out.OK || out.Reason != "cancelled" {
		t.Errorf("cancelled re-evaluate = %+v, want not OK with reason cancelled", out)
	}
	if rec := f.run(t, tk.ID); rec.Result != passes.ResultCancelled {
		t.Errorf("run = %+v, want cancelled", rec)
	}
	f.unchanged(t, frierenCopy, before)
}

// cancelOnLoad is a StateStore whose first Load runs cancel, so a cancel
// arrives after the pass's last network call and before its publish.
type cancelOnLoad struct {
	*StoreState
	cancel func()
	loaded bool
}

func (c *cancelOnLoad) Load(ctx context.Context) (State, error) {
	st, err := c.StoreState.Load(ctx)
	if !c.loaded {
		c.loaded = true
		c.cancel()
	}
	return st, err
}

func TestJudgedCopyRecordsTheHeadlineRow(t *testing.T) {
	f := &compare.Finding{
		Status: compare.StatusNewerRevision, RecommendedGroup: "G", Tracker: "Nyaa",
		TorrentURL: "http://nyaa.si/view/9", ReleaseURL: "https://nyaa.si/view/9",
		HeadlineRevision: release.ArrRevision(2, false),
	}
	cv := audit.CopyVerdict{Match: &match.Match{}, Item: &library.Item{}}
	got := judgedCopy(&cv, &compare.Outcome{Finding: f}).Judged.Headline
	want := view.Headline{
		Release: finding.ReleaseIdentity("", "http://nyaa.si/view/9"), URL: "http://nyaa.si/view/9",
		Link: "https://nyaa.si/view/9", Tracker: "Nyaa", Group: "G", Revision: "v2",
	}
	if got != want {
		t.Errorf("headline %+v, want %+v", got, want)
	}
	if none := judgedCopy(&cv, &compare.Outcome{Finding: &compare.Finding{Status: compare.StatusTheoretical}}).Judged.Headline; none != (view.Headline{}) {
		t.Errorf("headline of a finding naming no release = %+v, want none", none)
	}
}
