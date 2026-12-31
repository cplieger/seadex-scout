package align_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

var bookOrder = &library.Order{Type: "alternate", Name: "Book Order"}

// orderSeries is a Sonarr series listing listed in order, Sonarr having
// read its episode list, with a file of group on each of held. Season 0's
// files are read only when it holds one, as the walk reads them.
func orderSeries(listed []align.SeriesEpisode, order *library.Order, group string, held ...align.Pair) library.Item {
	it := library.Item{
		Arr: library.ArrSonarr, ArrID: 2189, Title: "Monogatari", Order: order,
		EpisodeTVDB: map[int]map[int]int{}, Listed: map[int]map[int]library.ListedEpisode{},
		SeasonGroups: map[int][]string{},
	}
	for _, ep := range listed {
		if it.EpisodeTVDB[ep.Season] == nil {
			it.EpisodeTVDB[ep.Season] = map[int]int{}
		}
		it.EpisodeTVDB[ep.Season][ep.Episode] = ep.TVDBID
		if ep.Season > 0 {
			if it.Listed[ep.Season] == nil {
				it.Listed[ep.Season] = map[int]library.ListedEpisode{}
			}
			it.Listed[ep.Season][ep.Episode] = library.ListedEpisode{}
		}
	}
	for _, p := range held {
		onFile := library.ListedEpisode{Group: group, HasFile: true}
		if p.Season == 0 {
			if it.Specials == nil {
				it.Specials = map[int]library.ListedEpisode{}
			}
			it.Specials[p.Episode] = onFile
		} else {
			it.Listed[p.Season][p.Episode] = onFile
		}
		if !slices.Contains(it.SeasonGroups[p.Season], group) {
			it.SeasonGroups[p.Season] = append(it.SeasonGroups[p.Season], group)
		}
		it.HasFile = true
	}
	return it
}

// orderEntry is AniList entry id placed by the fixture, its record on the
// aired season it lands on.
func orderEntry(f orderFixture, t *testing.T, id string, rec mapping.Record) *align.Entry {
	t.Helper()
	return &align.Entry{Record: &rec, Placements: f.placements(t, id), AniListID: rec.AniListID}
}

func seasonRecord(alID, season int) mapping.Record {
	return mapping.Record{AniListID: alID, TvdbID: 102261, SeasonKind: mapping.SeasonPresent, SeasonTvdb: season}
}

// TestDecideTranslatesANonAiredOrder pins order translation through Decide:
// a series Sonarr numbers in another order is judged on the entry's
// translated Sonarr pairs, as an episode set or a promoted season.
func TestDecideTranslatesANonAiredOrder(t *testing.T) {
	f := loadOrders(t)
	book := f.listing(t, "monogatari-book")
	best := &align.Listing{Best: []string{"best"}}
	tests := []struct {
		name         string
		item         library.Item
		entry        *align.Entry
		wantOutcome  align.Outcome
		wantKind     align.ScopeKind
		wantSeason   int
		wantEpisodes []int
		wantPairs    []align.Pair
		wantMissing  []align.Pair
		wantNumber   align.Numbering
	}{
		{
			name:         "Monogatari 5081 holds the best on Book S1E1-12",
			item:         orderSeries(book, bookOrder, "best", run(1, 1, 12)...),
			entry:        orderEntry(f, t, "5081", seasonRecord(5081, 1)),
			wantOutcome:  align.OutcomeAligned,
			wantKind:     align.ScopeEpisodes,
			wantSeason:   1,
			wantEpisodes: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
			wantPairs:    run(1, 1, 12),
			wantNumber:   align.NumberingSame,
		},
		{
			name:        "Monogatari 11597 holds an alt on the whole of Book S3",
			item:        orderSeries(book, bookOrder, "alt", run(3, 1, 11)...),
			entry:       orderEntry(f, t, "11597", seasonRecord(11597, 2)),
			wantOutcome: align.OutcomeDiverged,
			wantKind:    align.ScopeSeason,
			wantSeason:  3,
			wantNumber:  align.NumberingDiffers,
		},
		{
			// The pairs span five Book seasons, so no one season labels them.
			name:        "Monogatari 17074 holds the best on Book S5 alone",
			item:        orderSeries(book, bookOrder, "best", wholeSeasons(book, 5)...),
			entry:       orderEntry(f, t, "17074", mapping.Record{AniListID: 17074, TvdbID: 102261, SeasonKind: mapping.SeasonAbsent}),
			wantOutcome: align.OutcomeAligned,
			wantKind:    align.ScopeEpisodes,
			wantPairs:   wholeSeasons(book, 5, 6, 8, 9, 10),
			wantMissing: wholeSeasons(book, 6, 8, 9, 10),
			wantNumber:  align.NumberingDiffers,
		},
		{
			name:         "Cowboy Bebop 5 holds the best on DVD S0E2",
			item:         orderSeries(f.listing(t, "bebop-dvd"), &library.Order{Type: "dvd", Name: "DVD Order"}, "best", align.Pair{Season: 0, Episode: 2}),
			entry:        orderEntry(f, t, "5", mapping.Record{AniListID: 5, TvdbID: 76885, SeasonKind: mapping.SeasonPresent}),
			wantOutcome:  align.OutcomeAligned,
			wantKind:     align.ScopeEpisodes,
			wantEpisodes: []int{2},
			wantPairs:    []align.Pair{{Season: 0, Episode: 2}},
			wantNumber:   align.NumberingDiffers,
		},
		{
			name:        "Monogatari 11597 holds nothing of Book S3",
			item:        orderSeries(book, bookOrder, "best", run(2, 1, 3)...),
			entry:       orderEntry(f, t, "11597", seasonRecord(11597, 2)),
			wantOutcome: align.OutcomeNoFile,
			wantKind:    align.ScopeSeason,
			wantSeason:  3,
			wantNumber:  align.NumberingDiffers,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := align.Decide(&tt.item, tt.entry, best)
			if d.Outcome != tt.wantOutcome {
				t.Errorf("Outcome = %v, want %v", d.Outcome, tt.wantOutcome)
			}
			if d.Kind != tt.wantKind || d.Season != tt.wantSeason {
				t.Errorf("scope = %v season %d, want %v season %d", d.Kind, d.Season, tt.wantKind, tt.wantSeason)
			}
			if !slices.Equal(align.Numbers(&d), tt.wantEpisodes) {
				t.Errorf("Episodes = %v, want %v", align.Numbers(&d), tt.wantEpisodes)
			}
			if !slices.Equal(d.Pairs, tt.wantPairs) || !slices.Equal(d.MissingPairs, tt.wantMissing) {
				t.Errorf("Pairs, MissingPairs = %v, %v, want %v, %v", d.Pairs, d.MissingPairs, tt.wantPairs, tt.wantMissing)
			}
			if d.Translated == nil {
				t.Fatal("Translated = nil, want the translation")
			}
			if d.Translated.Cause != align.Placed || d.Translated.Numbering != tt.wantNumber {
				t.Errorf("Translated cause %v numbering %v, want placed, %v", d.Translated.Cause, d.Translated.Numbering, tt.wantNumber)
			}
		})
	}
}

// TestDecideLeavesAnUntranslatedOrderUnplaced pins the maybe causes: a copy
// whose ids do not all resolve is not placed, whatever its files hold.
func TestDecideLeavesAnUntranslatedOrderUnplaced(t *testing.T) {
	f := loadOrders(t)
	dvd := &library.Order{Type: "dvd", Name: "DVD Order"}
	tests := []struct {
		name      string
		item      library.Item
		entry     *align.Entry
		wantCause align.PlaceCause
		wantFound int
		wantTotal int
	}{
		{
			name:      "Cowboy Bebop 1 before Sonarr has the ids",
			item:      orderSeries(f.listing(t, "bebop-dvd-no-ids"), dvd, "best", run(1, 1, 26)...),
			entry:     orderEntry(f, t, "1", mapping.Record{AniListID: 1, TvdbID: 76885, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}),
			wantCause: align.OrderNoSonarrID, wantTotal: 26,
		},
		{
			name:      "Haruhi 4382 against the 2009 order's own ids",
			item:      orderSeries(f.listing(t, "haruhi-2009"), &library.Order{Type: "alternate", Name: "2009 Order"}, "best", run(1, 1, 14)...),
			entry:     orderEntry(f, t, "4382", mapping.Record{AniListID: 4382, TvdbID: 79414, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}),
			wantCause: align.OrderNotInOrder, wantTotal: 28,
		},
		{
			name:      "an entry animap places on no episode of the series",
			item:      orderSeries(f.listing(t, "monogatari-book"), bookOrder, "best", run(1, 1, 12)...),
			entry:     &align.Entry{Record: &mapping.Record{AniListID: 9, TvdbID: 102261, SeasonKind: mapping.SeasonAbsent}, AniListID: 9},
			wantCause: align.NotPlaced,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := align.Decide(&tt.item, tt.entry, &align.Listing{Best: []string{"best"}})
			if d.Outcome != align.OutcomeNotPlaced {
				t.Errorf("Outcome = %v, want not placed", d.Outcome)
			}
			if d.Translated == nil {
				t.Fatal("Translated = nil, want the failed translation")
			}
			if d.Translated.Cause != tt.wantCause || d.Translated.Found != tt.wantFound || d.Translated.Total != tt.wantTotal {
				t.Errorf("cause %v, found %d of %d, want %v, %d of %d",
					d.Translated.Cause, d.Translated.Found, d.Translated.Total, tt.wantCause, tt.wantFound, tt.wantTotal)
			}
			if len(d.Groups) != 0 || d.Pairs != nil {
				t.Errorf("Groups, Pairs = %v, %v, want none: nothing was judged", d.Groups, d.Pairs)
			}
		})
	}
}

// TestAnotherOrderIsAtBestOnlyWhereEverySeasonIs: an entry over two seasons of the
// series' own order, the second held from another group.
func TestAnotherOrderIsAtBestOnlyWhereEverySeasonIs(t *testing.T) {
	listed := []align.SeriesEpisode{{Season: 1, Episode: 1, TVDBID: 11}, {Season: 1, Episode: 2, TVDBID: 12}, {Season: 2, Episode: 1, TVDBID: 21}, {Season: 2, Episode: 2, TVDBID: 22}}
	entry := &align.Entry{Record: &mapping.Record{AniListID: 7, TvdbID: 1, SeasonKind: mapping.SeasonAbsent}, AniListID: 7, Placements: []mapping.Placement{
		{Season: 1, Episode: 1, TVDBID: 11}, {Season: 1, Episode: 2, TVDBID: 21},
	}}
	for name, tc := range map[string]struct {
		second string
		want   align.Outcome
	}{"both from the best group": {"best", align.OutcomeAligned}, "the second from another": {"other", align.OutcomeMixed}} {
		t.Run(name, func(t *testing.T) {
			item := orderSeries(listed, bookOrder, "best", align.Pair{Season: 1, Episode: 1}, align.Pair{Season: 2, Episode: 1})
			item.Listed[2][1], item.SeasonGroups[2] = library.ListedEpisode{Group: tc.second, HasFile: true}, []string{tc.second}
			if d := align.Decide(&item, entry, &align.Listing{Best: []string{"best"}}); d.Outcome != tc.want {
				t.Errorf("outcome %v, standing %v, groups %v, want outcome %v", d.Outcome, d.Standing, d.Groups, tc.want)
			}
		})
	}
}

// TestASeasonWithAnUnreadFileIsNotEmpty: Sonarr lists a file on the season without
// sending it, so the walk leaves the season out of the listing.
func TestASeasonWithAnUnreadFileIsNotEmpty(t *testing.T) {
	f := loadOrders(t)
	item := orderSeries(f.listing(t, "monogatari-book"), bookOrder, "best", run(2, 1, 3)...)
	delete(item.Listed, 3)
	d := align.Decide(&item, orderEntry(f, t, "11597", seasonRecord(11597, 2)), &align.Listing{Best: []string{"best"}})
	if d.Outcome != align.OutcomeUnverifiable {
		t.Errorf("outcome %v, want unverifiable, not a season without files", d.Outcome)
	}
}

// TestAnotherEntrysSeriesIsWithheldBeforeItIsPlaced: Sonarr links the series to
// another AniList entry, so an entry its order cannot place is not asked about, as
// long as its episode list was read.
func TestAnotherEntrysSeriesIsWithheldBeforeItIsPlaced(t *testing.T) {
	f := loadOrders(t)
	item := orderSeries(f.listing(t, "monogatari-book"), bookOrder, "best", run(1, 1, 12)...)
	item.AniListIDs = []int{5081}
	entry := &align.Entry{Record: &mapping.Record{AniListID: 9, TvdbID: 102261, SeasonKind: mapping.SeasonAbsent}, AniListID: 9}
	d := align.Decide(&item, entry, &align.Listing{Best: []string{"best"}})
	if d.Outcome != align.OutcomeWithheld || d.Withheld != align.WithheldAniList || d.Kind != align.ScopeWholeSeries || d.Translated != nil {
		t.Errorf("outcome %v, withheld %v, %v, translated %+v, want the whole series withheld for its AniList ids", d.Outcome, d.Withheld, d.Kind, d.Translated)
	}
	item.EpisodeTVDB = nil
	if d := align.Decide(&item, entry, &align.Listing{Best: []string{"best"}}); d.Outcome != align.OutcomeUnverifiable {
		t.Errorf("with the episode list unread: outcome %v, want unverifiable", d.Outcome)
	}
}

// TestDecideJudgesAnUnreadOrderAsAPlaceholder pins that a series in another
// order whose episode list is unread cannot translate: it is unverified,
// with no translation, as an aired-order placeholder is.
func TestDecideJudgesAnUnreadOrderAsAPlaceholder(t *testing.T) {
	f := loadOrders(t)
	for _, tc := range []struct {
		name string
		item library.Item
	}{
		{"a failed placeholder", library.Item{Arr: library.ArrSonarr, Failed: true, Order: bookOrder}},
		{"an episode list not read", library.Item{Arr: library.ArrSonarr, Order: bookOrder, HasFile: true, SeasonGroups: map[int][]string{1: {"best"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := align.Decide(&tc.item, orderEntry(f, t, "5081", seasonRecord(5081, 1)), &align.Listing{Best: []string{"best"}})
			if d.Outcome != align.OutcomeUnverifiable || d.Translated != nil {
				t.Errorf("Outcome %v, Translated %+v, want unverifiable with no translation", d.Outcome, d.Translated)
			}
		})
	}
}

// TestDecideKeepsAnAiredOrderUntranslated pins that the aired order is
// judged on the record's own scope: placements change nothing there.
func TestDecideKeepsAnAiredOrderUntranslated(t *testing.T) {
	f := loadOrders(t)
	item := orderSeries(f.listing(t, "monogatari-aired"), nil, "best", run(2, 1, 11)...)
	d := align.Decide(&item, orderEntry(f, t, "11597", seasonRecord(11597, 2)), &align.Listing{Best: []string{"best"}})
	if d.Translated != nil || d.Kind != align.ScopeSeason || d.Season != 2 || d.Outcome != align.OutcomeAligned {
		t.Errorf("Decide = %v season %d %v, translated %+v; want the record's season 2, aligned, untranslated", d.Kind, d.Season, d.Outcome, d.Translated)
	}
}

// TestDecideAniListGuardReadsTheTranslatedScope pins that the AniList
// exclusion withholds a promoted season and exempts an episode set.
func TestDecideAniListGuardReadsTheTranslatedScope(t *testing.T) {
	f := loadOrders(t)
	book := f.listing(t, "monogatari-book")
	for _, tc := range []struct {
		name     string
		item     library.Item
		entry    *align.Entry
		withheld bool
	}{
		{"Monogatari 11597, promoted to Book S3", orderSeries(book, bookOrder, "best", run(3, 1, 11)...), orderEntry(f, t, "11597", seasonRecord(11597, 2)), true},
		{"Monogatari 5081, an episode set of Book S1", orderSeries(book, bookOrder, "best", run(1, 1, 12)...), orderEntry(f, t, "5081", seasonRecord(5081, 1)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.item.AniListIDs = []int{1}
			d := align.Decide(&tc.item, tc.entry, &align.Listing{Best: []string{"best"}})
			if got := d.Withheld == align.WithheldAniList; got != tc.withheld {
				t.Errorf("Withheld = %v (outcome %v), want withheld for AniList: %v", d.Withheld, d.Outcome, tc.withheld)
			}
		})
	}
}

// TestHoldsFileReadsTheTranslatedScope pins HoldsFile on a series in another
// order: the files on the translated pairs decide, and a copy that does not
// translate holds one when the series has any, its files not being placed.
func TestHoldsFileReadsTheTranslatedScope(t *testing.T) {
	f := loadOrders(t)
	book := f.listing(t, "monogatari-book")
	for _, tc := range []struct {
		name  string
		item  library.Item
		entry *align.Entry
		want  bool
	}{
		{"a file on Book S3, which aired S2 is", orderSeries(book, bookOrder, "x", align.Pair{Season: 3, Episode: 1}), orderEntry(f, t, "11597", seasonRecord(11597, 2)), true},
		{"files on Book S2 only, the aired season's number", orderSeries(book, bookOrder, "x", run(2, 1, 3)...), orderEntry(f, t, "11597", seasonRecord(11597, 2)), false},
		{"a copy that does not translate", orderSeries(f.listing(t, "bebop-dvd-no-ids"), bookOrder, "x", align.Pair{Season: 1, Episode: 1}), orderEntry(f, t, "1", seasonRecord(1, 1)), true},
		{"a copy that does not translate, of a series with no file", orderSeries(f.listing(t, "bebop-dvd-no-ids"), bookOrder, "x"), orderEntry(f, t, "1", seasonRecord(1, 1)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := align.HoldsFile(&tc.item, tc.entry); got != tc.want {
				t.Errorf("HoldsFile = %v, want %v", got, tc.want)
			}
		})
	}
}
