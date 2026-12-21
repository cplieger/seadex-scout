package indexer

import (
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// offeredSpecial is an entry under resolved season 0 whose map puts its
// entryEpisodes episodes on the TVDB specials run, with no show title when
// titled is false.
func offeredSpecial(titled bool, entryEpisodes int, run ...int) EntryInfo {
	info := EntryInfo{
		SeriesTitle: "Show", Kind: KindSeries, TvdbID: routedTvdbID, SeasonKnown: true,
		TwinEpisodes: run, TwinEntryEpisodes: entryEpisodes,
	}
	if titled {
		info.Title = "Show"
	}
	return info
}

func filesTorrent(names ...string) seadex.Torrent {
	t := seadex.Torrent{ReleaseGroup: "G"}
	for _, n := range names {
		t.Files = append(t.Files, seadex.File{Name: n, Length: 1 << 30})
	}
	return t
}

// specialHolders is one curated ref per entry info, all holding t, keyed "k",
// with the info func that answers them by AniList id (1, 2, ...).
func specialHolders(t seadex.Torrent, infos ...EntryInfo) (map[string][]curatedRef, EntryInfoFunc) {
	refs := make([]curatedRef, len(infos))
	for i := range infos {
		e := &seadex.Entry{AniListID: i + 1, Torrents: []seadex.Torrent{t}}
		refs[i] = curatedRef{entry: e, torrent: &e.Torrents[0]}
	}
	return map[string][]curatedRef{"k": refs}, func(alID int) EntryInfo { return infos[alID-1] }
}

// TestSpecialPlacementWritesOnlyTheMappedRun: under a resolved season 0 the
// one placement a title gets is the mapped special run the whole torrent is,
// the twin's run, never the files' own numbers, which count the entry's
// episodes: "OVA - 01" of an entry the map puts on S00E05 is S00E05. With no
// run proved there is no token.
func TestSpecialPlacementWritesOnlyTheMappedRun(t *testing.T) {
	tests := map[string]struct {
		info  EntryInfo
		want  string
		files []string
	}{
		"an absolute number on a run from 5":      {files: []string{"Show OVA - 01 (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 5), want: "S00E05"},
		"a cour-local SxxExx on a run from 5":     {files: []string{"Show OVA - S01E01 (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 5), want: "S00E05"},
		"an S00 token of the file's own":          {files: []string{"Show - S00E01 (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 5), want: "S00E05"},
		"a pack on its two-episode run":           {files: []string{"Show OVA - 01 [G].mkv", "Show OVA - 02 [G].mkv"}, info: offeredSpecial(true, 2, 7, 8), want: "S00E07-E08"},
		"a marker-less film on a one-episode run": {files: []string{"Show Movie (1080p) [G].mkv"}, info: offeredSpecial(true, 1, 3), want: "S00E03"},
		"no run":                                {files: []string{"Show OVA - 01 [G].mkv"}, info: offeredSpecial(true, 1)},
		"one file of a two-episode run":         {files: []string{"Show OVA - 02 [G].mkv"}, info: offeredSpecial(true, 2, 5, 6)},
		"a pack holding more than the entry":    {files: []string{"Show - 01 [G].mkv", "Show - 02 [G].mkv"}, info: offeredSpecial(true, 1, 8)},
		"a run that is not consecutive":         {files: []string{"Show OVA - 01 [G].mkv", "Show OVA - 02 [G].mkv"}, info: offeredSpecial(true, 2, 5, 9)},
		"an entry count the map does not state": {files: []string{"Show OVA - 01 [G].mkv"}, info: offeredSpecial(true, 0, 5)},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			if got := tokenFor(&tor, &tc.info); got != tc.want {
				t.Errorf("token = %q, want %q", got, tc.want)
			}
			twin := ""
			if first, last, ok := twinRun(&tor, &tc.info); ok {
				twin = renderToken(wanted{kind: wantEpisodes, first: first, last: last})
			}
			if twin != tc.want {
				t.Errorf("twin run token = %q, want the title's %q", twin, tc.want)
			}
		})
	}
}

// TestDerivedSpecialTitleWritesTheMappedRun pins derive's formatting under a
// resolved season 0: the mapped run replaces the last token, single or pack,
// absolute or SxxExx, keeping the payload's revision; with no run the name is
// kept whole and unplaced.
func TestDerivedSpecialTitleWritesTheMappedRun(t *testing.T) {
	tests := map[string]struct {
		info   EntryInfo
		want   string
		files  []string
		placed bool
	}{
		"an absolute single":           {files: []string{"[G] Show OVA - 01 (1080p).mkv"}, info: offeredSpecial(false, 1, 5), want: "[G] Show OVA S00E05 (1080p)", placed: true},
		"an absolute single, revised":  {files: []string{"[G] Show OVA - 01v2 (1080p).mkv"}, info: offeredSpecial(false, 1, 5), want: "[G] Show OVA S00E05 [v2] (1080p)", placed: true},
		"an SxxExx single":             {files: []string{"Show OVA - S01E01 (1080p) [G].mkv"}, info: offeredSpecial(false, 1, 5), want: "Show OVA - S00E05 (1080p) [G]", placed: true},
		"an absolute pack":             {files: []string{"[G] Show OVA - 01 (1080p).mkv", "[G] Show OVA - 02 (1080p).mkv"}, info: offeredSpecial(false, 2, 7, 8), want: "[G] Show OVA S00E07-E08 (1080p)", placed: true},
		"a single with no run":         {files: []string{"[G] Show OVA - 01 (1080p).mkv"}, info: offeredSpecial(false, 1), want: "[G] Show OVA - 01 (1080p)"},
		"an SxxExx single with no run": {files: []string{"Show OVA - S01E01 (1080p) [G].mkv"}, info: offeredSpecial(false, 1), want: "Show OVA - S01E01 (1080p) [G]"},
		"a pack with no run":           {files: []string{"[G] Show OVA - 01 (1080p).mkv", "[G] Show OVA - 02 (1080p).mkv"}, info: offeredSpecial(false, 2), want: "[G] Show OVA - 01 (1080p)"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tor := filesTorrent(tc.files...)
			if d := derive(&tor, &tc.info); d.title != tc.want || d.placed != tc.placed {
				t.Errorf("derive = (%q, placed %v), want (%q, placed %v)", d.title, d.placed, tc.want, tc.placed)
			}
		})
	}
}

// TestSpecialRSSTitleNeedsTheHoldersAgreement: a release a special holds is
// placed only when every holder agrees on its run (specialDecision); one two
// specials hold on different runs, or a special and a season hold, gets the
// show title alone on every holder's title, never one holder's placement.
func TestSpecialRSSTitleNeedsTheHoldersAgreement(t *testing.T) {
	tor := filesTorrent("Show OVA - 01 (1080p) [G].mkv")
	five, six := offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 6)
	season1 := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID, Season: 1, SeasonKnown: true}
	tests := map[string]struct {
		tor     seadex.Torrent
		want    string
		holders []EntryInfo
		agreed  bool
	}{
		"one holder":                 {holders: []EntryInfo{five}, agreed: true, want: "Show S00E05 1080p [G]"},
		"two holders on one run":     {holders: []EntryInfo{five, five}, agreed: true, want: "Show S00E05 1080p [G]"},
		"two holders on two runs":    {holders: []EntryInfo{five, six}, want: "Show 1080p [G]"},
		"a holder with no run":       {holders: []EntryInfo{five, offeredSpecial(true, 1)}, want: "Show 1080p [G]"},
		"a holder on a season":       {holders: []EntryInfo{five, season1}, want: "Show 1080p [G]"},
		"a holder on a season first": {holders: []EntryInfo{season1, five}, want: "Show 1080p [G]"},
		"a holder with no season whose file reads the run": {
			tor: filesTorrent("Show - S00E05 (1080p) [G].mkv"), holders: []EntryInfo{{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID}, five}, want: "Show 1080p [G]",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if tc.tor.Files == nil {
				tc.tor = tor
			}
			cur, info := specialHolders(tc.tor, tc.holders...)
			specials, _, agreed := specialDecision(cur["k"], info)
			if !specials || agreed != tc.agreed {
				t.Fatalf("specialDecision = (specials %v, agreed %v), want (true, %v)", specials, agreed, tc.agreed)
			}
			for i := range tc.holders {
				cands := rssCandidates(&tc.tor, &tc.holders[i], agreed)
				if len(cands) == 0 || cands[0].title != tc.want {
					t.Errorf("holder %d: first candidate of %d = %+v, want %q", i+1, len(cands), cands, tc.want)
				}
			}
		})
	}
}

// TestSpecialHarvestedTitlePlacesOnlyTheAgreedRun: over a release a specials
// entry holds, a harvested tracker title replaces the item's own only when it
// places nothing or exactly the holders' agreed run: a whole-specials title
// over a census of one episode is corrected to that run, and any other
// placement (the whole S00 over a pack, a tracker's own episode number,
// holders on two runs) leaves the item's title as it was.
func TestSpecialHarvestedTitlePlacesOnlyTheAgreedRun(t *testing.T) {
	const own = "Show S00E05 1080p [G]"
	single := filesTorrent("Show OVA - 01.mkv")
	pack := filesTorrent("Show OVA - 01.mkv", "Show OVA - 02.mkv")
	tests := map[string]struct {
		raw, want string
		tor       seadex.Torrent
		holders   []EntryInfo
	}{
		"a whole-specials title corrected to the run": {raw: "Show S00 [1080p]", tor: single, holders: []EntryInfo{offeredSpecial(true, 1, 5)}, want: "Show S00E05 [1080p]"},
		"a title on the run":                          {raw: "Show S00E05 [1080p]", tor: single, holders: []EntryInfo{offeredSpecial(true, 1, 5)}, want: "Show S00E05 [1080p]"},
		"a title placing nothing":                     {raw: "[Grp] Show [1080p]", tor: single, holders: []EntryInfo{offeredSpecial(true, 1, 5)}, want: "[Grp] Show [1080p]"},
		"the tracker's own episode number":            {raw: "Show S00E01 [1080p]", tor: single, holders: []EntryInfo{offeredSpecial(true, 1, 5)}, want: own},
		"the whole S00 over a pack":                   {raw: "Show S00 [1080p]", tor: pack, holders: []EntryInfo{offeredSpecial(true, 2, 7, 8)}, want: own},
		"no run":                                      {raw: "Show S00 [1080p]", tor: single, holders: []EntryInfo{offeredSpecial(true, 1)}, want: own},
		"a file's own S00 episode is not the run":     {raw: "Show S00 [1080p]", tor: filesTorrent("Show S00E01.mkv"), holders: []EntryInfo{offeredSpecial(true, 1, 5)}, want: "Show S00E05 [1080p]"},
		"holders on two runs":                         {raw: "Show S00 [1080p]", tor: single, holders: []EntryInfo{offeredSpecial(true, 1, 5), offeredSpecial(true, 1, 6)}, want: own},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cur, info := specialHolders(tc.tor, tc.holders...)
			if got := servedOver(t, cur, info, own, tc.raw); got != tc.want {
				t.Errorf("served title over %q = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
	// Two payloads edit nothing, but the title is still read, even over files
	// with no episode evidence: one placing nothing is served, a whole S00 is
	// not corrected and not served.
	for raw, want := range map[string]string{"[Grp] Show [1080p]": "[Grp] Show [1080p]", "Show S00 [1080p]": own} {
		for _, files := range []seadex.Torrent{single, filesTorrent("Show OVA.mkv")} {
			if got := servedOver(t, twoPayloads(files), func(int) EntryInfo { return offeredSpecial(true, 1, 5) }, own, raw); got != want {
				t.Errorf("two payloads of %q: served title over %q = %q, want %q", files.Files[0].Name, raw, got, want)
			}
		}
	}
}

// twoPayloads is t held by two specials under two info hashes, keyed "k".
func twoPayloads(t seadex.Torrent) map[string][]curatedRef {
	a, b := t, t
	a.InfoHash, b.InfoHash = strings.Repeat("a", 40), strings.Repeat("b", 40)
	return map[string][]curatedRef{"k": {
		{entry: &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{a}}, torrent: &a},
		{entry: &seadex.Entry{AniListID: 2, Torrents: []seadex.Torrent{b}}, torrent: &b},
	}}
}

// servedOver is the title an item keyed "k", titled own, serves once
// applyTitles judges the harvested raw over cur.
func servedOver(t *testing.T, cur map[string][]curatedRef, info EntryInfoFunc, own, raw string) string {
	t.Helper()
	items := []journalItem{{Key: "k", Title: own, TitlePolicy: titlePolicyVersion}}
	applyTitles(items, map[string]string{"k": raw}, titleAudit{census: censusOver(cur, info), check: testCheck(t)})
	return items[0].Title
}

// TestHarvestedSpecialsTitleOutsideSpecialsTakesTheFilesOwnEpisode: over a
// release held by one series with no resolved season, a whole-specials
// title over one file is corrected to the file's own S00 episode or range;
// over a file with an absolute number, which counts the entry's episodes,
// it is not served and the item keeps its own title.
func TestHarvestedSpecialsTitleOutsideSpecialsTakesTheFilesOwnEpisode(t *testing.T) {
	unresolved := EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID}
	tests := map[string]struct {
		file, want string
	}{
		"the file's own S00 episode": {file: "Show S00E05 (1080p) [G].mkv", want: "Show S00E05 [1080p]"},
		"the file's own S00 range":   {file: "Show S00E05-E06 (1080p) [G].mkv", want: "Show S00E05-E06 [1080p]"},
		"an absolute number":         {file: "Show - 05 (1080p) [G].mkv", want: "Show 1080p [G]"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cur, info := specialHolders(filesTorrent(tc.file), unresolved)
			if got := servedOver(t, cur, info, "Show 1080p [G]", "Show S00 [1080p]"); got != tc.want {
				t.Errorf("served title over %q = %q, want %q", "Show S00 [1080p]", got, tc.want)
			}
		})
	}
}

// TestHarvestedWholeSpecialsOnOneLineIsWithheld: one Sonarr line reading a
// harvested title as the whole S00 withholds it over one episode. v5 reads
// "Season 00 Part 2" as season 0 and v4 as S01E02, so no edit is made; the
// item keeps its own title, and the title is reported as a whole season
// over one episode, uncorrected.
func TestHarvestedWholeSpecialsOnOneLineIsWithheld(t *testing.T) {
	const own, raw = "Show 1080p [G]", "Show Season 00 Part 2"
	check := testCheck(t)
	r := check.read(raw)
	if v4, v5 := &r.lines[0], &r.lines[1]; r.outcome != titleOK || v4.kind == placeSeason || !v5.read || v5.kind != placeSeason || v5.season != 0 {
		t.Fatalf("%q reads %+v, want the whole S00 on v5 only", raw, r)
	}
	type report struct {
		key                             string
		titlePack, filesPack, corrected bool
	}
	var reports []report
	cur, info := specialHolders(filesTorrent("Show - S01E05 (1080p) [G].mkv"), EntryInfo{Title: "Show", Kind: KindSeries, TvdbID: routedTvdbID})
	audit := titleAudit{census: censusOver(cur, info), check: check, report: func(k string, tp, fp, c bool) { reports = append(reports, report{k, tp, fp, c}) }}
	items := []journalItem{{Key: "k", Title: own, TitlePolicy: titlePolicyVersion}}
	applyTitles(items, map[string]string{"k": raw}, audit)
	if want := []report{{"k", true, false, false}}; items[0].Title != own || !slices.Equal(reports, want) {
		t.Errorf("served %q with reports %+v, want %q kept with reports %+v", items[0].Title, reports, own, want)
	}
}
