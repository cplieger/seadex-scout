package compare

import (
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func abBest(group string) seadex.Torrent {
	return seadex.Torrent{IsBest: true, ReleaseGroup: group, Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=2"}
}

func unknownTrackerBest(group string) seadex.Torrent {
	return seadex.Torrent{IsBest: true, ReleaseGroup: group, Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"}
}

// udfOnlyAt lists UDF v2 as the entry's one best, on the tracker and URL of on,
// with mark applied to the entry.
func udfOnlyAt(on seadex.Torrent, mark func(*seadex.Entry)) seadex.Entry {
	e := udfEntry("v2")
	e.Torrents = e.Torrents[:1]
	e.Torrents[0].Tracker, e.Torrents[0].URL = on.Tracker, on.URL
	mark(&e)
	return e
}

// TestCompareTrackerRule pins the tracker rule: a copy that holds any best is
// at best whatever its tracker, only an unheld best on a tracker the user can
// reach is announced (Nyaa always, AnimeBytes only while it is on), and a copy
// that may hold an unannounced best is never a confident upgrade.
func TestCompareTrackerRule(t *testing.T) {
	theoretical := func(e *seadex.Entry) { e.TheoreticalBest = "a stated remux" }
	incomplete := func(e *seadex.Entry) { e.Incomplete = true }
	for _, tc := range []struct {
		name       string
		cfg        Config
		m          match.Match
		wantCode   string
		wantFilter Filter
		// wantLinkHost is the host of the one link a better_release carries.
		wantLinkHost string
	}{
		{
			name:     "held AnimeBytes best with AnimeBytes off beside a Nyaa best is at best",
			m:        seasonCopy(1, []string{"pmr"}, seadex.Entry{Torrents: []seadex.Torrent{abBest("PMR"), nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}),
			wantCode: "none_at_best",
		},
		{
			name:     "held unknown-tracker best is at best with no theoretical_best note",
			m:        seasonCopy(2, []string{"pmr"}, seadex.Entry{TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{unknownTrackerBest("PMR")}}),
			wantCode: "none_at_best",
		},
		{
			name:     "held unknown-tracker best beside a Nyaa best is at best",
			cfg:      Config{AnimeBytes: true},
			m:        seasonCopy(3, []string{"pmr"}, seadex.Entry{Torrents: []seadex.Torrent{unknownTrackerBest("PMR"), nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}),
			wantCode: "none_at_best",
		},
		{
			name:         "copy that may hold an untagged AnimeBytes best is unverifiable against the Nyaa best with AnimeBytes off",
			m:            seasonCopy(8, []string{"pmr"}, seadex.Entry{Torrents: []seadex.Torrent{abBest(""), nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}),
			wantCode:     "unverifiable",
			wantLinkHost: "nyaa.si",
		},
		{
			name:     "copy that may hold an untagged AnimeBytes best is unverifiable with AnimeBytes on",
			cfg:      Config{AnimeBytes: true},
			m:        seasonCopy(9, []string{"pmr"}, seadex.Entry{Torrents: []seadex.Torrent{abBest(""), nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}),
			wantCode: "unverifiable",
		},
		{
			name:         "copy that may hold an untagged unknown-tracker best is unverifiable against the Nyaa best",
			m:            seasonCopy(10, []string{"pmr"}, seadex.Entry{Torrents: []seadex.Torrent{unknownTrackerBest(""), nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}),
			wantCode:     "unverifiable",
			wantLinkHost: "nyaa.si",
		},
		{
			name:       "older revision of an AnimeBytes-only best on a theoretical entry takes no note with AnimeBytes off",
			m:          udfSeasonMatch(revOriginal, udfOnlyAt(abBest("UDF"), theoretical)),
			wantCode:   "none_filtered",
			wantFilter: filterAnimeBytes,
		},
		{
			name:       "older revision of an AnimeBytes-only best on an incomplete entry takes no note with AnimeBytes off",
			m:          udfSeasonMatch(revOriginal, udfOnlyAt(abBest("UDF"), incomplete)),
			wantCode:   "none_filtered",
			wantFilter: filterAnimeBytes,
		},
		{
			name:     "older revision of an unknown-tracker best on a theoretical entry takes no note",
			m:        udfSeasonMatch(revOriginal, udfOnlyAt(unknownTrackerBest("UDF"), theoretical)),
			wantCode: "none_unobtainable",
		},
		{
			name:     "older revision of an AnimeBytes-only best is a newer_revision with AnimeBytes on",
			cfg:      Config{AnimeBytes: true},
			m:        udfSeasonMatch(revOriginal, udfOnlyAt(abBest("UDF"), theoretical)),
			wantCode: "newer_revision",
		},
		{
			name:         "unheld Nyaa best with no Nyaa indexer is announced",
			cfg:          Config{Filter: filter.Options{}},
			m:            seasonCopy(5, []string{"erai-raws"}, seadex.Entry{Torrents: []seadex.Torrent{nyaaBest("SubsPlease", "https://nyaa.si/view/1")}}),
			wantCode:     "better_release",
			wantLinkHost: "nyaa.si",
		},
		{
			name:       "unheld AnimeBytes-only best is not announced with AnimeBytes off",
			m:          seasonCopy(6, []string{"erai-raws"}, seadex.Entry{Torrents: []seadex.Torrent{abBest("PMR")}}),
			wantCode:   "none_filtered",
			wantFilter: filterAnimeBytes,
		},
		{
			name:         "unheld AnimeBytes-only best is announced with AnimeBytes on",
			cfg:          Config{AnimeBytes: true},
			m:            seasonCopy(7, []string{"erai-raws"}, seadex.Entry{Torrents: []seadex.Torrent{abBest("PMR")}}),
			wantCode:     "better_release",
			wantLinkHost: "animebytes.tv",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := New(tc.cfg).Compare([]match.Match{tc.m})
			if len(got) != 1 {
				t.Fatalf("Compare = %d outcomes, want one: %+v", len(got), got)
			}
			o := got[0]
			if o.Code() != tc.wantCode || o.Filter != tc.wantFilter {
				t.Errorf("outcome = code %q filter %q, want %q %q (finding %+v)", o.Code(), o.Filter, tc.wantCode, tc.wantFilter, o.Finding)
			}
			if strings.HasPrefix(tc.wantCode, "none_") && o.Finding != nil {
				t.Errorf("finding = %+v, want none", o.Finding)
			}
			if tc.wantLinkHost == "" {
				return
			}
			if o.Finding == nil {
				t.Fatalf("finding = nil, want a %s finding", tc.wantCode)
			}
			links := o.Finding.Links
			if len(links) != 1 || !strings.HasPrefix(links[0], "https://"+tc.wantLinkHost+"/") {
				t.Errorf("links = %q, want one %s link", links, tc.wantLinkHost)
			}
		})
	}
}
