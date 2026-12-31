package compare

import (
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/cplieger/seadex-scout/internal/tracker"
)

// TestCandidateStableKeyBoundsOversizedComponents pins the size bound on the
// headline tie-break key: SeaDex admits arbitrarily long URLs (48 MiB pages,
// up to 512 torrents per entry), so each memoized candidate key must reduce an
// oversized component set to a fixed-size hashed identity. Distinct oversized
// candidates must still key differently and select the same headline regardless
// of upstream order.
func TestCandidateStableKeyBoundsOversizedComponents(t *testing.T) {
	oversized := func(tag string) candidate {
		return candidate{
			rel: release.Release{Group: "Grp" + tag, Tracker: "Nyaa", Resolution: "1080p", TrackerType: tracker.Public},
			torrent: seadex.Torrent{
				Tracker:  "Nyaa",
				InfoHash: tag,
				URL:      "https://nyaa.si/view/" + tag + "?pad=" + strings.Repeat("x", keyenc.MaxComponentBytes),
			},
		}
	}
	a, b := oversized("aaa"), oversized("bbb")
	keyA, keyB := candidateStableKey(&a), candidateStableKey(&b)
	if len(keyA) > 128 {
		t.Errorf("candidateStableKey over an oversized URL = %d bytes, want bounded (hashed component)", len(keyA))
	}
	if keyA == keyB {
		t.Error("distinct oversized candidates must not share a stable key")
	}
	forward := []candidate{a, b}
	reversed := []candidate{b, a}
	fwd, rev := representative(forward), representative(reversed)
	if fwd.torrent.InfoHash != rev.torrent.InfoHash {
		t.Errorf("representative over oversized candidates depends on upstream order: forward picked %q, reversed picked %q",
			fwd.torrent.InfoHash, rev.torrent.InfoHash)
	}
}

// TestCandidateStableKeyDistinguishesEveryComponent pins the COMPONENT SET of the headline
// tie-break key: two candidates differing in any single classified field must key
// differently. A component dropped from candidateStableKey collapses such a pair onto one
// key, and betterCandidate's final tie-break then falls through to upstream slice order -
// the failure the key exists to prevent (a flipped headline changes the finding identity
// of an unchanged finding: a duplicate alert plus a false resolution). The bounds and
// permutation tests vary several fields at once, so neither notices one missing component.
func TestCandidateStableKeyDistinguishesEveryComponent(t *testing.T) {
	base := candidate{
		rel: release.Release{
			Group: "SubsPlease", Tracker: "Nyaa", Resolution: "1080p", Codec: "x265",
			Kind: release.KindEncode, Reason: "encode from name", TrackerType: tracker.Public,
		},
		torrent: seadex.Torrent{Tracker: "Nyaa", InfoHash: "aaaa", URL: "https://nyaa.si/view/1"},
	}
	tests := []struct {
		mutate func(c *candidate)
		name   string
	}{
		{name: "group", mutate: func(c *candidate) { c.rel.Group = "Erai-raws" }},
		{name: "tracker", mutate: func(c *candidate) { c.rel.Tracker = "AnimeTosho" }},
		{name: "resolution", mutate: func(c *candidate) { c.rel.Resolution = "720p" }},
		{name: "codec", mutate: func(c *candidate) { c.rel.Codec = "x264" }},
		{name: "kind", mutate: func(c *candidate) { c.rel.Kind = release.KindRemux }},
		{name: "reason", mutate: func(c *candidate) { c.rel.Reason = "remux from notes" }},
		{name: "info hash", mutate: func(c *candidate) { c.torrent.InfoHash = "bbbb" }},
		{name: "published url", mutate: func(c *candidate) { c.torrent.URL = "https://nyaa.si/view/2" }},
		{name: "dual audio", mutate: func(c *candidate) { c.rel.DualAudio = true }},
	}
	baseKey := candidateStableKey(&base)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			variant := base
			tt.mutate(&variant)
			if got := candidateStableKey(&variant); got == baseKey {
				t.Errorf("candidateStableKey ignores %s: both candidates key %q, so an equal-rank pair differing only there resolves by upstream slice order", tt.name, got)
			}
		})
	}
}

func TestRepresentativePrefersResolutionThenPublic(t *testing.T) {
	higherRes := []candidate{
		{rel: release.Release{Resolution: "720p", TrackerType: tracker.Public}},
		{rel: release.Release{Resolution: "1080p", TrackerType: tracker.Private}},
	}
	if rep := representative(higherRes); rep.rel.Resolution != "1080p" {
		t.Errorf("headline resolution = %q, want highest 1080p", rep.rel.Resolution)
	}

	tie := []candidate{
		{rel: release.Release{Resolution: "1080p", TrackerType: tracker.Private}},
		{rel: release.Release{Resolution: "1080p", TrackerType: tracker.Public}},
	}
	if rep := representative(tie); rep.rel.TrackerType != tracker.Public {
		t.Errorf("on a resolution tie the public tracker must win, got %q", rep.rel.TrackerType)
	}

	// Equal-ranked candidates must select the same representative whatever
	// order the upstream returned them in: the headline's identity enters the
	// dedupe key, so an order-dependent pick would emit a different key (a
	// duplicate alert plus a false resolution) for an unchanged finding.
	forward := []candidate{
		{
			rel:     release.Release{Group: "GrpA", Resolution: "1080p", TrackerType: tracker.Public},
			torrent: seadex.Torrent{Tracker: "Nyaa", InfoHash: "aaa", URL: "https://nyaa.si/view/1"},
		},
		{
			rel:     release.Release{Group: "GrpB", Resolution: "1080p", TrackerType: tracker.Public},
			torrent: seadex.Torrent{Tracker: "Nyaa", InfoHash: "bbb", URL: "https://nyaa.si/view/2"},
		},
	}
	reversed := []candidate{forward[1], forward[0]}
	fwd, rev := representative(forward), representative(reversed)
	if fwd.torrent.InfoHash != rev.torrent.InfoHash || fwd.torrent.URL != rev.torrent.URL {
		t.Errorf("representative depends on upstream order: forward picked %q, reversed picked %q",
			fwd.torrent.InfoHash, rev.torrent.InfoHash)
	}
	// Order independence alone does not pin the tie-break: the REVERSE order is
	// equally deterministic, and a flip between builds re-keys every affected
	// finding exactly as an order-dependent pick does. So the winner is named:
	// the lower stable key takes the headline.
	if fwd.torrent.InfoHash != "aaa" {
		t.Errorf("equal-rank headline = %q, want %q (the lower stable key wins, so the pick survives a rebuild)",
			fwd.torrent.InfoHash, "aaa")
	}
	findingFor := func(pool []candidate) Finding {
		f := Finding{AniListID: 1}
		fillBest(&f, pool, groupSet(pool))
		return *finalize(&f, StatusBetter)
	}
	if !reflect.DeepEqual(findingFor(forward), findingFor(reversed)) {
		t.Error("findings built from opposite upstream orders must be identical (they seed the same dedupe key downstream)")
	}
}

// TestBetterCandidateTiesBothWaysOnIdenticalContent pins that the tie-break is a
// STRICT order: for two candidates the stable key cannot tell apart, neither
// outranks the other. The single-pass max in representative is order-independent
// only while that holds - a comparator answering "yes" in both directions makes
// the last of an indistinguishable run win, so a pool that carries one release
// twice (SeaDex admits up to 512 torrents per entry) would pick by position.
func TestBetterCandidateTiesBothWaysOnIdenticalContent(t *testing.T) {
	rel := release.Release{
		Group: "SubsPlease", Tracker: "Nyaa", Resolution: "1080p", Codec: "x265",
		Kind: release.KindEncode, Reason: "encode from name", TrackerType: tracker.Public,
	}
	torrent := seadex.Torrent{Tracker: "Nyaa", InfoHash: "aaaa", URL: "https://nyaa.si/view/1"}
	a := candidate{rel: rel, torrent: torrent}
	b := candidate{rel: rel, torrent: torrent}

	if betterCandidate(&a, &b) {
		t.Error("betterCandidate(a, b) = true for content-identical candidates, want false")
	}
	if betterCandidate(&b, &a) {
		t.Error("betterCandidate(b, a) = true for content-identical candidates, want false")
	}
}

func TestGroupSetNormalizesDedupesSorts(t *testing.T) {
	cands := []candidate{
		{rel: release.Release{Group: "SubsPlease"}},
		{rel: release.Release{Group: "subsplease"}},
		{rel: release.Release{Group: "Erai-raws"}},
	}
	got := groupSet(cands)
	want := []string{"erai-raws", "subsplease"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groupSet() = %v, want %v", got, want)
	}
}

func TestSourceURLsDedupesSortsAndPrefixesPrivateURL(t *testing.T) {
	cands := []candidate{
		{rel: release.Release{Tracker: "Nyaa"}, torrent: seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}},
		{rel: release.Release{Tracker: "AB"}, torrent: seadex.Torrent{Tracker: "AB", URL: "/torrents.php?id=1"}},
		{rel: release.Release{Tracker: "AnimeTosho"}, torrent: seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}},
	}
	want := []string{"https://animebytes.tv/torrents.php?id=1", "https://nyaa.si/view/1"}
	if got := sourceURLs(cands); !slices.Equal(got, want) {
		t.Errorf("sourceURLs() = %q, want %q (distinct, sorted, the AnimeBytes page made absolute)", got, want)
	}
}

// TestCompareLinksIgnoreTorrentOrderAndTrackerLabels pins that a finding's
// links are its bests' distinct page URLs in one order: two bests publishing
// the same page under different tracker labels are one source, and swapping
// SeaDex's torrent order changes nothing.
func TestCompareLinksIgnoreTorrentOrderAndTrackerLabels(t *testing.T) {
	const sharedURL = "https://nyaa.si/view/990"
	entry := seadex.Entry{AniListID: 990, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: sharedURL},
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "AnimeTosho", URL: sharedURL},
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/989"},
	}}
	m := match.Match{
		Item:   &library.Item{Title: "Equal URL", SeasonGroups: map[int][]string{1: {"erai-raws"}}},
		Arr:    library.ArrSonarr,
		Entry:  entry,
		Record: mapping.Record{SeasonTvdb: 1},
	}

	forward := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	slices.Reverse(entry.Torrents)
	m.Entry = entry
	reversed := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	want := []string{"https://nyaa.si/view/989", sharedURL}
	if len(forward) != 1 || !slices.Equal(forward[0].Links, want) {
		t.Errorf("forward findings = %+v, want one with links %q", forward, want)
	}
	if len(reversed) != 1 || !slices.Equal(reversed[0].Links, want) {
		t.Errorf("reversed findings = %+v, want one with links %q", reversed, want)
	}
}

func comparer(opts filter.Options) *Comparer {
	return New(Config{Filter: opts})
}

// abComparer is a comparer with the AnimeBytes tracker toggle enabled (the
// toggle rides Config, not filter.Options, which holds only content filters).
func abComparer() *Comparer {
	return New(Config{AnimeBytes: true})
}

func TestCompareAlignedProducesNoFinding(t *testing.T) {
	item := &library.Item{Title: "Frieren", Groups: []string{"subsplease"}, SeasonGroups: map[int][]string{1: {"subsplease"}}}
	entry := seadex.Entry{AniListID: 154587, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
		t.Errorf("aligned item must produce no finding, got %+v", got)
	}
}

// TestCompareDecoratedSeaDexLabelHeldAsBareGroupIsAligned pins that the daemon
// reads a held group as holding SeaDex's decorated best label: SeaDex lists
// "-ZR-" while the arr parses ZR from the same files, and the walker persists
// the arr's group normalized, so the item is aligned and no finding is emitted.
func TestCompareDecoratedSeaDexLabelHeldAsBareGroupIsAligned(t *testing.T) {
	held := release.NormalizeGroup("ZR")
	item := &library.Item{Title: "Blue Exorcist", Groups: []string{held}, SeasonGroups: map[int][]string{4: {held}}}
	entry := seadex.Entry{AniListID: 166240, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "-ZR-", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 4}}
	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
		t.Errorf("Compare(held ZR, SeaDex best -ZR-) = %+v, want no finding", got)
	}
}

func TestCompareBetterRelease(t *testing.T) {
	item := &library.Item{Title: "Frieren", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 154587, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Status != StatusBetter {
		t.Errorf("status = %q, want better_release", got[0].Status)
	}
	if got[0].RecommendedGroup != "SubsPlease" {
		t.Errorf("RecommendedGroup = %q, want SubsPlease", got[0].RecommendedGroup)
	}
}

// TestCompareUnverifiableEvidenceIsInfo pins the tri-state evidence model on the findings
// path: unknown group evidence (the release.NoGroup sentinel) on one side yields ONE
// informational `unverifiable` finding - never a silent aligned suppression, and never a
// warn-level better_release (the live 26-NOGRP-best-torrents class, SeaDex side unknown and
// library known). The finding carries the recommendation fields for the manual review, and
// its dedupe key is stable across cycles so the normal dedupe emits it once per identity.
func TestCompareUnverifiableEvidenceIsInfo(t *testing.T) {
	tests := []struct {
		name      string
		diskGroup string
		bestGroup string // "" classifies to the NoGroup sentinel
	}{
		{name: "unknown library evidence against a known best", diskGroup: "nogrp", bestGroup: "SubsPlease"},
		{name: "known library group against a NOGRP-only best", diskGroup: "erai-raws", bestGroup: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &library.Item{Title: "Unknown Evidence", Groups: []string{tt.diskGroup}, SeasonGroups: map[int][]string{1: {tt.diskGroup}}}
			entry := seadex.Entry{AniListID: 900, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: tt.bestGroup, Tracker: "Nyaa", URL: "https://nyaa.si/view/900"},
			}}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

			got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
			if len(got) != 1 {
				t.Fatalf("expected 1 unverifiable finding, got %d: %+v", len(got), got)
			}
			f := got[0]
			if f.Status != StatusUnverifiable {
				t.Errorf("status = %q, want unverifiable", f.Status)
			}
			if f.RecommendedGroups == nil || f.ReleaseURL == "" {
				t.Errorf("recommendation fields must be filled for the manual review, got %+v", f)
			}
			if f.CurrentGroup != tt.diskGroup {
				t.Errorf("CurrentGroup = %q, want the scoped on-disk group %q", f.CurrentGroup, tt.diskGroup)
			}

			// A second pass over the same state produces a byte-identical
			// finding, so its identity, the alert ledger's key, is stable.
			again := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
			if len(again) != 1 || !reflect.DeepEqual(again[0], f) {
				t.Errorf("finding not stable across cycles: %+v vs %+v", f, again[0])
			}
		})
	}
}

func TestCompareSeasonScopedFindingSeed(t *testing.T) {
	// A series whose seasons carry different groups: season 1 SubsPlease, season 2
	// Erai-raws, and item.Groups holds both. A SeaDex season-2 best for SubsPlease
	// must seed the finding from ONLY season 2's group (erai-raws), not the
	// whole-series set, in both CurrentGroup and the dedupe key.
	item := &library.Item{
		Title:        "Two Cour Show",
		Groups:       []string{"subsplease", "erai-raws"},
		SeasonGroups: map[int][]string{1: {"subsplease"}, 2: {"erai-raws"}},
	}
	entry := seadex.Entry{AniListID: 200, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/200"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 2}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].CurrentGroup != "erai-raws" {
		t.Errorf("CurrentGroup = %q, want season-scoped %q (not whole-series subsplease,erai-raws)", got[0].CurrentGroup, "erai-raws")
	}
	if !reflect.DeepEqual(got[0].CurrentGroups, []string{"erai-raws"}) {
		t.Errorf("CurrentGroups = %v, want the season-scoped [erai-raws] (this structured set enters the finding identity)", got[0].CurrentGroups)
	}
}

func TestCompareSeasonScopedRecommendationNotMaskedByOtherSeason(t *testing.T) {
	// Season 2 lacks a recommended group even though season 1 has one: a finding
	// for season 2 must still be produced (the whole-series group set must not
	// mask a later season that still needs the release).
	item := &library.Item{
		Title:        "Two Cour Show",
		Groups:       []string{"subsplease", "erai-raws"},
		SeasonGroups: map[int][]string{1: {"subsplease"}, 2: {"erai-raws"}},
	}
	entry := seadex.Entry{AniListID: 202, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/202"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 2}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("season 2 missing a recommended group must produce a finding even when another season has it, got %d", len(got))
	}
	if got[0].Status != StatusBetter {
		t.Errorf("status = %q, want %q", got[0].Status, StatusBetter)
	}
}

func TestCompareTheoreticalBestIsInfo(t *testing.T) {
	// A real season must be on disk: file presence is checked before the
	// recommendation-emptiness nudge, so a fileless item stays silent.
	item := &library.Item{Title: "X", Arr: library.ArrSonarr, Groups: []string{"whatever"}, SeasonGroups: map[int][]string{1: {"whatever"}}}
	entry := seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux"}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 || got[0].Status != StatusTheoretical {
		t.Fatalf("expected one theoretical_best/info finding, got %+v", got)
	}
}

func TestCompareSeasonNotOnDiskTheoreticalIsSilent(t *testing.T) {
	// File presence comes before the recommendation-emptiness check: a
	// theoretical-best-only entry whose mapped season is not on disk has
	// nothing the nudge could apply to, so the daemon stays quiet (the audit
	// records the same scope as no_file).
	item := &library.Item{Title: "Short", Groups: []string{"a"}, SeasonGroups: map[int][]string{1: {"a"}}}
	entry := seadex.Entry{AniListID: 404, TheoreticalBest: "a stated remux"}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 3}}
	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
		t.Errorf("a theoretical-only entry for a season with no file must be silent, got %+v", got)
	}
}

// TestCompareReportsEveryReportableMatch pins the batch contract of the
// Compare loop: every reportable match in the cycle's slice yields its own
// finding, in match order, with the skipped matches removed and nothing
// else dropped. A cycle feeds hundreds of matches through one call, so a
// loop that stops after the first finding (or reuses one item's identity)
// silences the rest with no error anywhere.
func TestCompareReportsEveryReportableMatch(t *testing.T) {
	diverged := func(alID int, title, url string) match.Match {
		return match.Match{
			Item: &library.Item{Title: title, Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}},
			Arr:  library.ArrSonarr,
			Entry: seadex.Entry{AniListID: alID, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: url},
			}},
			Record: mapping.Record{SeasonTvdb: 1},
		}
	}
	aligned := match.Match{
		Item: &library.Item{Title: "Aligned", Groups: []string{"subsplease"}, SeasonGroups: map[int][]string{1: {"subsplease"}}},
		Arr:  library.ArrSonarr,
		Entry: seadex.Entry{AniListID: 11, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/11"},
		}},
		Record: mapping.Record{SeasonTvdb: 1},
	}
	notInLibrary := match.Match{Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: 12}}

	batch := []match.Match{
		diverged(10, "First", "https://nyaa.si/view/10"),
		aligned,
		notInLibrary,
		diverged(13, "Second", "https://nyaa.si/view/13"),
	}

	got := Findings(comparer(filter.Options{}).Compare(batch))

	if len(got) != 2 {
		t.Fatalf("finding count = %d, want 2 (one per reportable match): %+v", len(got), got)
	}
	if got[0].AniListID != 10 || got[1].AniListID != 13 {
		t.Errorf("findings = al %d then al %d, want 10 then 13 in match order", got[0].AniListID, got[1].AniListID)
	}
	if got[0].Title != "First" || got[1].Title != "Second" {
		t.Errorf("titles = %q, %q, want First, Second", got[0].Title, got[1].Title)
	}
}

func TestCompareSkipsNotInLibrary(t *testing.T) {
	notInLib := match.Match{Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{IsBest: true, ReleaseGroup: "Y", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}}}}
	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{notInLib})); len(got) != 0 {
		t.Errorf("a not-in-library match must be skipped, got %+v", got)
	}
}

func TestCompareAnimeBytesRecommendationRequiresOptIn(t *testing.T) {
	item := &library.Item{Title: "Private Tracker Show", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 303, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "AB", URL: "/torrents.php?id=9&torrentid=10"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
		t.Fatalf("AnimeBytes off must make AB-only recommendations silent, got %+v", got)
	}

	got := Findings(abComparer().Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("AnimeBytes on should surface the AB recommendation, got %d", len(got))
	}
	if got[0].Status != StatusBetter {
		t.Errorf("status = %q, want better_release", got[0].Status)
	}
	if got[0].Tracker != "AB" {
		t.Errorf("Tracker = %q, want AB", got[0].Tracker)
	}
	if got[0].ReleaseURL != "https://animebytes.tv/torrents.php?id=9&torrentid=10" {
		t.Errorf("ReleaseURL = %q, want AnimeBytes absolute URL", got[0].ReleaseURL)
	}
	if len(got[0].Links) != 1 || got[0].Links[0] != got[0].ReleaseURL {
		t.Errorf("Links = %+v, want the same obtainable AB release URL", got[0].Links)
	}
}

func TestCompareMixedGroupSeasonIsInfoNudge(t *testing.T) {
	// A mapped season whose episodes span two groups: the daemon cannot attribute
	// one current group, so it emits a mixed_group_manual info nudge with the
	// recommended fields filled for the manual review.
	item := &library.Item{Title: "Mixed", Groups: []string{"a", "b"}, SeasonGroups: map[int][]string{1: {"a", "b"}}}
	entry := seadex.Entry{AniListID: 400, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/400"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d: %+v", len(got), got)
	}
	if got[0].Status != StatusMixedGroup {
		t.Errorf("status = %q, want mixed_group_manual", got[0].Status)
	}
	if got[0].RecommendedGroup != "SubsPlease" {
		t.Errorf("RecommendedGroup = %q, want SubsPlease (fillBest must run for the nudge)", got[0].RecommendedGroup)
	}
}

func TestCompareAlignedMixedGroupSeasonIsSilent(t *testing.T) {
	// Alignment wins over the mixed-group nudge: a season that spans two groups
	// but already carries a recommended one is aligned, so it must not nag as
	// mixed_group_manual (the audit reports the same row as have_best).
	item := &library.Item{Title: "Aligned Mixed", Groups: []string{"subsplease", "erai-raws"}, SeasonGroups: map[int][]string{1: {"subsplease", "erai-raws"}}}
	entry := seadex.Entry{AniListID: 405, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/405"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
		t.Errorf("an aligned multi-group season must produce no finding, got %+v", got)
	}
}

func TestCompareSeasonNotOnDiskIsSilent(t *testing.T) {
	// SeaDex maps the entry to season 3 but only season 1 is on disk: there is
	// nothing on disk a better release would replace, so the daemon stays quiet
	// (the audit report records this as no_file).
	item := &library.Item{Title: "Short", Groups: []string{"a"}, SeasonGroups: map[int][]string{1: {"a"}}}
	entry := seadex.Entry{AniListID: 401, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/401"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 3}}
	if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
		t.Errorf("a mapped season with no file must produce no finding, got %+v", got)
	}
}

func TestCompareIncompleteSeasonEntryIsInfo(t *testing.T) {
	// Season-scoped path (not whole-series): an incomplete SeaDex entry whose
	// recommendation the item lacks downgrades better_release to incomplete/info.
	item := &library.Item{Title: "Incomplete", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 402, Incomplete: true, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/402"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	if got[0].Status != StatusIncomplete {
		t.Errorf("status = %q, want incomplete", got[0].Status)
	}
}

func TestRecommendedSkipsNonBestAndContentFiltered(t *testing.T) {
	// A non-best torrent is never a recommendation, and a remux best is dropped
	// by the content filter when exclude_remux is on. With nothing surviving and
	// the entry neither incomplete nor theoretical-best, the daemon is silent (a
	// release the operator filtered out is absent, never a finding).
	item := &library.Item{Title: "Filtered", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 403, Notes: "BD remux", Torrents: []seadex.Torrent{
		{IsBest: false, ReleaseGroup: "AltGrp", Tracker: "Nyaa", URL: "https://nyaa.si/view/403"},
		{IsBest: true, ReleaseGroup: "RemuxGrp", Tracker: "Nyaa", URL: "https://nyaa.si/view/404"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
	got := Findings(comparer(filter.Options{ExcludeRemux: true}).Compare([]match.Match{m}))
	if len(got) != 0 {
		t.Errorf("non-best and remux-filtered releases must yield no finding, got %+v", got)
	}
}

func TestCompareMislabeledAnimeBytesURLRequiresOptIn(t *testing.T) {
	// The tracker label is untrusted upstream data: a torrent claiming "Nyaa" but carrying
	// an animebytes.tv URL - absolute, schemeless, or host:port - must be invisible while
	// the AnimeBytes toggle is off (the guard reads the RAW upstream URL), and surface only
	// when it is on AND the URL still yields a usable link. Absolute and schemeless both
	// publish the ANIMEBYTES URL, since trackerlink.Publish recovers the schemeless form's
	// canonical host rather than base-prefixing it under the wrong label. The host:port form
	// hides its host from the publisher, so it stays absent even with the toggle on.
	const absURL = "https://animebytes.tv/torrents.php?id=9&torrentid=10"
	for _, tc := range []struct {
		sneakyURL string
		wantOn    int
	}{
		{absURL, 1},
		{"animebytes.tv/torrents.php?id=9&torrentid=10", 1},
		{"animebytes.tv:443/torrents.php?id=9&torrentid=10", 0},
	} {
		t.Run(tc.sneakyURL, func(t *testing.T) {
			item := &library.Item{Title: "Mislabeled", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
			entry := seadex.Entry{AniListID: 500, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "Sneaky", Tracker: "Nyaa", URL: tc.sneakyURL},
			}}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

			if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
				t.Fatalf("AnimeBytes off must hide a mislabeled AB-URL recommendation, got %+v", got)
			}
			got := Findings(abComparer().Compare([]match.Match{m}))
			if len(got) != tc.wantOn {
				t.Fatalf("AnimeBytes on: got %d findings, want %d", len(got), tc.wantOn)
			}
			if tc.wantOn == 1 && got[0].ReleaseURL != absURL {
				t.Errorf("ReleaseURL = %q, want the AB URL %q", got[0].ReleaseURL, absURL)
			}
		})
	}
}

func TestCompareMislabeledAnimeBytesURLChangesLinkSet(t *testing.T) {
	// The obtainable-link set must classify links by the same toggle boundary
	// the candidate filter uses (URL-aware, label untrusted): a same-group
	// best on animebytes.tv mislabeled "Nyaa" is invisible with AnimeBytes
	// off, and enabling the toggle must CHANGE the finding's link set - the
	// component the finding identity folds in - so the newly obtainable source
	// re-surfaces instead of staying suppressed as already alerted.
	item := &library.Item{Title: "Mislabeled Key", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 501, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/501"},
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://animebytes.tv/torrents.php?id=9&torrentid=501"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

	off := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
	if len(off) != 1 {
		t.Fatalf("AnimeBytes off should still surface the public recommendation, got %d", len(off))
	}
	on := Findings(abComparer().Compare([]match.Match{m}))
	if len(on) != 1 {
		t.Fatalf("AnimeBytes on should surface the recommendation, got %d", len(on))
	}
	if reflect.DeepEqual(off[0].Links, on[0].Links) {
		t.Errorf("link set must change when the toggle surfaces a mislabeled AB link, got %+v both ways", on[0].Links)
	}
	if len(on[0].Links) != 2 {
		t.Errorf("Links with AnimeBytes on = %+v, want both the public and the mislabeled AB source", on[0].Links)
	}
}

func TestCompareUnknownTrackerRecommendationIsSilent(t *testing.T) {
	item := &library.Item{Title: "Unknown Tracker Show", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 600, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

	if got := Findings(abComparer().Compare([]match.Match{m})); len(got) != 0 {
		t.Errorf("an unknown-tracker recommendation is unobtainable and must be silent, got %+v", got)
	}
}

func TestSourceURLsSkipsEmptyURL(t *testing.T) {
	cands := []candidate{
		{rel: release.Release{Tracker: "Nyaa"}, torrent: seadex.Torrent{Tracker: "Nyaa"}},
		{rel: release.Release{Tracker: "Nyaa"}, torrent: seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/view/2"}},
	}
	if got, want := sourceURLs(cands), []string{"https://nyaa.si/view/2"}; !slices.Equal(got, want) {
		t.Errorf("sourceURLs() = %q, want only the URL-carrying link %q", got, want)
	}
}

// TestCompareFindingCarriesArrIdentity pins the match-side identity fields
// baseFinding projects: the arr the item lives in and its deep-link.
func TestCompareFindingCarriesArrIdentity(t *testing.T) {
	item := &library.Item{
		Title:        "Deep Linked",
		Arr:          library.ArrSonarr,
		ArrURL:       "https://sonarr.example/series/deep-linked",
		Groups:       []string{"erai-raws"},
		SeasonGroups: map[int][]string{1: {"erai-raws"}},
	}
	entry := seadex.Entry{AniListID: 961, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/961"},
	}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))

	if len(got) != 1 {
		t.Fatalf("finding count = %d, want 1: %+v", len(got), got)
	}
	if got[0].Arr != library.ArrSonarr {
		t.Errorf("Arr = %q, want %q (the alert groups by arr)", got[0].Arr, library.ArrSonarr)
	}
	if got[0].ArrURL != item.ArrURL {
		t.Errorf("ArrURL = %q, want the item's deep-link %q", got[0].ArrURL, item.ArrURL)
	}
}

func TestCompareFindingCarriesClassifiedReleaseFields(t *testing.T) {
	item := &library.Item{Title: "Payload", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	entry := seadex.Entry{AniListID: 700, Torrents: []seadex.Torrent{{
		IsBest:       true,
		ReleaseGroup: "SubsPlease",
		Tracker:      "Nyaa",
		URL:          "https://nyaa.si/view/700",
		InfoHash:     "deadbeef",
		DualAudio:    true,
		Files:        []seadex.File{{Name: "[SubsPlease] Payload - 01 [1080p][HEVC].mkv"}},
	}}}
	m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}

	got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))

	if len(got) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(got))
	}
	f := got[0]
	if f.Resolution != "1080p" {
		t.Errorf("Resolution = %q, want 1080p", f.Resolution)
	}
	if f.Codec != "x265" {
		t.Errorf("Codec = %q, want x265 (HEVC normalizes to x265)", f.Codec)
	}
	if f.Kind != string(release.KindEncode) {
		t.Errorf("Kind = %q, want %q", f.Kind, release.KindEncode)
	}
	if !f.DualAudio {
		t.Error("DualAudio must carry the SeaDex dual-audio flag onto the finding")
	}
	if f.InfoHash != "deadbeef" {
		t.Errorf("InfoHash = %q, want deadbeef", f.InfoHash)
	}
	if f.Reason == "" {
		t.Error("classification reason must be filled")
	}
}

// TestCompareBrokenBestRecommendedByDefault pins the DEFAULT the operator chose for
// filters.exclude_tags: nothing is filtered, so a SeaDex best tagged Broken IS recommended
// and DOES produce a `better release available` finding. The excluding behaviour is the
// operator's call and is pinned in TestCompareExcludedTagBestNotRecommended, which
// configures the exclusion explicitly.
func TestCompareBrokenBestRecommendedByDefault(t *testing.T) {
	newItem := func() *library.Item {
		return &library.Item{Title: "Warned", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	}

	t.Run("warned-only best produces a better_release finding", func(t *testing.T) {
		for _, tag := range []string{"Broken", "BROKEN", "Incomplete"} {
			entry := seadex.Entry{AniListID: 800, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/800", Tags: []string{"dual", tag}},
			}}
			m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
			got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
			if len(got) != 1 || got[0].Status != StatusBetter {
				t.Fatalf("tag %q: with no exclude_tags configured a warned best must surface as better_release, got %+v", tag, got)
			}
			if !reflect.DeepEqual(got[0].RecommendedGroups, []string{"subsplease"}) {
				t.Errorf("tag %q: RecommendedGroups = %v, want the warned release's [subsplease]", tag, got[0].RecommendedGroups)
			}
		}
	})

	t.Run("warned best beside an unwarned one recommends both", func(t *testing.T) {
		entry := seadex.Entry{AniListID: 802, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "BrokenGrp", Tracker: "Nyaa", URL: "https://nyaa.si/view/802", Tags: []string{"Broken"}},
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/803"},
		}}
		m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
		got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
		if len(got) != 1 {
			t.Fatalf("expected 1 finding, got %d", len(got))
		}
		if !reflect.DeepEqual(got[0].RecommendedGroups, []string{"brokengrp", "subsplease"}) {
			t.Errorf("RecommendedGroups = %v, want both bests (nothing is filtered by default)", got[0].RecommendedGroups)
		}
	})

	t.Run("a feed-only exclusion leaves findings alone", func(t *testing.T) {
		entry := seadex.Entry{AniListID: 804, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/804", Tags: []string{"Broken"}},
		}}
		m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
		feedOnly := New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{
			"broken": {tagfilter.SurfaceFeed},
		})})
		got := Findings(feedOnly.Compare([]match.Match{m}))
		if len(got) != 1 || got[0].Status != StatusBetter {
			t.Fatalf("broken:[feed] must not affect the findings surface, got %+v", got)
		}
	})
}

// TestCompareExcludedTagBestNotRecommended pins the findings surface under a
// CONFIGURED exclusion: with `broken: [findings]` (and `incomplete`) the
// pre-config behaviour returns exactly - an entry whose only best is excluded
// emits nothing (or its theoretical-best nudge, unchanged), and an excluded
// best beside a kept one recommends only the kept release. Matching stays exact
// and case-insensitive; a substring near-miss is not an exclusion.
func TestCompareExcludedTagBestNotRecommended(t *testing.T) {
	newItem := func() *library.Item {
		return &library.Item{Title: "Warned", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
	}
	excluding := New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{
		"broken":     {tagfilter.SurfaceFindings},
		"incomplete": {tagfilter.SurfaceFindings},
	})})

	t.Run("excluded-only best is silent", func(t *testing.T) {
		for _, tag := range []string{"Broken", "BROKEN", "Incomplete"} {
			entry := seadex.Entry{AniListID: 800, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/800", Tags: []string{"dual", tag}},
			}}
			m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
			if got := Findings(excluding.Compare([]match.Match{m})); len(got) != 0 {
				t.Errorf("tag %q: an excluded-only best must produce no finding, got %+v", tag, got)
			}
		}
	})

	t.Run("a substring near-miss is not excluded", func(t *testing.T) {
		entry := seadex.Entry{AniListID: 805, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/805", Tags: []string{"brokenish"}},
		}}
		m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
		if got := Findings(excluding.Compare([]match.Match{m})); len(got) != 1 {
			t.Fatalf("a tag merely containing an excluded tag must not trip the gate, got %+v", got)
		}
	})

	t.Run("excluded-only best keeps theoretical fallback", func(t *testing.T) {
		entry := seadex.Entry{AniListID: 801, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/801", Tags: []string{"Broken"}},
		}}
		m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
		got := Findings(excluding.Compare([]match.Match{m}))
		if len(got) != 1 || got[0].Status != StatusTheoretical {
			t.Fatalf("expected the theoretical_best/info nudge with every best excluded, got %+v", got)
		}
	})

	t.Run("kept best beside an excluded one is recommended alone", func(t *testing.T) {
		entry := seadex.Entry{AniListID: 802, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "BrokenGrp", Tracker: "Nyaa", URL: "https://nyaa.si/view/802", Tags: []string{"Broken"}},
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/803"},
		}}
		m := match.Match{Item: newItem(), Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
		got := Findings(excluding.Compare([]match.Match{m}))
		if len(got) != 1 {
			t.Fatalf("expected 1 finding, got %d", len(got))
		}
		if !reflect.DeepEqual(got[0].RecommendedGroups, []string{"subsplease"}) {
			t.Errorf("RecommendedGroups = %v, want only the kept [subsplease]", got[0].RecommendedGroups)
		}
		if len(got[0].Links) != 1 || got[0].Links[0] != "https://nyaa.si/view/803" {
			t.Errorf("Links = %+v, want only the kept release's link", got[0].Links)
		}
	})

	t.Run("warned group already on disk is not aligned", func(t *testing.T) {
		// The library holds the warned best's own group: with the warned best
		// excluded there is no recommendation at all, so the daemon stays
		// silent (report-by-exception) rather than reading the item aligned.
		item := &library.Item{Title: "HasWarned", Groups: []string{"brokengrp"}, SeasonGroups: map[int][]string{1: {"brokengrp"}}}
		entry := seadex.Entry{AniListID: 804, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "BrokenGrp", Tracker: "Nyaa", URL: "https://nyaa.si/view/804", Tags: []string{"Broken"}},
		}}
		m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
		if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
			t.Errorf("an entry with only a warned best must stay silent, got %+v", got)
		}
	})
}

// TestCompareOfferedKindEmitsNothing pins the findings path: a unit inside
// Sonarr's season-0 bucket is offered in the feed and never compared, because
// nothing establishes which file in that bucket is this entry's own. Code Geass
// is the measured case, where the bucket holds a different work entirely.
//
// A single-group bucket must be silent too, since it escapes every multi-group
// guard. This fails if the class is implemented as an information cap, a new
// status or an Approx flag.
func TestCompareOfferedKindEmitsNothing(t *testing.T) {
	best := []seadex.Torrent{{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/950"}}
	tests := []struct {
		name     string
		seasons  map[int][]string
		torrents []seadex.Torrent
		record   mapping.Record
	}{
		{
			name:     "populated single-group bucket, the Code Geass shape",
			seasons:  map[int][]string{0: {"erai-raws"}, 1: {"subsplease"}},
			torrents: best,
			record:   mapping.Record{SeasonKind: mapping.SeasonPresent},
		},
		{
			name:     "populated multi-group bucket",
			seasons:  map[int][]string{0: {"erai-raws", "commie"}},
			torrents: best,
			record:   mapping.Record{SeasonKind: mapping.SeasonPresent},
		},
		{
			// The reachable shape of the kind gate compare.go documents: this
			// entry linearizes to OutcomeNoBest, and 11 live rows are in that
			// state.
			name:     "no isBest torrent at all",
			seasons:  map[int][]string{0: {"erai-raws"}},
			torrents: []seadex.Torrent{{ReleaseGroup: "Commie", Tracker: "Nyaa", URL: "https://nyaa.si/view/951"}},
			record:   mapping.Record{SeasonKind: mapping.SeasonPresent},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &library.Item{Title: "Offered", Arr: library.ArrSonarr, SeasonGroups: tt.seasons}
			entry := seadex.Entry{AniListID: 950, TheoreticalBest: "SubsPlease", Torrents: tt.torrents}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: tt.record}
			if got := Findings(comparer(filter.Options{}).Compare([]match.Match{m})); len(got) != 0 {
				t.Errorf("findings = %+v, want none (an unattributable unit is offered, never compared)", got)
			}
		})
	}
}

// TestCompareComparableClassesAreUntouched is the other side of the rule: it
// removes a claim from one class, not from the app. A Radarr movie and a
// positive-season series still emit better_release when they diverge, and the
// specials-typed entry whose season is ABSENT is compared against the real
// seasons it spans (LoGH's shape), with exclude_specials still silencing it.
func TestCompareComparableClassesAreUntouched(t *testing.T) {
	entry := seadex.Entry{AniListID: 951, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/951"},
	}}
	tests := []struct {
		name      string
		arr       string
		item      library.Item
		record    mapping.Record
		wantScope string
	}{
		{
			name:      "radarr movie",
			arr:       library.ArrRadarr,
			item:      library.Item{Title: "Mugen Train", Arr: library.ArrRadarr, Groups: []string{"erai-raws"}, HasFile: true},
			record:    mapping.Record{SeasonKind: mapping.SeasonPresent},
			wantScope: "movie",
		},
		{
			name:      "positive-season series",
			arr:       library.ArrSonarr,
			item:      library.Item{Title: "Frieren", Arr: library.ArrSonarr, SeasonGroups: map[int][]string{1: {"erai-raws"}}},
			record:    mapping.Record{SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			wantScope: "season",
		},
		{
			name:      "absent-season special compares against the real seasons",
			arr:       library.ArrSonarr,
			item:      library.Item{Title: "LoGH", Arr: library.ArrSonarr, SeasonGroups: map[int][]string{0: {"legion"}, 1: {"erai-raws"}}},
			record:    mapping.Record{SeasonKind: mapping.SeasonAbsent},
			wantScope: "series",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := match.Match{Item: &tt.item, Arr: tt.arr, Entry: entry, Record: tt.record}
			got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
			if len(got) != 1 {
				t.Fatalf("finding count = %d, want 1 (a comparable class still reports): %+v", len(got), got)
			}
			if got[0].Status != StatusBetter {
				t.Errorf("status = %q, want %q", got[0].Status, StatusBetter)
			}
			if got[0].Scope != tt.wantScope {
				t.Errorf("Scope = %q, want %q", got[0].Scope, tt.wantScope)
			}
		})
	}
}

// TestCompareFindingCarriesScopeAndApprox pins the two alert attributes that
// say WHAT unit was compared and how exactly: Scope (the shared decision's
// kind) and Approx (a coarse aggregate). The offered kind has no case here
// because it emits no finding at all (TestCompareOfferedKindEmitsNothing). Season
// alone cannot carry either, since a movie and a whole-series aggregate both
// report season 0, so if baseFinding stops projecting them the alert claims an
// exact per-unit attribution for an aggregate and loses the scope label, with
// every other assertion in the package still green.
func TestCompareFindingCarriesScopeAndApprox(t *testing.T) {
	best := seadex.Entry{AniListID: 960, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/960"},
	}}
	tests := []struct {
		seasons    map[int][]string
		record     mapping.Record
		name       string
		arr        string
		wantScope  string
		wantApprox bool
	}{
		{
			name:      "mapped season is an exact season scope",
			arr:       library.ArrSonarr,
			seasons:   map[int][]string{1: {"erai-raws"}},
			record:    mapping.Record{SeasonTvdb: 1},
			wantScope: "season",
		},
		{
			name:       "whole-series aggregate spanning two seasons is approximate",
			arr:        library.ArrSonarr,
			seasons:    map[int][]string{1: {"erai-raws"}, 2: {"erai-raws"}},
			record:     mapping.Record{},
			wantScope:  "series",
			wantApprox: true,
		},
		{
			name:      "movie is an exact movie scope",
			arr:       library.ArrRadarr,
			record:    mapping.Record{SeasonKind: mapping.SeasonPresent},
			wantScope: "movie",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &library.Item{Title: "Scoped", Arr: tt.arr, SeasonGroups: tt.seasons, Groups: []string{"erai-raws"}, HasFile: true}
			m := match.Match{Item: item, Arr: tt.arr, Entry: best, Record: tt.record}
			got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
			if len(got) != 1 {
				t.Fatalf("finding count = %d, want 1: %+v", len(got), got)
			}
			if got[0].Scope != tt.wantScope {
				t.Errorf("Scope = %q, want %q (the alert cannot say what unit was compared without it)", got[0].Scope, tt.wantScope)
			}
			if got[0].Approx != tt.wantApprox {
				t.Errorf("Approx = %v, want %v (an aggregate reported as exact misattributes the current group)", got[0].Approx, tt.wantApprox)
			}
		})
	}
}

func TestCompareFindingSeasonField(t *testing.T) {
	entry := seadex.Entry{AniListID: 210, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/210"},
	}}

	t.Run("season-scoped finding carries the mapped TVDB season", func(t *testing.T) {
		item := &library.Item{Title: "Seasoned", Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{2: {"erai-raws"}}}
		m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: 2}}
		got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
		if len(got) != 1 {
			t.Fatalf("expected 1 finding, got %d", len(got))
		}
		if got[0].Season != 2 {
			t.Errorf("Season = %d, want the mapped TVDB season 2", got[0].Season)
		}
	})

	t.Run("negative mapped season clamps to 0", func(t *testing.T) {
		item := &library.Item{Title: "Negative Season", Arr: library.ArrSonarr, Groups: []string{"erai-raws"}, SeasonGroups: map[int][]string{1: {"erai-raws"}}}
		m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: entry, Record: mapping.Record{SeasonTvdb: -1}}
		got := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
		if len(got) != 1 {
			t.Fatalf("expected 1 whole-series finding, got %d", len(got))
		}
		if got[0].Season != 0 {
			t.Errorf("Season = %d, want 0 (a negative season.tvdb must clamp, not leak into the slog field)", got[0].Season)
		}
	})
}

// orderedSeries is a series Sonarr numbers in Book order holding erai-raws
// on its season 2, each episode carrying TVDB episode id ids[i], 0 before
// Sonarr refreshes it.
func orderedSeries(ids ...int) *library.Item {
	tvdb := map[int]int{}
	listed := map[int]library.ListedEpisode{}
	for i, id := range ids {
		tvdb[i+1] = id
		listed[i+1] = library.ListedEpisode{Group: "erai-raws", HasFile: true}
	}
	return &library.Item{
		Arr: library.ArrSonarr, Title: "Monogatari", Groups: []string{"erai-raws"}, HasFile: true,
		SeasonGroups: map[int][]string{2: {"erai-raws"}}, Listed: map[int]map[int]library.ListedEpisode{2: listed},
		EpisodeTVDB: map[int]map[int]int{2: tvdb}, Order: &library.Order{Type: "alternate", Name: "Book Order"},
	}
}

// TestCompareNonAiredOrderSeries pins the order rule on the findings path: a
// copy whose placements translate is compared on its translated scope, and
// one that does not is not judged, with no finding, as not placed.
func TestCompareNonAiredOrderSeries(t *testing.T) {
	best := seadex.Torrent{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}
	placements := []mapping.Placement{{Season: 2, Episode: 1, TVDBID: 11}, {Season: 2, Episode: 2, TVDBID: 12}}
	copyOf := func(item *library.Item) match.Match {
		return match.Match{
			Item: item, Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: 5081, Torrents: []seadex.Torrent{best}},
			Record: mapping.Record{SeasonTvdb: 2, SeasonKind: mapping.SeasonPresent}, Placements: placements,
		}
	}
	t.Run("translated", func(t *testing.T) {
		got := Findings(comparer(filter.Options{}).Compare([]match.Match{copyOf(orderedSeries(11, 12))}))
		if len(got) != 1 || got[0].Status != StatusBetter || got[0].Season != 2 || got[0].Scope != "season" {
			t.Errorf("Compare(translated) = %+v, want one better_release on season 2", got)
		}
	})
	t.Run("not placed", func(t *testing.T) {
		out := comparer(filter.Options{}).Compare([]match.Match{copyOf(orderedSeries(0, 0))})
		if len(out) != 1 || out[0].Finding != nil || out[0].NoAction != noneNotJudged || out[0].NotJudged != notJudgedNotPlaced {
			t.Errorf("Compare(not placed) = %+v, want no finding, not judged as not placed", out)
		}
	})
	t.Run("what SeaDex recommends for a copy not placed", func(t *testing.T) {
		m := copyOf(orderedSeries(0, 0))
		remux := best
		remux.ReleaseGroup, remux.URL = "RemuxGrp", "https://nyaa.si/view/2"
		remux.Files = []seadex.File{{Name: "Monogatari - S02E01 (BD Remux 1080p).mkv", Length: 1 << 30}}
		other := best
		other.ReleaseGroup, other.URL = "Other", "https://nyaa.si/view/4"
		best.Files = []seadex.File{{Name: "Monogatari - S02E01 (WEB 720p).mkv", Length: 1 << 30}}
		other.Files = []seadex.File{{Name: "Monogatari - S02E01 (WEB 1080p).mkv", Length: 1 << 30}}
		for name, tc := range map[string]struct {
			torrents []seadex.Torrent
			want     []string
		}{
			"the bests the filters keep, the highest resolution first": {[]seadex.Torrent{remux, best, other}, []string{"Other", "SubsPlease"}},
			"nothing the filters keep":                                 {[]seadex.Torrent{remux}, nil},
			"nothing SeaDex calls best":                                {[]seadex.Torrent{{ReleaseGroup: "Alt", Tracker: "Nyaa", URL: "https://nyaa.si/view/3"}}, nil},
		} {
			m.Entry.Torrents = tc.torrents
			var got []string
			for _, f := range comparer(filter.Options{ExcludeRemux: true}).Compare([]match.Match{m})[0].Unplaced {
				got = append(got, f.RecommendedGroup)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s: %q, want %q", name, got, tc.want)
			}
		}
	})
	t.Run("nothing downloaded", func(t *testing.T) {
		item := orderedSeries(0, 0)
		item.HasFile, item.Groups, item.SeasonGroups = false, nil, nil
		item.Listed = map[int]map[int]library.ListedEpisode{2: {1: {}, 2: {}}}
		out := comparer(filter.Options{}).Compare([]match.Match{copyOf(item)})[0]
		if out.NotJudged != notJudgedNoFile || out.Unplaced != nil {
			t.Errorf("Compare(no file) = %+v, want not judged for want of a file, and nothing told", out)
		}
		item.Listed = nil
		if out := comparer(filter.Options{}).Compare([]match.Match{copyOf(item)})[0]; out.NotJudged != notJudgedNotPlaced {
			t.Errorf("Compare(a list that names a file Sonarr did not send) = %+v, want it not placed, never without a file", out)
		}
	})
}

// TestCompareAniListExcludedEntryEmitsNothing pins the AniList guard on the
// findings path: a diverged season on a series whose Sonarr AniList ids exclude the
// entry's yields no finding and one Debug record naming the entry's id, the
// series and its ids, while a member entry keeps its better_release and logs
// nothing.
func TestCompareAniListExcludedEntryEmitsNothing(t *testing.T) {
	const msg = "comparison withheld: Sonarr's AniList ids exclude this entry"
	best := seadex.Torrent{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}
	item := &library.Item{
		Arr: library.ArrSonarr, Title: "Code Geass", Groups: []string{"erai-raws"}, HasFile: true,
		SeasonGroups: map[int][]string{2: {"erai-raws"}}, AniListIDs: []int{1575, 2904},
	}
	compareFor := func(aniListID int) ([]Finding, *capture.Recorder) {
		log, rec := capture.New()
		m := match.Match{Item: item, Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: aniListID, Torrents: []seadex.Torrent{best}}, Record: mapping.Record{SeasonTvdb: 2}}
		return Findings(New(Config{Logger: log}).Compare([]match.Match{m})), rec
	}

	got, rec := compareFor(20)
	if len(got) != 0 {
		t.Errorf("Compare(non-member) = %+v, want no finding", got)
	}
	if n := rec.CountLevel(slog.LevelDebug, msg); n != 1 {
		t.Fatalf("Debug records %q = %d, want 1", msg, n)
	}
	for key, want := range map[capture.AttrName]string{"anilist_id": "20", "series": "Code Geass", "series_anilist_ids": "[1575 2904]"} {
		if v, _ := rec.AttrValueExact(msg, key); v != want {
			t.Errorf("%s = %q, want %q", key, v, want)
		}
	}

	got, rec = compareFor(2904)
	if len(got) != 1 || got[0].Status != StatusBetter {
		t.Errorf("Compare(member) = %+v, want one better_release", got)
	}
	if n := rec.CountExact(msg); n != 0 {
		t.Errorf("member logged %d withheld records, want 0", n)
	}
}
