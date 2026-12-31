package compare

import (
	"cmp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// partlyHeld is sizedSeries with episodes 1 to 5 from group and the rest from erai-raws.
func partlyHeld(group string) *library.Item {
	item := distinctSizes(sizedSeries())
	item.Listed = map[int]map[int]library.ListedEpisode{1: {}}
	for e := 1; e <= 12; e++ {
		from := "erai-raws"
		if e <= 5 {
			from = group
		}
		item.Listed[1][e] = library.ListedEpisode{Group: from, HasFile: true}
	}
	item.SeasonGroups[1] = []string{"erai-raws", group}
	return item
}

func from(group, tracker, url string, tor seadex.Torrent) seadex.Torrent {
	tor.ReleaseGroup, tor.Tracker, tor.URL = group, tracker, url
	return tor
}

func seasonMatch(item *library.Item, torrents ...seadex.Torrent) []match.Match {
	return []match.Match{{
		Item: item, Arr: item.Arr, Source: match.SourceID, Entry: seadex.Entry{AniListID: 1, Torrents: torrents},
		Record: mapping.Record{SeasonTvdb: 1, SeasonKind: mapping.SeasonPresent},
	}}
}

// TestAPartlyBestSeasonIsReportedForItsOtherEpisodes: the finding names the episodes
// that could be better, their group, and only releases that have all of them. Its
// sizes stay what the download brings and which files it covers.
func TestAPartlyBestSeasonIsReportedForItsOtherEpisodes(t *testing.T) {
	const abURL = "/torrents.php?id=1&torrentid=2"
	for name, tc := range map[string]struct {
		held        string
		torrents    []seadex.Torrent
		recommended []string
		download    int64
		replaced    []int
	}{
		"one best release of all": {
			held: "subsplease", torrents: []seadex.Torrent{pack(1, 12, 1)}, recommended: []string{"subsplease"}, download: 12 * newBytes, replaced: files(1, 12),
		},
		"another best release for the rest": {
			held: "subsplease", torrents: []seadex.Torrent{pack(1, 5, 1), from("MTBB", "Nyaa", "https://nyaa.si/view/7", pack(6, 12, 2))},
			recommended: []string{"mtbb"}, download: 7 * newBytes, replaced: files(6, 12),
		},
		"numbered through the series": {
			held: "subsplease", torrents: []seadex.Torrent{pack(1, 5, 1), from("MTBB", "Nyaa", "https://nyaa.si/view/7", absolutePack(6, 12, 2))},
			recommended: []string{"mtbb"}, download: 7 * newBytes, replaced: files(6, 12),
		},
		"the held best only on AnimeBytes": {
			held: "pmr", torrents: []seadex.Torrent{from("PMR", "AB", abURL, pack(1, 5, 1)), pack(1, 12, 2)},
			recommended: []string{"subsplease"}, download: 12 * newBytes, replaced: files(1, 12),
		},
	} {
		t.Run(name, func(t *testing.T) {
			item := partlyHeld(tc.held)
			got := Findings(New(Config{}).Compare(seasonMatch(item, tc.torrents...)))
			if len(got) != 1 {
				t.Fatalf("findings = %+v, want one", got)
			}
			f := got[0]
			if f.Status != StatusBetter || f.Tier != tierUnlisted || f.Scope != "episodes" || f.Season != 1 || !slices.Equal(f.Episodes, []int{6, 7, 8, 9, 10, 11, 12}) || f.CurrentGroup != "erai-raws" {
				t.Errorf("%s (%s), %s of season %d %v from %q, want a better release for episodes 6 to 12 from erai-raws", f.Status, f.Tier, f.Scope, f.Season, f.Episodes, f.CurrentGroup)
			}
			if !slices.Equal(f.RecommendedGroups, tc.recommended) || len(f.Links) != 1 {
				t.Errorf("recommended %v by %+v, want %v by one link", f.RecommendedGroups, f.Links, tc.recommended)
			}
			if want := bytesOf(item, tc.replaced...); f.ReleaseBytes != tc.download || f.CurrentBytes != want {
				t.Errorf("sizes %d for %d, want %d for %d", f.ReleaseBytes, f.CurrentBytes, tc.download, want)
			}
		})
	}
}

// TestPartlyBestSpecialsHaveNoReplacedSize: what a download replaces in Sonarr's
// specials is unknown, for a part of them too.
func TestPartlyBestSpecialsHaveNoReplacedSize(t *testing.T) {
	item := partlyHeld("subsplease")
	item.Specials, item.SeasonEpisodes[0], item.SeasonGroups[0] = item.Listed[1], item.SeasonEpisodes[1], item.SeasonGroups[1]
	delete(item.SeasonEpisodes, 1)
	specials := pack(1, 12, 1)
	for i := range specials.Files {
		specials.Files[i].Name = strings.Replace(specials.Files[i].Name, "S01E", "S00E", 1)
	}
	matches := seasonMatch(item, specials)
	matches[0].Record.SeasonTvdb, matches[0].Specials = 0, []int{5, 6}
	got := Findings(New(Config{}).Compare(matches))
	if len(got) != 1 || got[0].Status != StatusBetter || got[0].Season != 0 || !slices.Equal(got[0].Episodes, []int{6}) || got[0].ReleaseBytes != 12*newBytes || got[0].CurrentBytes != 0 {
		t.Errorf("findings = %+v, want a better release for special 6 with the download's size alone", got)
	}
}

// TestAPartlyBestSeasonInDoubtStaysSilent: no finding when no release that can be had
// surely has the other episodes.
func TestAPartlyBestSeasonInDoubtStaysSilent(t *testing.T) {
	twoCuts := pack(1, 12, 1)
	twoCuts.Files = append(twoCuts.Files, seadex.File{Name: "Show S01 1080p/[SubsPlease] Show - S01E12 Extended (1080p x264).mkv", Length: newBytes})
	unnumbered := pack(1, 12, 1)
	for i := range unnumbered.Files {
		unnumbered.Files[i].Name = "[SubsPlease] Show " + string(rune('A'+i)) + " (1080p x264).mkv"
	}
	for name, torrents := range map[string][]seadex.Torrent{
		"the best release has no more":     {pack(1, 5, 1)},
		"it lacks the last episode":        {pack(1, 11, 1)},
		"two best releases share the rest": {pack(1, 9, 1), from("MTBB", "Nyaa", "https://nyaa.si/view/7", pack(10, 12, 2))},
		"an episode in two cuts":           {twoCuts},
		"names without numbers":            {unnumbered},
		"the rest only on AnimeBytes":      {pack(1, 5, 1), from("PMR", "AB", "/torrents.php?id=1&torrentid=2", pack(6, 12, 2))},
		"only an alternative has it all": {pack(1, 5, 1), func() seadex.Torrent {
			a := from("X", "Nyaa", "https://nyaa.si/view/9", pack(1, 12, 3))
			a.IsBest = false
			return a
		}()},
	} {
		t.Run(name, func(t *testing.T) {
			if got := Findings(New(Config{}).Compare(seasonMatch(partlyHeld("subsplease"), torrents...))); len(got) != 0 {
				t.Errorf("findings = %+v, want none", got)
			}
		})
	}
}

// TestTheReportNamesTheSameEpisodesAsTheFinding: both read the one decision.
func TestTheReportNamesTheSameEpisodesAsTheFinding(t *testing.T) {
	matches := seasonMatch(partlyHeld("subsplease"), pack(1, 12, 1))
	findings, rows := Findings(New(Config{}).Compare(matches)), audit.New(audit.Config{}).Verdicts(matches, nil, nil)
	if len(findings) != 1 || len(rows) != 1 {
		t.Fatalf("findings %+v, rows %+v, want one of each", findings, rows)
	}
	f, row := findings[0], rows[0]
	var episodes []int
	for _, p := range row.Pairs {
		episodes = append(episodes, p.Episode)
	}
	if row.Verdict != audit.VerdictUnlisted || row.Qualifier != "" || row.Season != f.Season || !slices.Equal(episodes, f.Episodes) || !slices.Equal(row.Groups, f.CurrentGroups) {
		t.Errorf("row %q %q of season %d %v from %v, want the finding's season %d %v from %v, unlisted", row.Verdict, row.Qualifier, row.Season, episodes, row.Groups, f.Season, f.Episodes, f.CurrentGroups)
	}
}

// TestAPartlyBestSeasonNamesWhatHidesTheRest: the only best release with the other
// episodes is kept out, so there is no finding, and the copy is not called at best.
func TestAPartlyBestSeasonNamesWhatHidesTheRest(t *testing.T) {
	remux := from("MTBB", "Nyaa", "https://nyaa.si/view/7", pack(6, 12, 2))
	for i := range remux.Files {
		remux.Files[i].Name = strings.Replace(remux.Files[i].Name, "(1080p", "(BD Remux 1080p", 1)
	}
	first := remux
	first.Files = slices.Clone(remux.Files[:1])
	first.Files[0].Length++
	fromRemux := partlyHeld("subsplease")
	fromRemux.FileBytes[106] = first.Files[0].Length
	for name, tc := range map[string]struct {
		item   *library.Item
		cfg    Config
		rest   seadex.Torrent
		more   []seadex.Torrent
		code   string
		filter Filter
	}{
		"one that can be had has all but the episode held from a remux, which is left out": {
			item: fromRemux, cfg: Config{Filter: filter.Options{ExcludeRemux: true}}, rest: first,
			more: []seadex.Torrent{from("MTBB", "Nyaa", "https://nyaa.si/view/9", pack(7, 12, 3))}, code: "none_at_best",
		},
		"a remux, left out":                                          {cfg: Config{Filter: filter.Options{ExcludeRemux: true}}, rest: remux, code: "none_filtered", filter: filterRemux},
		"on AnimeBytes, which is off":                                {rest: from("PMR", "AB", "/torrents.php?id=1&torrentid=2", pack(6, 12, 2)), code: "none_filtered", filter: filterAnimeBytes},
		"on a tracker with no link":                                  {cfg: Config{AnimeBytes: true}, rest: from("X", "Unknown", "https://example.invalid/7", pack(6, 12, 2)), code: "none_unobtainable"},
		"in no release: the rest is at best as far as anybody knows": {rest: from("X", "Nyaa", "https://nyaa.si/view/8", pack(6, 11, 2)), code: "none_at_best"},
	} {
		t.Run(name, func(t *testing.T) {
			item := cmp.Or(tc.item, partlyHeld("subsplease"))
			got := New(tc.cfg).Compare(seasonMatch(item, append(tc.more, pack(1, 5, 1), tc.rest)...))
			if len(got) != 1 || got[0].Code() != tc.code || got[0].Filter != tc.filter {
				t.Errorf("outcomes %+v, want %s by %q", got, tc.code, tc.filter)
			}
		})
	}
}
