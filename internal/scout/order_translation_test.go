package scout

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// orderFixture is internal/align/testdata/orders.json, the order-translation
// table's series listings and aired placements, as [season, episode, TVDB
// episode id].
type orderFixture struct {
	Series  map[string][][3]int `json:"series"`
	Entries map[string][][3]int `json:"entries"`
}

func loadOrderFixture(t *testing.T) orderFixture {
	t.Helper()
	data, err := os.ReadFile("../align/testdata/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	var f orderFixture
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// episodeSonarr lists one series with its episodes in the series' order.
type episodeSonarr struct {
	episodes []sonarr.Episode
	fakeSonarr
}

func (f *episodeSonarr) Episodes(context.Context, int) ([]sonarr.Episode, error) {
	return f.episodes, nil
}

const orderSeriesID = 1

// orderLibrary walks a Sonarr fake listing series in order, a file of group
// MTBB on each listed episode of held.
func orderLibrary(t *testing.T, f orderFixture, series string, order sonarr.Order, held func(season, episode int) bool) library.Snapshot {
	t.Helper()
	fs := &episodeSonarr{
		series: []sonarr.Series{{ID: orderSeriesID, Title: "Show", IDs: sonarr.ExternalIDs{TVDB: 102261}, Order: order}},
		files:  map[int][]sonarr.EpisodeFile{},
	}
	for i, r := range f.Series[series] {
		ep := sonarr.Episode{ID: 1000 + i, SeriesID: orderSeriesID, Season: r[0], Number: r[1], TVDBID: r[2]}
		if held(r[0], r[1]) {
			file := sonarr.EpisodeFile{ID: 5000 + i, Season: r[0], ReleaseGroup: "MTBB", Size: 1 << 30}
			ep.HasFile, ep.FileID = true, file.ID
			fs.files[orderSeriesID] = append(fs.files[orderSeriesID], file)
		}
		fs.episodes = append(fs.episodes, ep)
	}
	w := arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{fs}, Logger: scoutTestLogger()})
	snap, failures, err := w.WalkSides(t.Context(), nil)
	if err != nil || len(failures) > 0 {
		t.Fatalf("WalkSides = %v, %v", failures, err)
	}
	return snap
}

// placementsOf is rows as mapping.Mapping holds placements: sorted, one per
// aired episode.
func placementsOf(rows [][3]int) []mapping.Placement {
	out := make([]mapping.Placement, 0, len(rows))
	for _, r := range rows {
		out = append(out, mapping.Placement{Season: r[0], Episode: r[1], TVDBID: r[2]})
	}
	slices.SortFunc(out, func(a, b mapping.Placement) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	return slices.CompactFunc(out, func(a, b mapping.Placement) bool { return a.Season == b.Season && a.Episode == b.Episode })
}

func pairs(season, first, last int) []view.Episode {
	var out []view.Episode
	for ep := first; ep <= last; ep++ {
		out = append(out, view.Episode{Season: season, Episode: ep})
	}
	return out
}

func inSeasons(seasons ...int) func(season, episode int) bool {
	return func(season, _ int) bool { return slices.Contains(seasons, season) }
}

// TestJudgeTranslatesANonAiredOrder runs the order-translation table end to
// end: a Sonarr series walked in its own order, matched through animap's
// placements and judged, writes the translated scope, the order, the aired
// placement, the numbering, the cause and the release key on its copy row.
func TestJudgeTranslatesANonAiredOrder(t *testing.T) {
	f := loadOrderFixture(t)
	book := sonarr.Order{Type: "alternate", Name: "Book Order"}
	dvd := sonarr.Order{Type: "dvd", Name: "DVD Order"}
	aired := sonarr.Order{Type: "official", Name: "Aired Order", Official: true}
	var book17074 []view.Episode
	for _, r := range f.Series["monogatari-book"] {
		if r[0] == 5 || r[0] == 6 || r[0] == 8 || r[0] == 9 || r[0] == 10 {
			book17074 = append(book17074, view.Episode{Season: r[0], Episode: r[1]})
		}
	}
	book173533 := slices.Concat(pairs(15, 1, 1), pairs(16, 2, 3), pairs(17, 1, 5), pairs(18, 1, 6))
	noMappingID := slices.Clone(f.Entries["5081"])
	noMappingID[0][2] = 0
	special := mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 0}
	tests := []struct {
		name   string
		series string
		order  sonarr.Order
		entry  string
		placed [][3]int
		rec    mapping.Record
		held   func(season, episode int) bool
		want   view.Judged
	}{
		{
			name: "Monogatari 5081, Book S1E1-12", series: "monogatari-book", order: book, entry: "5081",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			held: func(s, e int) bool { return s == 1 && e <= 12 },
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "alternate", OrderName: "Book Order", Numbering: "same",
				Scope: view.Scope{Kind: "episodes", Season: 1, Episodes: pairs(1, 1, 12)}, Aired: pairs(1, 1, 12),
			},
		},
		{
			name: "Monogatari 11597, aired S2 promoted to Book S3", series: "monogatari-book", order: book, entry: "11597",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 2},
			held: inSeasons(3),
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "alternate", OrderName: "Book Order", Numbering: "differs",
				Scope: view.Scope{Kind: "season", Season: 3}, Aired: pairs(2, 1, 11),
			},
		},
		{
			name: "Monogatari 17074, five Book seasons", series: "monogatari-book", order: book, entry: "17074",
			rec:  mapping.Record{SeasonKind: mapping.SeasonAbsent},
			held: inSeasons(5, 6, 8, 9, 10),
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "alternate", OrderName: "Book Order", Numbering: "differs",
				Scope: view.Scope{Kind: "episodes", Episodes: book17074}, Aired: airedOf(f.Entries["17074"]),
			},
		},
		{
			name: "Monogatari 15689, aired S0E3-6 promoted to Book S4", series: "monogatari-book", order: book, entry: "15689",
			rec:  special,
			held: inSeasons(4),
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "alternate", OrderName: "Book Order", Numbering: "differs",
				Scope: view.Scope{Kind: "season", Season: 4}, Aired: pairs(0, 3, 6),
			},
		},
		{
			name: "Monogatari 173533, four Book seasons", series: "monogatari-book", order: book, entry: "173533",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 6},
			held: func(s, e int) bool { return slices.Contains(book173533, view.Episode{Season: s, Episode: e}) },
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "alternate", OrderName: "Book Order", Numbering: "differs",
				Scope: view.Scope{Kind: "episodes", Episodes: book173533}, Aired: pairs(6, 1, 14),
			},
		},
		{
			name: "Monogatari 21745, aired S5 as Book S13E13-19", series: "monogatari-book", order: book, entry: "21745",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 5},
			held: func(s, e int) bool { return s == 13 && e >= 13 && e <= 19 },
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "alternate", OrderName: "Book Order", Numbering: "differs",
				Scope: view.Scope{Kind: "episodes", Season: 13, Episodes: pairs(13, 13, 19)}, Aired: pairs(5, 1, 7),
			},
		},
		{
			name: "Cowboy Bebop 1 with Sonarr's ids, promoted to DVD S1", series: "bebop-dvd", order: dvd, entry: "1",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			held: inSeasons(1),
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "dvd", OrderName: "DVD Order", Numbering: "same",
				Scope: view.Scope{Kind: "season", Season: 1}, Aired: pairs(1, 1, 26),
			},
		},
		{
			name: "Cowboy Bebop 5, aired S0E3 as DVD S0E2", series: "bebop-dvd", order: dvd, entry: "5",
			rec:  special,
			held: func(s, e int) bool { return s == 0 && e == 2 },
			want: view.Judged{
				Verdict: "have_best", Action: "none_at_best", OrderType: "dvd", OrderName: "DVD Order", Numbering: "differs",
				Scope: view.Scope{Kind: "episodes", Episodes: pairs(0, 2, 2)}, Aired: pairs(0, 3, 3),
			},
		},
		{
			name: "Monogatari 5081 with a placement animap gives no id", series: "monogatari-book", order: book, entry: "5081", placed: noMappingID,
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			held: func(s, e int) bool { return s == 1 && e <= 12 },
			want: view.Judged{
				Verdict: "unattributed", Action: "none_not_judged", ActionReason: "not_placed", PlaceCause: "order_no_mapping_id",
				OrderType: "alternate", OrderName: "Book Order",
				Scope: view.Scope{Kind: "episodes", Of: 12, Placed: 11}, Aired: pairs(1, 1, 12),
			},
		},
		{
			name: "an entry animap places on no episode of the series", series: "monogatari-book", order: book, entry: "9",
			rec:  mapping.Record{SeasonKind: mapping.SeasonAbsent},
			held: inSeasons(1),
			want: view.Judged{
				Verdict: "unattributed", Action: "none_not_judged", ActionReason: "not_placed", PlaceCause: "not_placed",
				OrderType: "alternate", OrderName: "Book Order",
				Scope: view.Scope{Kind: "episodes"},
			},
		},
		{
			name: "Haruhi 4382 before Sonarr has the ids", series: "haruhi-2009-no-ids", order: sonarr.Order{Type: "alternate", Name: "2009 Order"}, entry: "4382",
			rec:  mapping.Record{SeasonKind: mapping.SeasonAbsent},
			held: inSeasons(1),
			want: view.Judged{
				Verdict: "unattributed", Action: "none_not_judged", ActionReason: "not_placed", PlaceCause: "order_no_sonarr_id",
				OrderType: "alternate", OrderName: "2009 Order",
				Scope: view.Scope{Kind: "episodes", Of: 28}, Aired: airedOf(f.Entries["4382"]),
			},
		},
		{
			name: "Cowboy Bebop 1 before Sonarr has the ids", series: "bebop-dvd-no-ids", order: dvd, entry: "1",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			held: inSeasons(1),
			want: view.Judged{
				Verdict: "unattributed", Action: "none_not_judged", ActionReason: "not_placed", PlaceCause: "order_no_sonarr_id",
				OrderType: "dvd", OrderName: "DVD Order",
				Scope: view.Scope{Kind: "episodes", Of: 26}, Aired: pairs(1, 1, 26),
			},
		},
		{
			name: "Haruhi 4382 against the 2009 order", series: "haruhi-2009", order: sonarr.Order{Type: "alternate", Name: "2009 Order"}, entry: "4382",
			rec:  mapping.Record{SeasonKind: mapping.SeasonAbsent},
			held: inSeasons(1),
			want: view.Judged{
				Verdict: "unattributed", Action: "none_not_judged", ActionReason: "not_placed", PlaceCause: "order_not_in_order",
				OrderType: "alternate", OrderName: "2009 Order",
				Scope: view.Scope{Kind: "episodes", Of: 28}, Aired: airedOf(f.Entries["4382"]),
			},
		},
		{
			name: "an aired-order series is judged as before", series: "monogatari-aired", order: aired, entry: "11597",
			rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 2},
			held: inSeasons(2),
			want: view.Judged{Verdict: "have_best", Action: "none_at_best", Scope: view.Scope{Kind: "season", Season: 2}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j, k := judgeOrderCase(t, f, orderCase{series: tt.series, order: tt.order, entry: tt.entry, placed: tt.placed, rec: tt.rec, held: tt.held})
			c, ok := j.Copies[k]
			if !ok || c.Shape != view.ShapeJudged {
				t.Fatalf("Judge wrote %+v, want the judged Sonarr copy", j.Copies)
			}
			got := c.Judged
			want := tt.want
			want.ReleaseKey = finding.ReleaseKey([]string{finding.ReleaseIdentity(orderBestHash, "https://nyaa.si/view/1")})
			if want.PlaceCause != "" && !reflect.DeepEqual(got.Holds, view.Holds{}) {
				t.Errorf("holds of a copy not placed = %+v, want none: it was judged on no episodes", got.Holds)
			}
			if strings.HasPrefix(want.PlaceCause, "order_") != (len(got.Unplaced) == 1) {
				t.Errorf("Unplaced = %+v, want the one best for a copy its order leaves unplaced, and none elsewhere", got.Unplaced)
			}
			got.Unplaced, got.Holds, got.Offers, got.Releases, got.MatchedBy, got.Tier, got.Finding, got.Monitored = nil, view.Holds{}, nil, nil, "", "", "", nil
			if !reflect.DeepEqual(got, want) {
				t.Errorf("copy row\n got %+v\nwant %+v", got, want)
			}
		})
	}
}

const orderBestHash = "0123456789abcdef0123456789abcdef01234567"

// orderCase is one series of the order fixture walked in order, its held
// episodes, and the SeaDex entry judged on it with its mapping record.
// placed replaces the entry's fixture placements when set, and
// excludeSpecials is the matcher's specials setting.
type orderCase struct {
	order           sonarr.Order
	held            func(season, episode int) bool
	series          string
	entry           string
	placed          [][3]int
	rec             mapping.Record
	excludeSpecials bool
}

// judgeOrderCase judges oc's copy, one MTBB best on Nyaa, and returns the
// judgement with the copy's key.
func judgeOrderCase(t *testing.T, f orderFixture, oc orderCase) (*Judgement, view.Key) {
	t.Helper()
	alID, err := strconv.Atoi(oc.entry)
	if err != nil {
		t.Fatal(err)
	}
	snap := orderLibrary(t, f, oc.series, oc.order, oc.held)
	placed := f.Entries[oc.entry]
	if oc.placed != nil {
		placed = oc.placed
	}
	rec := oc.rec
	rec.AniListID, rec.AniDBID, rec.TvdbID = alID, 90000+alID, 102261
	idx := mapping.NewIndex(mapping.Source{
		Records: []mapping.Record{rec},
		Mappings: map[int]mapping.Mapping{rec.AniDBID: {
			Placements: placementsOf(placed), PlacementsTvdb: 102261,
		}},
	})
	entry := seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{{
		ReleaseGroup: "MTBB", Tracker: "Nyaa", InfoHash: orderBestHash, URL: "https://nyaa.si/view/1", IsBest: true,
	}}}
	res := match.New(match.Config{AniList: notFoundAniList{}, Logger: scoutTestLogger(), ExcludeSpecials: oc.excludeSpecials}).
		Match(t.Context(), []seadex.Entry{entry}, &snap, idx, match.Memo{})
	outcomes := compare.New(compare.Config{Logger: scoutTestLogger()}).Compare(res.Matches)
	j := judge(audit.New(audit.Config{}), &judgeInputs{Result: &res, Index: idx, Outcomes: outcomes, Now: time.Now()})
	return j, view.Key{Arr: library.ArrSonarr, AniListID: alID}
}

// TestJudgeExcludesATranslatedSpecial pins exclude_specials over translated
// pairs through Judge: a copy whose every translated pair is in Sonarr's
// season 0 is left out, and an aired special its order places in a regular
// season is judged.
func TestJudgeExcludesATranslatedSpecial(t *testing.T) {
	f := loadOrderFixture(t)
	special := mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 0}
	for _, tc := range []struct {
		oc        orderCase
		name      string
		wantShape view.Shape
	}{
		{
			name: "Cowboy Bebop 5 on DVD S0E2", wantShape: view.ShapeHidden,
			oc: orderCase{
				series: "bebop-dvd", order: sonarr.Order{Type: "dvd", Name: "DVD Order"}, entry: "5", rec: special,
				held: func(s, e int) bool { return s == 0 && e == 2 },
			},
		},
		{
			name: "Monogatari 15689 on Book S4", wantShape: view.ShapeJudged,
			oc: orderCase{
				series: "monogatari-book", order: sonarr.Order{Type: "alternate", Name: "Book Order"}, entry: "15689", rec: special,
				held: inSeasons(4),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.oc.excludeSpecials = true
			j, k := judgeOrderCase(t, f, tc.oc)
			c, ok := j.Copies[k]
			if !ok || c.Shape != tc.wantShape {
				t.Fatalf("Judge wrote %+v, want the Sonarr copy %s", j.Copies, tc.wantShape)
			}
			if tc.wantShape == view.ShapeHidden && c.HiddenReason != "specials_off" {
				t.Errorf("hidden reason = %q, want specials_off", c.HiddenReason)
			}
		})
	}
}

// TestAnUnreadOrderKeepsTheLastAnswer: with the episode list of a series in another
// order unread nothing is placed in it, so its copy stays as it was, also when
// Sonarr's AniList ids name another entry.
func TestAnUnreadOrderKeepsTheLastAnswer(t *testing.T) {
	item := library.Item{Arr: library.ArrSonarr, ArrID: 7, HasFile: true, Order: &library.Order{Type: "dvd"}, AniListIDs: []int{999}, SeasonGroups: map[int][]string{1: {"mtbb"}}}
	m := match.Match{Item: &item, Arr: item.Arr, Entry: seadex.Entry{AniListID: 5}, Record: mapping.Record{AniListID: 5, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}}
	if !partial(&m) {
		t.Error("the copy is judged, want it kept as last judged")
	}
	item.AniListIDs, item.EpisodeTVDB, item.Listed = nil, map[int]map[int]int{1: {1: 11}, 2: {1: 21}}, map[int]map[int]library.ListedEpisode{1: {1: {}}}
	m.Placements = []mapping.Placement{{Season: 1, Episode: 1, TVDBID: 21}}
	if !partial(&m) {
		t.Error("placed on a season with an unread file the copy is judged, want it kept")
	}
	m.Placements[0].TVDBID = 11
	if partial(&m) {
		t.Error("placed on a season that was read the copy is kept, want it judged")
	}
}

// TestPublishLogsACopyNotPlacedInSeriesOrder pins the order diagnostic: each
// publish write of a copy its order does not place logs one INFO line after
// the commit, and a placed copy logs none.
func TestPublishLogsACopyNotPlacedInSeriesOrder(t *testing.T) {
	const msg = "library.copy.unplaced"
	f := loadOrderFixture(t)
	rec := capture.Default(t)
	st := newStoreState(t)
	publish := func(j *Judgement) {
		t.Helper()
		if err := st.db.Write(t.Context(), OpPublish, func(tx *store.Tx) error { return writeJudgementAt(tx, st, j) }); err != nil {
			t.Fatal(err)
		}
	}
	placed, _ := judgeOrderCase(t, f, orderCase{
		series: "monogatari-book", order: sonarr.Order{Type: "alternate", Name: "Book Order"}, entry: "5081",
		rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
		held: func(s, e int) bool { return s == 1 && e <= 12 },
	})
	publish(placed)
	if n := rec.CountExact(msg); n != 0 {
		t.Errorf("a placed copy logged %q %d times, want none", msg, n)
	}
	unplaced, _ := judgeOrderCase(t, f, orderCase{
		series: "bebop-dvd-no-ids", order: sonarr.Order{Type: "dvd", Name: "DVD Order"}, entry: "1",
		rec:  mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
		held: inSeasons(1),
	})
	publish(unplaced)
	publish(unplaced)
	if n := rec.CountLevel(slog.LevelInfo, msg); n != 2 {
		t.Errorf("%q at INFO %d times over two publishes, want 2", msg, n)
	}
	for key, want := range map[capture.AttrName]string{"anilist_id": "1", "arr": "sonarr", "place_cause": "order_no_sonarr_id", "order": "DVD Order", "order_type": "dvd"} {
		if got := rec.AttrValuesExact(msg, key); !slices.Equal(got, []string{want, want}) {
			t.Errorf("%q %s = %q, want %q on each line", msg, key, got, want)
		}
	}
}

// airedOf is rows' aired episodes as sorted pairs, each once.
func airedOf(rows [][3]int) []view.Episode {
	seen := map[view.Episode]bool{}
	var out []view.Episode
	for _, r := range rows {
		e := view.Episode{Season: r[0], Episode: r[1]}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b view.Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	return out
}

// TestPlaceCausesAreDeclaredOnTheWire pins every align cause judgedCopy writes
// into a judged copy's place_cause to wire.PlaceCause's members, the list the
// release_finding family declares for its cause label: a name outside it is a
// sample measure drops at scrape, so that finding's alert never fires. The walk
// runs past OrderNotInOrder until a cause has no wire name, so a cause appended
// to align is checked too.
func TestPlaceCausesAreDeclaredOnTheWire(t *testing.T) {
	if got := align.Placed.String(); got != "" {
		t.Fatalf("align.Placed.String() = %q, want \"\"", got)
	}
	declared := wire.PlaceCause("").Values()
	c := align.Placed + 1
	for ; c.String() != ""; c++ {
		if !slices.Contains(declared, c.String()) {
			t.Errorf("align cause %d writes %q, not in wire.PlaceCause's values %v", c, c.String(), declared)
		}
	}
	if c <= align.OrderNotInOrder {
		t.Errorf("align cause %d has no wire name, want one for every cause through OrderNotInOrder", c)
	}
}
