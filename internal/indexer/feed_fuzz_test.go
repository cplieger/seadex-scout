package indexer

import (
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// FuzzDerivedTitle_boundedAndTrimmed exercises the title of an entry with no
// Sonarr route on arbitrary SeaDex-supplied file names and release groups
// (untrusted upstream strings the regex pipeline parses): it never panics, is
// trimmed, never exceeds the longest input, since every transformation only
// shrinks, and keeps no episode number of a name that says more than one,
// since nothing proves that place.
func FuzzDerivedTitle_boundedAndTrimmed(f *testing.F) {
	f.Add("Frieren Beyond Journey's End - S01E07 (BD Remux 1080p) [PMR].mkv", "Frieren Beyond Journey's End - S01E08 (BD Remux 1080p) [PMR].mkv", "PMR")
	f.Add("[Grp] Some Show - 07 (1080p).mkv", "[Grp] Some Show - 08 (1080p).mkv", "")
	f.Add("NCED 01 (BD Remux 1080p AVC FLAC) [PMR].mkv", "Show Title - S02E01 (BD 1080p) [Grp].mkv", "Grp")
	f.Add("A Silent Voice (2016) (BD 1080p x264 FLAC) [Group].mkv", "", "Group")
	f.Add("", "", "  spaced group  ")
	f.Add("Scum.of.the.Brave.S01E05.1080p.CR.WEB-DL-VARYG.mkv", "", "VARYG")
	f.Add("[LostYears] Frieren - S01E15v2 (WEB 1080p) [3564C0AD].mkv", "[LostYears] Frieren - S01E16 (WEB 1080p) [06E8039D].mkv", "LostYears")
	f.Add("Show - 07.mkv", "Show - 08.mkv", "")
	f.Add("[Grp]_Show_-_01_(1080p).mkv", "[Grp]_Show_-_02_(1080p).mkv", "Grp")
	f.Add("S01E01/Movie Cut A.mkv", "S01E02/Movie Cut B.mkv", "")
	f.Fuzz(func(t *testing.T, name1, name2, group string) {
		tor := &seadex.Torrent{
			ReleaseGroup: group,
			Files:        []seadex.File{{Name: name1}, {Name: name2}},
		}
		got := derivedTitle(tor, &EntryInfo{}, true)
		if base, named := fileNameBase(tor); named && hasNonTokenText(base) && payload.HasEpisodeEvidence(got) {
			t.Errorf("derivedTitle(%q, %q, group %q) = %q, which keeps an unproven number", name1, name2, group, got)
		}
		if got != strings.TrimSpace(got) {
			t.Errorf("derivedTitle(%q, %q, group %q) = %q, not trimmed", name1, name2, group, got)
		}
		if maxIn := max(len(name1), len(name2), len(group)); len(got) > maxIn {
			t.Errorf("derivedTitle(%q, %q, group %q) = %q (len %d), exceeds longest input (len %d)",
				name1, name2, group, got, len(got), maxIn)
		}
	})
}

// FuzzDerivedTitle_singleVideoPreservesName pins the single-video oracle the
// bounded/trimmed target above cannot: for a torrent holding exactly one recognized
// video file, the synthesized title is a trimmed COMPONENT of that file's own path -
// specifically the trimmed base name whenever the base carries episode evidence - so a
// degenerate implementation that always returns "" (or one that invents text) cannot
// pass. The component form rather than always the base name is titleBase's headline
// rule: a base carrying no episode evidence yields to the nearest ancestor directory
// that has both evidence and text of its own.
func FuzzDerivedTitle_singleVideoPreservesName(f *testing.F) {
	f.Add("Show - S01E01 (1080p) [Grp]")
	f.Add("  Movie Title (2026)  ")
	f.Add("Season 1/Show - S01E01")
	f.Add("[Grp] Show S01E01-E12 (1080p)/01")
	f.Add("S01E01/Movie Cut A")
	f.Fuzz(func(t *testing.T, base string) {
		tor, meta := &seadex.Torrent{Files: []seadex.File{{Name: base + ".mkv"}}}, &EntryInfo{TvdbID: routedTvdbID}
		got, placed := derivedTitle(tor, meta, true), tokenFor(tor, meta) != ""
		components := strings.Split(base, "/")
		if slices.ContainsFunc(components, func(c string) bool {
			// A number that proves no place is taken out or respelled, also one
			// only the trimmed name shows.
			trimmed := payload.HasEpisodeEvidence(strings.TrimSpace(c))
			return !placed && trimmed || trimmed != payload.HasEpisodeEvidence(c)
		}) {
			return
		}
		own := components[len(components)-1]
		if payload.HasEpisodeEvidence(own) {
			if want := strings.TrimSpace(own); got != want {
				t.Errorf("derivedTitle(single video %q) = %q, want %q (a base name carrying episode evidence headlines)", base, got, want)
			}
			return
		}
		for _, component := range components {
			if got == strings.TrimSpace(component) {
				return
			}
		}
		t.Errorf("derivedTitle(single video %q) = %q, want a trimmed component of the file's own path", base, got)
	})
}

// FuzzValidInfoHash_normalizedShapeAndIdempotent exercises the info-hash
// sanitizer on arbitrary untrusted input (SeaDex record InfoHash fields and
// Prowlarr torznab:attr values). Invariants: every non-empty result is exactly
// 40 lowercase-hex bytes, and the sanitizer is idempotent - so a value can
// never normalize differently between snapshot build (buildSnapshot) and
// lookup, which would silently break hash matching.
func FuzzValidInfoHash_normalizedShapeAndIdempotent(f *testing.F) {
	f.Add("143ed15e5e3df072ae91adaeb149973a887590dd")
	f.Add("143ED15E5E3DF072AE91ADAEB149973A887590DD")
	f.Add("  143ed15e5e3df072ae91adaeb149973a887590dd  ")
	f.Add("<redacted>")
	f.Add("g43ed15e5e3df072ae91adaeb149973a887590dd")
	f.Add("")
	f.Fuzz(func(t *testing.T, h string) {
		got := validInfoHash(h)
		if got != "" {
			if len(got) != 40 {
				t.Fatalf("validInfoHash(%q) = %q (len %d), want empty or 40 bytes", h, got, len(got))
			}
			for i := range len(got) {
				c := got[i]
				if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
					t.Fatalf("validInfoHash(%q) = %q, contains non-lowercase-hex byte %q", h, got, c)
				}
			}
		}
		if again := validInfoHash(got); again != got {
			t.Fatalf("validInfoHash not idempotent: validInfoHash(%q) = %q, re-applying gives %q", h, got, again)
		}
	})
}

// FuzzSynthesizeTitle_titledAndTrimmed exercises the assembled-title path on
// arbitrary show metadata and SeaDex file names (the untrusted strings the
// episode-marker regexes and the flag classifier parse). Invariants: it never
// panics, the result carries no leading/trailing whitespace, and with a
// non-blank show title the result begins with that trimmed title - so a
// degenerate implementation returning "" (or one that lets hostile file names
// displace the show title) cannot pass. The derivedTitle fallback (blank title)
// has its own two targets above.
func FuzzSynthesizeTitle_titledAndTrimmed(f *testing.F) {
	f.Add("Frieren: Beyond Journey's End", 2023, 1, false, false, true,
		"Frieren - S01E07 (BD Remux 1080p) [PMR].mkv", "Frieren - S01E08 (BD Remux 1080p) [PMR].mkv", "PMR")
	f.Add("A Silent Voice", 2016, 0, true, false, false,
		"A Silent Voice (2016) (BD 1080p x264 FLAC) [Group].mkv", "", "Group")
	f.Add("Show OVA", 0, 0, false, true, false, "Show OVA - 01.mkv", "Show OVA - 02.mkv", "")
	f.Add("One Piece", 1999, 0, false, false, false, "[Grp] One Piece - 1085 (1080p).mkv", "", "Grp")
	f.Add("", 0, 0, false, false, false, "Show - S01E01.mkv", "NCED 01.mkv", "  spaced  ")
	f.Fuzz(func(t *testing.T, title string, year, season int, isMovie, seasonKnown, dual bool, name1, name2, group string) {
		tor := &seadex.Torrent{
			ReleaseGroup: group,
			DualAudio:    dual,
			Files:        []seadex.File{{Name: name1}, {Name: name2}},
		}
		meta := EntryInfo{TvdbID: routedTvdbID, Title: title, Year: year, Season: season, SeasonKnown: seasonKnown, Kind: kindOf(isMovie)}
		got := synthesizeTitle(tor, &meta, true)
		if got != strings.TrimSpace(got) {
			t.Errorf("synthesizeTitle(title %q) = %q, not trimmed", title, got)
		}
		if want := strings.TrimSpace(title); want != "" && !strings.HasPrefix(got, want) {
			t.Errorf("synthesizeTitle(title %q) = %q, want it to begin with the trimmed show title", title, got)
		}
	})
}

// FuzzTitleAuditServed_editsOnlyToTheCensusEpisode: over any trimmed
// tracker title and one file name with no explicit revision,
// titleAudit.served serves the title as harvested or edited only in its
// season token into the file's one episode, read as exactly that episode on
// both lines, and withholds it only when its read did not finish or refused
// it, it places season 0, or a line reads it as a whole season the file
// refutes.
func FuzzTitleAuditServed_editsOnlyToTheCensusEpisode(f *testing.F) {
	f.Add("Show - S01 [1080p][x265]-GRP", "Show - S01E07.mkv")
	f.Add("Show Season 2", "Show - 07.mkv")
	f.Add("[Grp] Show [S01][1080p]", "Show - S01E01-E13.mkv")
	f.Add("Show - S01 05", "Show - S01E07.mkv")
	f.Add("Show - S01 EXTRAS", "Show - S01E15.mkv")
	f.Add("Show - S01E07 [1080p]", "Show - S01E07.mkv")
	f.Add("Show Stagione 2", "07.mkv")
	f.Add("Show S01 1080p 05", "Show - S01E05.mkv")
	f.Add("[0]0X00 (S0", "Show - S01E07.mkv")
	f.Add("[000] Ax00 [S1]A1010\x80]", "Show S0E0000.mkv")
	f.Add("Show S00E05 [1080p]", "Show - S00E05.mkv")
	f.Add("Show S00 [1080p]", "Show S00E05 (1080p).mkv")
	f.Add("Show S01 [1080p]", "Show S01E00.mkv")
	f.Add("", "")
	f.Fuzz(func(t *testing.T, rawTitle, file string) {
		title := strings.TrimSpace(rawTitle)
		e := &seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Files: []seadex.File{{Name: file, Length: 1 << 30}}}}}
		census := censusOver(map[string][]curatedRef{"k": {{entry: e, torrent: &e.Torrents[0]}}}, routedInfo)
		c := census["k"]
		h := c.holders[0].files
		if h.Revision.Explicit() {
			// A revisioned file name adds the revision edit, pinned elsewhere.
			return
		}
		check := testCheck(t)
		got, judged := titleAudit{census: census, check: check}.served("k", title)
		// A read the reader cut or the budget skipped decides nothing, in the
		// audit or in a read below: the case ends there.
		cut := func() bool { return check.skipped+check.interrupted > 0 }
		if !judged {
			if r := check.read(title); !cut() && r.outcome == titleOK && !r.placesSeasonZero() && !r.vetoedBy(c.veto()) {
				t.Fatalf("served(%q) is withheld, but its read finished, places no season 0, and no line reads it as a whole season the file refutes", title)
			}
			return
		}
		// No decision authorizes season 0 over this census: nothing served
		// places it.
		if r := check.read(got); !cut() && r.placesSeasonZero() {
			t.Fatalf("served(%q) = %q, which places season 0", title, got)
		}
		if got == title {
			return
		}
		before := check.read(title)
		if cut() {
			return
		}
		p, plain := before.plain()
		if !plain || p.kind != placeSeason || h.Grade != packEvidenceSingle {
			t.Fatalf("served(%q) = %q, but the title is no plain whole season over one episode", title, got)
		}
		w := wanted{kind: wantEpisodes, season: p.season, first: h.Span.First, last: h.Span.Last}
		token := renderToken(w)
		if want := title[:p.tokenStart] + token + title[p.tokenEnd:]; got != want {
			t.Fatalf("served(%q) = %q, want only the season token edited: %q", title, got, want)
		}
		after := check.read(got)
		if cut() {
			return
		}
		if q, ok := after.plain(); !ok || q.kind != placeEpisodes || q.season != w.season || q.first != w.first || q.last != w.last {
			t.Fatalf("served(%q) = %q, read as %+v (plain %v), want episodes %+v", title, got, q, ok, w)
		}
	})
}
