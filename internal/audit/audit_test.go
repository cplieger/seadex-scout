package audit

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// TestVerdictFor pins the rendering of the shared decision core's group-ladder
// standing in the report's verdict vocabulary: 1:1 except the unverified standing,
// which the report splits by origin into unverified and unattributed.
func TestVerdictFor(t *testing.T) {
	tests := []struct {
		name          string
		decision      align.Decision
		groupsUnknown bool
		want          Verdict
	}{
		{name: "no file", decision: align.Decision{Standing: align.StandingNoFile}, want: VerdictNoFile},
		{name: "best", decision: align.Decision{Standing: align.StandingBest}, want: VerdictBest},
		{name: "alt", decision: align.Decision{Standing: align.StandingAlt}, want: verdictAlt},
		{name: "unlisted", decision: align.Decision{Standing: align.StandingUnlisted}, want: VerdictUnlisted},
		{name: "older revision", decision: align.Decision{Standing: align.StandingBestSuperseded}, want: VerdictOlderRevision},
		// The three origins of an unverified standing the report keeps as
		// unverified: a NOGRP side on a compared scope, a placeholder whose files
		// could not be read, and an offered unit whose files could not be read
		// (byte-identical to the offered case below on the decision alone).
		{name: "unverified nogrp side", decision: align.Decision{Standing: align.StandingUnverified, Kind: align.ScopeSeason}, want: VerdictUnverified},
		{name: "unverified failed placeholder", decision: align.Decision{Standing: align.StandingUnverified, Kind: align.ScopeSeason}, groupsUnknown: true, want: VerdictUnverified},
		{name: "unverified offered placeholder", decision: align.Decision{Standing: align.StandingUnverified, Kind: align.ScopeOffered}, groupsUnknown: true, want: VerdictUnverified},
		// The one origin that is a different verdict: an offered unit whose bucket
		// was read, which the app never compares.
		{name: "unattributed offered comparable", decision: align.Decision{Standing: align.StandingUnverified, Kind: align.ScopeOffered}, want: VerdictUnattributed},
		// A withheld comparison is its own verdict whatever the zero Standing
		// beside it reads.
		{name: "withheld for AniList", decision: align.Decision{Outcome: align.OutcomeWithheld, Withheld: align.WithheldAniList, Kind: align.ScopeSeason}, want: verdictWithheld},
		// A copy its series' order does not place is unattributed, the
		// unverified standing beside it notwithstanding.
		{name: "not placed in the series' order", decision: align.Decision{Outcome: align.OutcomeNotPlaced, Standing: align.StandingUnverified, Kind: align.ScopeEpisodes}, want: VerdictUnattributed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := verdictFor(&tt.decision, tt.groupsUnknown); got != tt.want {
				t.Errorf("verdictFor(%+v, %v) = %q, want %q", tt.decision, tt.groupsUnknown, got, tt.want)
			}
		})
	}
}

// oneVerdict is a's verdict for matches, which must hold one in-library copy.
func oneVerdict(t *testing.T, a *Auditor, matches ...match.Match) CopyVerdict {
	t.Helper()
	vs := a.Verdicts(matches, nil, nil)
	if len(vs) != 1 {
		t.Fatalf("Verdicts = %+v, want exactly one", vs)
	}
	return vs[0]
}

// notOnSeaDex is the titles of the not_on_seadex verdicts among vs.
func notOnSeaDex(vs []CopyVerdict) map[string]bool {
	got := map[string]bool{}
	for _, v := range vs {
		if v.Verdict == VerdictNotOnSeaDex {
			got[v.Item.Title] = true
		}
	}
	return got
}

// matchedVerdict is the verdict among vs of the match on SeaDex entry alID.
func matchedVerdict(t *testing.T, vs []CopyVerdict, alID int) CopyVerdict {
	t.Helper()
	for _, v := range vs {
		if v.Match != nil && v.Match.Entry.AniListID == alID {
			return v
		}
	}
	t.Fatalf("Verdicts = %+v, want one for AniList %d", vs, alID)
	return CopyVerdict{}
}

func TestAuditNotOnSeaDex(t *testing.T) {
	a := New(Config{})

	snap := &library.Snapshot{Items: []library.Item{
		{Arr: library.ArrSonarr, ArrID: 1, Title: "Covered", TvdbID: 100, SeasonGroups: map[int][]string{1: {"x"}}, Groups: []string{"x"}, HasFile: true},
		{Arr: library.ArrSonarr, ArrID: 2, Title: "UncoveredCatalogued", TvdbID: 200, Groups: []string{"y"}, HasFile: true},
		{Arr: library.ArrSonarr, ArrID: 3, Title: "UncoveredUncatalogued", TvdbID: 300, Groups: []string{"z"}, HasFile: true},
		{Arr: library.ArrRadarr, ArrID: 4, Title: "UncoveredMovie", TmdbID: 400, HasFile: true},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{AniListID: 1, TvdbID: 100},
		{AniListID: 2, TvdbID: 200},
		{AniListID: 4, TmdbMovies: []int{400}},
	}})
	matches := []match.Match{{
		Item:   &snap.Items[0],
		Arr:    library.ArrSonarr,
		Source: match.SourceID,
		Entry:  seadex.Entry{AniListID: 1},
		Record: mapping.Record{TvdbID: 100, SeasonTvdb: 1},
	}}

	got := notOnSeaDex(a.Verdicts(matches, snap, idx))

	if !got["UncoveredCatalogued"] {
		t.Error("expected the uncovered catalogued series in not_on_seadex")
	}
	if !got["UncoveredMovie"] {
		t.Error("expected the uncovered catalogued movie in not_on_seadex")
	}
	if got["UncoveredUncatalogued"] {
		t.Error("an uncovered item absent from the mapping must not be listed")
	}
	if got["Covered"] {
		t.Error("a covered item must not be listed as not_on_seadex")
	}
	if len(got) != 2 {
		t.Errorf("not_on_seadex = %v, want 2 items", got)
	}
}

// TestVerdictGroupsDoNotAliasTheSnapshot pins that a verdict's Groups is its
// own: an aliased slice would hand the publish a window into state a
// concurrent pass owns. Mutating the groups must leave the snapshot untouched
// on both arms (a matched season-scoped copy and a not_on_seadex item).
func TestVerdictGroupsDoNotAliasTheSnapshot(t *testing.T) {
	snap := &library.Snapshot{Items: []library.Item{
		{
			Arr: library.ArrSonarr, ArrID: 1, Title: "Matched", TvdbID: 100,
			SeasonGroups: map[int][]string{1: {"sev"}}, Groups: []string{"sev"}, HasFile: true,
		},
		{
			Arr: library.ArrSonarr, ArrID: 2, Title: "Uncovered", TvdbID: 200,
			SeasonGroups: map[int][]string{1: {"grp"}}, Groups: []string{"grp"}, HasFile: true,
		},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{AniListID: 1, TvdbID: 100},
		{AniListID: 2, TvdbID: 200},
	}})
	matches := []match.Match{{
		Item:   &snap.Items[0],
		Arr:    library.ArrSonarr,
		Source: match.SourceID,
		Entry:  seadex.Entry{AniListID: 1},
		Record: mapping.Record{TvdbID: 100, SeasonTvdb: 1},
	}}

	vs := New(Config{}).Verdicts(matches, snap, idx)

	if len(vs) != 2 {
		t.Fatalf("verdicts = %d, want 2 (the matched copy plus the not_on_seadex item)", len(vs))
	}
	for _, v := range vs {
		if len(v.Groups) == 0 {
			t.Fatalf("verdict for %q carries no groups", v.Item.Title)
		}
		v.Groups[0] = "MUTATED"
	}
	if got := snap.Items[0].SeasonGroups[1][0]; got != "sev" {
		t.Errorf("matched verdict aliased the snapshot's season groups: %q, want %q", got, "sev")
	}
	if got := snap.Items[1].Groups[0]; got != "grp" {
		t.Errorf("not_on_seadex verdict aliased the snapshot item's groups: %q, want %q", got, "grp")
	}
	if got := snap.Items[1].SeasonGroups[1][0]; got != "grp" {
		t.Errorf("not_on_seadex verdict aliased the snapshot's season groups: %q, want %q", got, "grp")
	}
}

// TestAuditNotOnSeaDexHonorsExcludeSpecials pins the exclude_specials symmetry:
// with the filter on, a specials-only library item (its only mapping record
// lands on season 0) must not surface as not_on_seadex, matching the matcher,
// which drops that copy, while a mixed series (a sibling record on a regular
// season of the same TVDB id) stays catalogued and is still listed.
func TestAuditNotOnSeaDexHonorsExcludeSpecials(t *testing.T) {
	snap := &library.Snapshot{Items: []library.Item{
		{Arr: library.ArrSonarr, ArrID: 1, Title: "SpecialsOnly", TvdbID: 500, Groups: []string{"g"}, HasFile: true},
		{Arr: library.ArrSonarr, ArrID: 2, Title: "MixedSeries", TvdbID: 600, Groups: []string{"g"}, HasFile: true},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{SeasonKind: mapping.SeasonPresent, AniListID: 1, TvdbID: 500},
		{SeasonKind: mapping.SeasonPresent, AniListID: 2, TvdbID: 600},
		{AniListID: 3, TvdbID: 600},
	}})

	rowsFor := func(exclude bool) map[string]bool {
		return notOnSeaDex(New(Config{ExcludeSpecials: exclude}).Verdicts(nil, snap, idx))
	}

	on := rowsFor(true)
	if on["SpecialsOnly"] {
		t.Error("exclude_specials on: a specials-only item must not surface as not_on_seadex")
	}
	if !on["MixedSeries"] {
		t.Error("exclude_specials on: a mixed series must stay catalogued via its TV record")
	}
	off := rowsFor(false)
	if !off["SpecialsOnly"] {
		t.Error("exclude_specials off: the specials-only item must be listed")
	}
}

// TestAuditUntaggedGroupEvidence pins the tri-state evidence model end to end
// through the audit: a group-less on-disk release against a group-less SeaDex best
// is a match and reads have_best, while the NoGroup sentinel on ONE side alone (a
// NOGRP-only library item against a known best, or a known library group against a
// NOGRP-only best torrent) is unknown evidence and reads unverified instead of
// have_unlisted.
func TestAuditUntaggedGroupEvidence(t *testing.T) {
	a := New(Config{})
	tests := []struct {
		name      string
		diskGroup string
		bestGroup string // "" classifies to the NoGroup sentinel
		want      Verdict
	}{
		{name: "sentinel on both sides is a match", diskGroup: "nogrp", bestGroup: "", want: VerdictBest},
		{name: "NOGRP-only library item against a known best", diskGroup: "nogrp", bestGroup: "SEV", want: VerdictUnverified},
		{name: "known library group against a NOGRP-only best", diskGroup: "sev", bestGroup: "", want: VerdictUnverified},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := &library.Snapshot{Items: []library.Item{{
				Arr: library.ArrSonarr, ArrID: 9, Title: "Groupless", TvdbID: 900,
				SeasonGroups: map[int][]string{1: {tt.diskGroup}}, Groups: []string{tt.diskGroup}, HasFile: true,
			}}}
			idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{{AniListID: 9, TvdbID: 900}}})
			matches := []match.Match{{
				Item:   &snap.Items[0],
				Arr:    library.ArrSonarr,
				Source: match.SourceID,
				Entry:  seadex.Entry{AniListID: 9, Torrents: []seadex.Torrent{{Tracker: "Nyaa", ReleaseGroup: tt.bestGroup, IsBest: true, URL: "https://nyaa.si/view/9"}}},
				Record: mapping.Record{TvdbID: 900, SeasonTvdb: 1},
			}}

			row := matchedVerdict(t, a.Verdicts(matches, snap, idx), 9)
			if row.Verdict != tt.want {
				t.Errorf("verdict = %q, want %q", row.Verdict, tt.want)
			}
			if row.Qualifier != "" {
				t.Errorf("qualifier = %q, want none", row.Qualifier)
			}
		})
	}
}

// TestAuditRoutesWholeSeriesAndSkips exercises Verdicts' loop end to end: a
// seasonless non-special Sonarr match routes through the whole-series verdict,
// a match not in the library is skipped, and a nil snapshot/index adds no
// not_on_seadex verdicts.
func TestAuditRoutesWholeSeriesAndSkips(t *testing.T) {
	a := New(Config{})
	inLib := library.Item{
		Arr: library.ArrSonarr, ArrID: 1, Title: "Absolute Run", TvdbID: 100,
		SeasonGroups: map[int][]string{1: {"a&c"}, 2: {"zzz"}},
		Groups:       []string{"a&c", "zzz"}, HasFile: true,
	}
	matches := []match.Match{
		{ // seasonless non-special: routed through the whole-series verdict
			Item: &inLib, Arr: library.ArrSonarr, Source: match.SourceID,
			Entry:  seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{{Tracker: "Nyaa", ReleaseGroup: "A&C", IsBest: true, URL: "https://nyaa.si/view/1"}}},
			Record: mapping.Record{TvdbID: 100},
		},
		{ // not in the library: skipped entirely
			Arr: library.ArrSonarr, Entry: seadex.Entry{AniListID: 2}, Record: mapping.Record{},
		},
	}

	row := oneVerdict(t, a, matches...)
	if row.Verdict != VerdictUnlisted {
		t.Errorf("whole-series verdict = %q, want have_unlisted (season 2 carries an unlisted group)", row.Verdict)
	}
	if row.Scope != align.ScopeWholeSeries {
		t.Errorf("scope = %v, want %v", row.Scope, align.ScopeWholeSeries)
	}
}

// TestAuditMislabeledAnimeBytesURLIsNotAnnounceable proves the URL-aware AB
// guard on the qualifier: a best whose untrusted tracker label says "Nyaa" but
// whose URL carries animebytes.tv host evidence (absolute, schemeless or
// host:port) is not announceable while the AnimeBytes toggle is off, so a copy
// not holding it keeps the entry's theoretical note. With the toggle on, the
// absolute AB link is announceable and the note goes.
func TestAuditMislabeledAnimeBytesURLIsNotAnnounceable(t *testing.T) {
	verdictFor := func(t *testing.T, url string, animeBytes bool) CopyVerdict {
		t.Helper()
		return oneVerdict(t, New(Config{AnimeBytes: animeBytes}), match.Match{
			Item: &library.Item{
				Arr: library.ArrSonarr, ArrID: 11, Title: "Mislabeled", TvdbID: 1100,
				SeasonGroups: map[int][]string{1: {"other"}}, Groups: []string{"other"}, HasFile: true,
			},
			Arr:    library.ArrSonarr,
			Source: match.SourceID,
			Entry: seadex.Entry{AniListID: 11, TheoreticalBest: "remux", Torrents: []seadex.Torrent{
				{Tracker: "Nyaa", URL: url, ReleaseGroup: "Sneaky", IsBest: true},
			}},
			Record: mapping.Record{TvdbID: 1100, SeasonTvdb: 1},
		})
	}
	for _, url := range []string{
		"https://animebytes.tv/torrents.php?id=9&torrentid=10",
		"animebytes.tv/torrents.php?id=9&torrentid=10",
		"animebytes.tv:443/torrents.php?id=9&torrentid=10",
	} {
		t.Run(url, func(t *testing.T) {
			if v := verdictFor(t, url, false); v.Verdict != VerdictUnlisted || v.Qualifier != QualifierTheoretical {
				t.Errorf("AB off: verdict/qualifier = %q/%q, want %q/%q (nothing announceable)", v.Verdict, v.Qualifier, VerdictUnlisted, QualifierTheoretical)
			}
		})
	}
	t.Run("AB on announces the absolute link", func(t *testing.T) {
		if v := verdictFor(t, "https://animebytes.tv/torrents.php?id=9&torrentid=10", true); v.Qualifier != "" {
			t.Errorf("AB on: qualifier = %q, want none (the best can be announced)", v.Qualifier)
		}
	})
}

// TestAuditMalformedPublicURLIsNotAnnounceable pins the fail-closed
// obtainability gate on the qualifier: a public-labeled best with a MALFORMED
// URL, beside a definite AB best with the toggle off, leaves nothing
// announceable, so the copy keeps the entry's theoretical note; the same best
// with a usable link takes it away.
func TestAuditMalformedPublicURLIsNotAnnounceable(t *testing.T) {
	verdictFor := func(t *testing.T, url string) CopyVerdict {
		t.Helper()
		return oneVerdict(t, New(Config{}), match.Match{
			Item: &library.Item{
				Arr: library.ArrSonarr, ArrID: 12, Title: "Mangled Link", TvdbID: 1200,
				SeasonGroups: map[int][]string{1: {"other"}}, Groups: []string{"other"}, HasFile: true,
			},
			Arr:    library.ArrSonarr,
			Source: match.SourceID,
			Entry: seadex.Entry{AniListID: 12, TheoreticalBest: "remux", Torrents: []seadex.Torrent{
				{Tracker: "Nyaa", URL: url, ReleaseGroup: "Mangled", IsBest: true},
				{Tracker: "AB", URL: "/torrents.php?id=9&torrentid=10", ReleaseGroup: "Private", IsBest: true},
			}},
			Record: mapping.Record{TvdbID: 1200, SeasonTvdb: 1},
		})
	}
	if v := verdictFor(t, "https://nyaa.si/\x7f"); v.Qualifier != QualifierTheoretical {
		t.Errorf("malformed link: qualifier = %q, want %q (nothing announceable)", v.Qualifier, QualifierTheoretical)
	}
	if v := verdictFor(t, "https://nyaa.si/view/12"); v.Qualifier != "" {
		t.Errorf("usable link: qualifier = %q, want none", v.Qualifier)
	}
}

// TestRowQualifier pins the daemon-vocabulary qualifier over the shared decision:
// theoretical/incomplete when SeaDex lists no best at all (theoretical taking
// precedence, the classify.Fallback order shared with the daemon's emptyResult,
// annotated even on a no-file row the daemon silences), mixed only on a not-aligned
// multi-group row, incomplete on a diverged row of an incomplete entry, and empty
// everywhere else (an aligned row is never mixed - alignment wins). Decisions are
// built through align.Decide from real season/record inputs, so the qualifier is
// pinned against decisions the production path can actually produce.
func TestRowQualifier(t *testing.T) {
	tests := []struct {
		name    string
		entry   seadex.Entry
		seasons map[int][]string
		best    []string
		alt     []string
		want    Qualifier
		// unannounceable marks every best as one no tracker the user reaches carries.
		unannounceable bool
	}{
		{"theoretical-only entry", seadex.Entry{TheoreticalBest: "remux"}, map[int][]string{1: {"a"}}, nil, nil, QualifierTheoretical, false},
		{"theoretical wins over incomplete", seadex.Entry{TheoreticalBest: "remux", Incomplete: true}, map[int][]string{1: {"a"}}, nil, nil, QualifierTheoretical, false},
		{"incomplete with nothing recommended", seadex.Entry{Incomplete: true}, map[int][]string{1: {"a"}}, nil, nil, QualifierIncomplete, false},
		{"no best and neither flag is unqualified", seadex.Entry{}, map[int][]string{1: {"a"}}, nil, nil, "", false},
		{"no best on a no-file row still annotates the entry state", seadex.Entry{TheoreticalBest: "remux"}, map[int][]string{2: {"a"}}, nil, nil, QualifierTheoretical, false},
		{"not-aligned multi-group is mixed", seadex.Entry{}, map[int][]string{1: {"a", "b"}}, []string{"sam"}, nil, QualifierMixed, false},
		{"not-aligned alt multi-group is mixed", seadex.Entry{}, map[int][]string{1: {"a", "b"}}, []string{"sam"}, []string{"a"}, QualifierMixed, false},
		{"aligned multi-group is not mixed", seadex.Entry{}, map[int][]string{1: {"a", "b"}}, []string{"a"}, nil, "", false},
		{"not-aligned single group is not mixed", seadex.Entry{}, map[int][]string{1: {"a"}}, []string{"sam"}, nil, "", false},
		{"diverged single group of an incomplete entry is incomplete", seadex.Entry{Incomplete: true}, map[int][]string{1: {"a"}}, []string{"sam"}, nil, QualifierIncomplete, false},
		{"no_file with best listed is unqualified", seadex.Entry{}, map[int][]string{2: {"a"}}, []string{"sam"}, nil, "", false},
		{"unverifiable row is unqualified", seadex.Entry{}, map[int][]string{1: {"nogrp"}}, []string{"sam"}, nil, "", false},
		{"unverifiable row of an incomplete entry is still unqualified", seadex.Entry{Incomplete: true}, map[int][]string{1: {"nogrp"}}, []string{"sam"}, nil, "", false},
		{"unheld bests that cannot be announced leave the theoretical note", seadex.Entry{TheoreticalBest: "remux"}, map[int][]string{1: {"a"}}, []string{"sam"}, nil, QualifierTheoretical, true},
		{"a held best that cannot be announced takes no note", seadex.Entry{TheoreticalBest: "remux"}, map[int][]string{1: {"sam"}}, []string{"sam"}, nil, "", true},
	}
	rec := mapping.Record{SeasonTvdb: 1}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &library.Item{Arr: library.ArrSonarr, SeasonGroups: tt.seasons, HasFile: true}
			d := align.Decide(item, &align.Entry{Record: &rec}, &align.Listing{Best: tt.best, Alt: tt.alt})
			announceable := len(tt.best) > 0 && !tt.unannounceable
			if got := rowQualifier(&tt.entry, &d, announceable); got != tt.want {
				t.Errorf("rowQualifier() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRowQualifierMayHoldRow pins that a row holding a best only at an older
// revision, or unable to rule a best out, takes no SeaDex note when no best can
// be announced, as compare gives such a copy no finding.
func TestRowQualifierMayHoldRow(t *testing.T) {
	older := release.ArrRevision(1, false)
	listed := release.ArrRevision(2, false)
	tests := []struct {
		name         string
		entry        seadex.Entry
		group        string
		announceable bool
		wantOutcome  align.Outcome
		want         Qualifier
	}{
		{"older revision, theoretical entry, nothing announceable", seadex.Entry{TheoreticalBest: "remux"}, "sam", false, align.OutcomeSuperseded, ""},
		{"older revision, incomplete entry, nothing announceable", seadex.Entry{Incomplete: true}, "sam", false, align.OutcomeSuperseded, ""},
		{"older revision, incomplete entry, a best announceable", seadex.Entry{Incomplete: true}, "sam", true, align.OutcomeSuperseded, QualifierIncomplete},
		{"unverifiable, theoretical entry, nothing announceable", seadex.Entry{TheoreticalBest: "remux"}, "nogrp", false, align.OutcomeUnverifiable, ""},
		{"unverifiable, incomplete entry, nothing announceable", seadex.Entry{Incomplete: true}, "nogrp", false, align.OutcomeUnverifiable, ""},
	}
	rec := mapping.Record{SeasonTvdb: 1}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &library.Item{
				Arr: library.ArrSonarr, HasFile: true,
				SeasonGroups:    map[int][]string{1: {tt.group}},
				SeasonRevisions: map[int]map[string]release.Revision{1: {tt.group: older}},
			}
			d := align.Decide(item, &align.Entry{Record: &rec}, &align.Listing{Best: []string{"sam"}, BestRevisions: map[string]release.Revision{"sam": listed}})
			if d.Outcome != tt.wantOutcome {
				t.Fatalf("outcome = %v, want %v", d.Outcome, tt.wantOutcome)
			}
			if got := rowQualifier(&tt.entry, &d, tt.announceable); got != tt.want {
				t.Errorf("rowQualifier() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestAuditBrokenBestCountedByDefault pins the report-surface DEFAULT under
// filters.exclude_tags: with no exclusions configured a curation-warned release
// counts as BEST evidence, so an on-disk group matching a Broken best reads
// have_best. TestAuditExcludedTagBestNotCounted configures `broken: [report]`.
func TestAuditBrokenBestCountedByDefault(t *testing.T) {
	rowFor := auditRowFixture(New(Config{}))

	t.Run("warned best counts", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{{
			Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/1",
			IsBest: true, Tags: []string{"Broken"},
		}})
		if row.Verdict != VerdictBest {
			t.Errorf("verdict = %q, want %q (nothing is filtered by default, so a Broken best counts)", row.Verdict, VerdictBest)
		}
	})

	t.Run("a feed-only exclusion leaves the report alone", func(t *testing.T) {
		feedOnly := auditRowFixture(New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{
			"broken": {tagfilter.SurfaceFeed},
		})}))
		row := feedOnly(t, []seadex.Torrent{{
			Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/1",
			IsBest: true, Tags: []string{"Broken"},
		}})
		if row.Verdict != VerdictBest {
			t.Errorf("verdict = %q, want %q (broken:[feed] must not affect the report)", row.Verdict, VerdictBest)
		}
	})

	t.Run("warned alt still classifies as alt", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{
			{Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/2", Tags: []string{"Incomplete"}},
			{Tracker: "Nyaa", ReleaseGroup: "SEV", URL: "https://nyaa.si/view/3", IsBest: true},
		})
		// The alt rung is descriptive ("is what I have something SeaDex
		// lists?"), and a curation warning does not change that answer -
		// have_unlisted would claim SeaDex lists the on-disk group neither
		// as best nor as alt, which is false here.
		if row.Verdict != verdictAlt {
			t.Errorf("verdict = %q, want %q (SeaDex lists the on-disk group as an alt, warned or not)", row.Verdict, verdictAlt)
		}
	})

	t.Run("unwarned best still classifies", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{{
			Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/4", IsBest: true,
		}})
		if row.Verdict != VerdictBest {
			t.Errorf("verdict = %q, want %q (an unwarned best is unaffected)", row.Verdict, VerdictBest)
		}
	})
}

// TestAuditExcludedTagBestNotCounted pins the report surface under a CONFIGURED
// exclusion (`broken: [report]`): the excluded best forfeits BEST evidence, so
// an on-disk group matching only it reads have_unlisted. Matching stays exact
// and case-insensitive, so a substring near-miss keeps counting.
func TestAuditExcludedTagBestNotCounted(t *testing.T) {
	rowFor := auditRowFixture(New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{
		"broken": {tagfilter.SurfaceReport},
	})}))

	t.Run("excluded best is not counted", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{{
			Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/1",
			IsBest: true, Tags: []string{"BROKEN"},
		}})
		if row.Verdict != VerdictUnlisted {
			t.Errorf("verdict = %q, want %q (an excluded best must not count as best)", row.Verdict, VerdictUnlisted)
		}
	})

	t.Run("a substring near-miss still counts", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{{
			Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/5",
			IsBest: true, Tags: []string{"brokenish"},
		}})
		if row.Verdict != VerdictBest {
			t.Errorf("verdict = %q, want %q (a tag merely containing an excluded tag is not excluded)", row.Verdict, VerdictBest)
		}
	})
}

// auditRowFixture returns a helper producing the one verdict for one entry's
// torrents against a fixed on-disk item (Sonarr series, TVDB 100,
// season 1, group pmr). Shared by the default-behaviour and configured-exclusion
// tests so both read the same fixture.
func auditRowFixture(a *Auditor) func(*testing.T, []seadex.Torrent) CopyVerdict {
	return func(t *testing.T, torrents []seadex.Torrent) CopyVerdict {
		t.Helper()
		item := &library.Item{
			Arr: library.ArrSonarr, ArrID: 1, Title: "Warned", TvdbID: 100,
			SeasonGroups: map[int][]string{1: {"pmr"}}, Groups: []string{"pmr"}, HasFile: true,
		}
		return oneVerdict(t, a, match.Match{
			Item:   item,
			Arr:    library.ArrSonarr,
			Source: match.SourceID,
			Entry:  seadex.Entry{AniListID: 10, Torrents: torrents},
			Record: mapping.Record{TvdbID: 100, SeasonTvdb: 1},
		})
	}
}

// TestAuditUnobtainableBestCounted pins that a SeaDex best the obtainability
// rule rejects (here: no usable URL) still counts: a copy holding its group is
// on the best, since obtainability decides what is announced, never what a
// copy holds.
func TestAuditUnobtainableBestCounted(t *testing.T) {
	rowFor := auditRowFixture(New(Config{}))
	for name, torrent := range map[string]seadex.Torrent{
		"held unobtainable best is the best": {Tracker: "Nyaa", ReleaseGroup: "PMR", IsBest: true},
		"held obtainable best is the best":   {Tracker: "Nyaa", ReleaseGroup: "PMR", URL: "https://nyaa.si/view/5", IsBest: true},
	} {
		t.Run(name, func(t *testing.T) {
			if v := rowFor(t, []seadex.Torrent{torrent}); v.Verdict != VerdictBest {
				t.Errorf("verdict = %q, want %q (a held best counts whether or not it can be obtained)", v.Verdict, VerdictBest)
			}
		})
	}
}

// TestAuditCoverageFollowsComparability pins that coverage is a property of the
// COMPARISON, not of the link. The alternative was measured - resolving a film to
// its parent series marks the series covered, which silently deletes the two
// truthful not_on_seadex rows the report exists to produce (Macross Plus's season
// 1 holds four files belonging to an OVA SeaDex does not list). Both directions
// are asserted here, because keying on the item alone loses the first and keying
// on the RECORD alone loses the second: 54 live rows are Radarr-owned films with
// a mapped zero, fully comparable as movies.
func TestAuditCoverageFollowsComparability(t *testing.T) {
	tests := []struct {
		name          string
		record        mapping.Record
		item          library.Item
		wantUncovered bool
	}{
		{
			name:          "an offered film on a Sonarr series claims no coverage",
			record:        mapping.Record{TvdbID: 700, SeasonKind: mapping.SeasonPresent},
			item:          library.Item{Arr: library.ArrSonarr, ArrID: 1, Title: "Macross", TvdbID: 700, Groups: []string{"g"}, HasFile: true, SeasonGroups: map[int][]string{1: {"g"}}},
			wantUncovered: true,
		},
		{
			name:   "a comparable season entry claims coverage",
			record: mapping.Record{TvdbID: 700, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
			item:   library.Item{Arr: library.ArrSonarr, ArrID: 1, Title: "Macross", TvdbID: 700, Groups: []string{"g"}, HasFile: true, SeasonGroups: map[int][]string{1: {"g"}}},
		},
		{
			// The same mapped-zero record on the arr that CAN identify the file:
			// scope's Radarr early return keeps it a movie, so it still covers.
			name:   "a Radarr-owned film with a mapped zero keeps its coverage",
			record: mapping.Record{TmdbMovies: []int{635302}, SeasonKind: mapping.SeasonPresent},
			item:   library.Item{Arr: library.ArrRadarr, ArrID: 2, Title: "Mugen Train", TmdbID: 635302, Groups: []string{"g"}, HasFile: true},
		},
		{
			// LoGH: a SPECIAL-typed record whose season is ABSENT compares against
			// the real seasons, so it keeps coverage. Fails if the dispatch reads
			// the type label.
			name:   "an absent-season special is comparable and keeps its coverage",
			record: mapping.Record{TvdbID: 700, SeasonKind: mapping.SeasonAbsent},
			item:   library.Item{Arr: library.ArrSonarr, ArrID: 1, Title: "LoGH", TvdbID: 700, Groups: []string{"koala"}, HasFile: true, SeasonGroups: map[int][]string{1: {"koala"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := New(Config{})
			snap := &library.Snapshot{Items: []library.Item{tt.item}}
			indexed := tt.record
			indexed.AniListID = 5
			records := []mapping.Record{indexed}
			if tt.item.Arr == library.ArrSonarr {
				// The reverse catalogue is what makes an uncovered item VISIBLE. A
				// sibling series record catalogues the item whatever tt.record
				// routes - Macross Plus's own shape - so every negative assertion
				// here is against an item the catalogue can see.
				records = append(records, mapping.Record{AniListID: 9, TvdbID: tt.item.TvdbID})
			}
			idx := mapping.NewIndex(mapping.Source{Records: records})
			matches := []match.Match{{
				Item:   &snap.Items[0],
				Arr:    tt.item.Arr,
				Source: match.SourceID,
				Entry:  seadex.Entry{AniListID: 5},
				Record: tt.record,
			}}

			uncovered := notOnSeaDex(a.Verdicts(matches, snap, idx))
			if tt.wantUncovered && len(uncovered) != 1 {
				t.Errorf("not_on_seadex = %v, want the item (an entry the app cannot compare covers nothing)", uncovered)
			}
			if !tt.wantUncovered && len(uncovered) != 0 {
				t.Errorf("not_on_seadex = %v, want none (a comparable entry covers its item)", uncovered)
			}
		})
	}
}

// TestAuditOfferedRowIsHonest pins what the verdict says where the daemon says
// nothing, and asserts the verdict MOVES. The verdict keeps the bucket's groups,
// so the operator sees what IS on disk and that the app is not claiming to
// match it.
//
// The two subtests run the same assertions on a film and on a SPECIAL record, so
// the existing special rows are covered by construction rather than by intention.
func TestAuditOfferedRowIsHonest(t *testing.T) {
	entry := seadex.Entry{AniListID: 5, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/5"},
	}}
	for _, shape := range []struct {
		name string
		tmdb []int
	}{{"film", []int{635302}}, {"special", nil}} {
		t.Run(shape.name, func(t *testing.T) {
			a := New(Config{})
			snap := &library.Snapshot{Items: []library.Item{{
				Arr: library.ArrSonarr, ArrID: 1, Title: "Bucketed", TvdbID: 700,
				Groups: []string{"erai-raws"}, HasFile: true, SeasonGroups: map[int][]string{0: {"erai-raws"}},
			}}}
			rec := mapping.Record{TvdbID: 700, TmdbMovies: shape.tmdb, SeasonKind: mapping.SeasonPresent}
			matches := []match.Match{{
				Item: &snap.Items[0], Arr: library.ArrSonarr, Source: match.SourceID, Entry: entry, Record: rec,
			}}

			row := oneVerdict(t, a, matches...)
			if row.Verdict != VerdictUnattributed {
				t.Errorf("verdict = %q, want %q (the verdict must MOVE: the app never compares this one)", row.Verdict, VerdictUnattributed)
			}
			if row.Scope != align.ScopeOffered {
				t.Errorf("scope = %v, want %v", row.Scope, align.ScopeOffered)
			}
			if !slices.Equal(row.Groups, []string{"erai-raws"}) {
				t.Errorf("Groups = %v, want the bucket's groups (what IS on disk)", row.Groups)
			}
		})
	}
}

// TestAuditOfferedEmptyBucketKeepsNoFile is the other standing: an offered entry
// whose season-0 bucket holds no file renders no_file rather than unverified,
// because absence is proven without attributing anything.
func TestAuditOfferedEmptyBucketKeepsNoFile(t *testing.T) {
	a := New(Config{})
	snap := &library.Snapshot{Items: []library.Item{{
		Arr: library.ArrSonarr, ArrID: 1, Title: "Bucketed", TvdbID: 700,
		Groups: []string{"koala"}, HasFile: true, SeasonGroups: map[int][]string{1: {"koala"}},
	}}}
	rec := mapping.Record{TvdbID: 700, SeasonKind: mapping.SeasonPresent}
	matches := []match.Match{{
		Item: &snap.Items[0], Arr: library.ArrSonarr, Source: match.SourceID,
		Entry: seadex.Entry{AniListID: 5, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/5"},
		}},
		Record: rec,
	}}

	if got := oneVerdict(t, a, matches...).Verdict; got != VerdictNoFile {
		t.Errorf("verdict = %q, want %q (an empty bucket proves absence)", got, VerdictNoFile)
	}
}

// TestAuditWholeSeriesSiblingSeasonsAndFairyTail pins both sides of the sibling
// rule in the verdicts. Gintama, the half that ships: the aggregate drops the
// seasons its siblings map, reads have_best, and keeps its coverage.
//
// Fairy Tail, the half that is declined: three seasonless entries share one
// series whose only other row is a special the offered kind already takes, so
// routing them there too would leave the item with NO comparable copy and emit
// a false not_on_seadex. That subtest fails if the declined half is implemented.
func TestAuditWholeSeriesSiblingSeasonsAndFairyTail(t *testing.T) {
	best := seadex.Entry{AniListID: 918, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "CBT", Tracker: "Nyaa", URL: "https://nyaa.si/view/918"},
	}}

	t.Run("Gintama keeps its coverage and reads have_best", func(t *testing.T) {
		a := New(Config{})
		snap := &library.Snapshot{Items: []library.Item{{
			Arr: library.ArrSonarr, ArrID: 1, Title: "Gintama", TvdbID: 79895, HasFile: true,
			Groups:       []string{"cbt", "kh"},
			SeasonGroups: map[int][]string{1: {"cbt"}, 5: {"kh"}, 10: {"kh"}},
		}}}
		idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
			{AniListID: 918, TvdbID: 79895, SeasonKind: mapping.SeasonAbsent},
			{AniListID: 100, TvdbID: 79895, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 5},
			{AniListID: 101, TvdbID: 79895, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 10},
		}})
		rec, _ := idx.Lookup(918)
		matches := []match.Match{{
			Item: &snap.Items[0], SiblingSeasons: idx.SiblingSeasons(&rec), Arr: library.ArrSonarr,
			Source: match.SourceID, Entry: best, Record: rec,
		}}

		vs := a.Verdicts(matches, snap, idx)

		if len(vs) != 1 {
			t.Fatalf("verdicts = %+v, want exactly the one match's (no not_on_seadex: the item keeps a comparable copy)", vs)
		}
		if vs[0].Verdict != VerdictBest {
			t.Errorf("verdict = %q, want %q (seasons 5 and 10 belong to the siblings)", vs[0].Verdict, VerdictBest)
		}
	})

	t.Run("Fairy Tail's seasonless siblings keep their contaminated verdicts", func(t *testing.T) {
		a := New(Config{})
		snap := &library.Snapshot{Items: []library.Item{{
			Arr: library.ArrSonarr, ArrID: 1, Title: "Fairy Tail", TvdbID: 114701, HasFile: true,
			Groups:       []string{"kitsune"},
			SeasonGroups: map[int][]string{1: {"kitsune"}, 2: {"kitsune"}},
		}}}
		records := []mapping.Record{
			{AniListID: 6702, TvdbID: 114701, SeasonKind: mapping.SeasonAbsent},
			{AniListID: 20626, TvdbID: 114701, SeasonKind: mapping.SeasonAbsent},
			{AniListID: 99749, TvdbID: 114701, SeasonKind: mapping.SeasonAbsent},
			{AniListID: 9982, TvdbID: 114701, SeasonKind: mapping.SeasonPresent},
		}
		idx := mapping.NewIndex(mapping.Source{Records: records})
		var matches []match.Match
		for _, id := range []int{6702, 20626, 99749} {
			rec, _ := idx.Lookup(id)
			matches = append(matches, match.Match{
				Item: &snap.Items[0], SiblingSeasons: idx.SiblingSeasons(&rec), Arr: library.ArrSonarr,
				Source: match.SourceID, Entry: seadex.Entry{AniListID: id, Torrents: best.Torrents}, Record: rec,
			})
		}

		vs := a.Verdicts(matches, snap, idx)

		if len(vs) != 3 {
			t.Fatalf("verdicts = %+v, want exactly the three matches' and NO not_on_seadex", vs)
		}
		for _, v := range vs {
			if v.Scope != align.ScopeWholeSeries {
				t.Errorf("alID %d scope = %v, want %v (half two is declined: a seasonless sibling must not route to the offered kind)", v.Match.Entry.AniListID, v.Scope, align.ScopeWholeSeries)
			}
			if v.Verdict != VerdictUnlisted {
				t.Errorf("alID %d verdict = %q, want %q (the contamination is the accepted residue)", v.Match.Entry.AniListID, v.Verdict, VerdictUnlisted)
			}
		}
	})
}

// TestAuditFairyTailOwnSeasonsAreTruthful is what the declined half above wanted
// and the map's season ranges deliver: with each entry's OWN TVDB seasons
// on its Match, the three Fairy Tail entries stay whole-series and comparable
// (no not_on_seadex row) and each verdict reads its own seasons - S1-S4 best,
// S5-S7 alt, S8 unlisted - instead of three contaminated copies of one.
func TestAuditFairyTailOwnSeasonsAreTruthful(t *testing.T) {
	a := New(Config{})
	snap := &library.Snapshot{Items: []library.Item{{
		Arr: library.ArrSonarr, ArrID: 1, Title: "Fairy Tail", TvdbID: 114801, HasFile: true,
		Groups: []string{"cbt", "kh", "erai"},
		SeasonGroups: map[int][]string{
			1: {"cbt"}, 2: {"cbt"}, 3: {"cbt"}, 4: {"cbt"},
			5: {"kh"}, 6: {"kh"}, 7: {"kh"},
			8: {"erai"},
		},
	}}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{AniListID: 6702, TvdbID: 114801, AniDBID: 6662, SeasonKind: mapping.SeasonAbsent},
		{AniListID: 20626, TvdbID: 114801, AniDBID: 9980, SeasonKind: mapping.SeasonAbsent},
		{AniListID: 99749, TvdbID: 114801, AniDBID: 13295, SeasonKind: mapping.SeasonAbsent},
	}, Mappings: map[int]mapping.Mapping{
		6662:  {Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 48}, {Season: 2, First: 49, Last: 96}, {Season: 3, First: 97, Last: 150}, {Season: 4, First: 151, Last: 175}}, SeasonsTvdb: 114801},
		9980:  {Seasons: []mapping.SeasonRange{{Season: 5, First: 1, Last: 51}, {Season: 6, First: 52, Last: 90}, {Season: 7, First: 91, Last: 102}}, SeasonsTvdb: 114801},
		13295: {Seasons: []mapping.SeasonRange{{Season: 8, First: 1, Last: 51}}, SeasonsTvdb: 114801},
	}})
	torrents := []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "CBT", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
		{ReleaseGroup: "KH", Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
	}
	var matches []match.Match
	for _, id := range []int{6702, 20626, 99749} {
		rec, _ := idx.Lookup(id)
		m, _ := idx.MappingFor(&rec)
		matches = append(matches, match.Match{
			Item: &snap.Items[0], SiblingSeasons: idx.SiblingSeasons(&rec), Seasons: m.Seasons, Arr: library.ArrSonarr,
			Source: match.SourceID, Entry: seadex.Entry{AniListID: id, Torrents: torrents}, Record: rec,
		})
	}

	vs := a.Verdicts(matches, snap, idx)

	if len(vs) != 3 {
		t.Fatalf("verdicts = %+v, want exactly the three matches' and NO not_on_seadex (coverage untouched)", vs)
	}
	want := map[int]struct {
		verdict Verdict
		groups  []string
	}{
		6702:  {VerdictBest, []string{"cbt"}},
		20626: {verdictAlt, []string{"kh"}},
		99749: {VerdictUnlisted, []string{"erai"}},
	}
	for _, v := range vs {
		id := v.Match.Entry.AniListID
		w := want[id]
		if v.Scope != align.ScopeWholeSeries {
			t.Errorf("alID %d scope = %v, want %v (the entries stay comparable)", id, v.Scope, align.ScopeWholeSeries)
		}
		if v.Verdict != w.verdict {
			t.Errorf("alID %d verdict = %q, want %q (its own seasons, not the whole series)", id, v.Verdict, w.verdict)
		}
		if !slices.Equal(v.Groups, w.groups) {
			t.Errorf("alID %d Groups = %v, want %v", id, v.Groups, w.groups)
		}
	}
}

// TestAuditPartialWalkKeepsCoverage pins the half of the coverage rule a
// file-presence predicate would have broken: a Failed placeholder's file state
// could not be READ, which is not the same as being unattributable, so it still
// claims coverage and a partial walk adds no not_on_seadex verdict.
func TestAuditPartialWalkKeepsCoverage(t *testing.T) {
	a := New(Config{})
	snap := &library.Snapshot{Items: []library.Item{{
		Arr: library.ArrSonarr, ArrID: 1, Title: "Frieren", TvdbID: 700, Failed: true,
	}}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{{AniListID: 5, TvdbID: 700, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}}})
	matches := []match.Match{{
		Item:   &snap.Items[0],
		Arr:    library.ArrSonarr,
		Source: match.SourceID,
		Entry:  seadex.Entry{AniListID: 5},
		Record: mapping.Record{TvdbID: 700, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
	}}

	if got := notOnSeaDex(a.Verdicts(matches, snap, idx)); len(got) != 0 {
		t.Errorf("not_on_seadex = %v, want none (a placeholder whose walk failed still claims coverage)", got)
	}
}

// TestVerdictClampsNegativeSeason pins that a mapping record whose season is
// negative (an override's value) yields Season 0 on the verdict.
func TestVerdictClampsNegativeSeason(t *testing.T) {
	a := New(Config{})
	item := &library.Item{
		Arr: library.ArrSonarr, ArrID: 1, Title: "Absolute", TvdbID: 100,
		SeasonGroups: map[int][]string{1: {"g"}}, Groups: []string{"g"}, HasFile: true,
	}

	row := oneVerdict(t, a, match.Match{
		Item:   item,
		Arr:    library.ArrSonarr,
		Source: match.SourceID,
		Entry:  seadex.Entry{AniListID: 1},
		Record: mapping.Record{TvdbID: 100, SeasonTvdb: -1},
	})

	if row.Season != 0 {
		t.Errorf("Season = %d, want 0 (a negative season must clamp to zero)", row.Season)
	}
}

func TestAuditNotOnSeaDexScope(t *testing.T) {
	a := New(Config{})
	snap := &library.Snapshot{Items: []library.Item{
		{Arr: library.ArrRadarr, ArrID: 1, Title: "UncoveredMovie", TmdbID: 400, HasFile: true},
		{Arr: library.ArrSonarr, ArrID: 2, Title: "UncoveredSeries", TvdbID: 200, Groups: []string{"grp"}, SeasonGroups: map[int][]string{1: {"grp"}}, HasFile: true},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{AniListID: 1, TmdbMovies: []int{400}},
		{AniListID: 2, TvdbID: 200},
	}})

	got := map[string]CopyVerdict{}
	for _, v := range a.Verdicts(nil, snap, idx) {
		got[v.Item.Title] = v
	}
	if v := got["UncoveredMovie"]; v.Verdict != VerdictNotOnSeaDex || v.Scope != align.ScopeMovie || len(v.Groups) != 0 {
		t.Errorf("UncoveredMovie = %s scope %v groups %v, want not_on_seadex, movie, none", v.Verdict, v.Scope, v.Groups)
	}
	if v := got["UncoveredSeries"]; v.Verdict != VerdictNotOnSeaDex || v.Scope != align.ScopeWholeSeries || !slices.Equal(v.Groups, []string{"grp"}) {
		t.Errorf("UncoveredSeries = %s scope %v groups %v, want not_on_seadex, series, [grp]", v.Verdict, v.Scope, v.Groups)
	}
}

// TestListedSets pins the verdict's two rungs: every best and alt SeaDex lists,
// whatever its tracker, link or the AnimeBytes toggle, with only a best the report
// tag policy excludes left off the best rung.
func TestListedSets(t *testing.T) {
	entry := &seadex.Entry{Torrents: []seadex.Torrent{
		{ReleaseGroup: "SubsPlease", IsBest: true, Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
		{ReleaseGroup: "subsplease", IsBest: true, Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
		{ReleaseGroup: "Erai", Tracker: "Nyaa", URL: "https://nyaa.si/view/3"},
		{ReleaseGroup: "LinklessBest", IsBest: true, Tracker: "Nyaa"},
		{ReleaseGroup: "LinklessAlt", Tracker: "Nyaa"},
		{ReleaseGroup: "PMR", IsBest: true, Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=2"},
		{ReleaseGroup: "Commie", Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=3"},
		{ReleaseGroup: "Hush", IsBest: true, Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"},
		{ReleaseGroup: "Tagged", IsBest: true, Tracker: "Nyaa", URL: "https://nyaa.si/view/4", Tags: []string{"Broken"}},
	}}
	a := New(Config{TagFilter: tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceReport}})})
	best, alt, bests, alts := a.listedSets(entry)
	if !reflect.DeepEqual(best, []string{"subsplease", "linklessbest", "pmr", "hush"}) {
		t.Errorf("best = %v, want [subsplease linklessbest pmr hush]", best)
	}
	if !reflect.DeepEqual(alt, []string{"erai", "linklessalt", "commie"}) {
		t.Errorf("alt = %v, want [erai linklessalt commie]", alt)
	}
	if len(bests) != 5 || len(alts) != 3 {
		t.Errorf("%d best and %d alt torrents, want all 5 and 3 but the tagged one", len(bests), len(alts))
	}
}

// TestAuditPlaceholderReadsUnverified pins that a matched library item whose
// file data the walk could not establish reads unverified, never no_file or
// unattributed, and an uncovered one is still not_on_seadex.
func TestAuditPlaceholderReadsUnverified(t *testing.T) {
	a := New(Config{})

	snap := &library.Snapshot{Items: []library.Item{
		{Arr: library.ArrSonarr, ArrID: 1, Title: "MatchedPlaceholder", TvdbID: 100, Failed: true},
		{Arr: library.ArrSonarr, ArrID: 2, Title: "UncoveredPlaceholder", TvdbID: 200, Failed: true},
	}}
	idx := mapping.NewIndex(mapping.Source{Records: []mapping.Record{
		{AniListID: 1, TvdbID: 100},
		{AniListID: 2, TvdbID: 200},
	}})
	matches := []match.Match{{
		Item:   &snap.Items[0],
		Arr:    library.ArrSonarr,
		Source: match.SourceID,
		Entry:  seadex.Entry{AniListID: 1},
		Record: mapping.Record{TvdbID: 100, SeasonTvdb: 1},
	}}

	vs := a.Verdicts(matches, snap, idx)

	if v := matchedVerdict(t, vs, 1); v.Verdict != VerdictUnverified {
		t.Errorf("matched placeholder verdict = %q, want %q", v.Verdict, VerdictUnverified)
	}
	if got := notOnSeaDex(vs); !got["UncoveredPlaceholder"] || len(got) != 1 {
		t.Errorf("not_on_seadex = %v, want only UncoveredPlaceholder", got)
	}
}

// TestAuditVerdictReadsEveryTracker pins the tracker rule on the verdict: a copy
// holding a best is on it whatever tracker carries it and whether AnimeBytes is on,
// and whether the toggle hides it from the listed releases.
func TestAuditVerdictReadsEveryTracker(t *testing.T) {
	nyaa := seadex.Torrent{Tracker: "Nyaa", ReleaseGroup: "SubsPlease", URL: "https://nyaa.si/view/1", IsBest: true}
	ab := seadex.Torrent{Tracker: "AnimeBytes", ReleaseGroup: "PMR", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=2", IsBest: true}
	unknown := seadex.Torrent{Tracker: "SomePrivateTracker", ReleaseGroup: "PMR", URL: "https://tracker.example/view/1", IsBest: true}
	rowFor := auditRowFixture(New(Config{}))

	t.Run("held AnimeBytes best with AnimeBytes off", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{ab, nyaa})
		if row.Verdict != VerdictBest {
			t.Errorf("verdict = %q, want %q", row.Verdict, VerdictBest)
		}
	})
	t.Run("held unknown-tracker best", func(t *testing.T) {
		row := rowFor(t, []seadex.Torrent{unknown})
		if row.Verdict != VerdictBest || row.Qualifier != "" {
			t.Errorf("verdict/qualifier = %q/%q, want %q unqualified", row.Verdict, row.Qualifier, VerdictBest)
		}
	})
	t.Run("held AnimeBytes best at an older revision with AnimeBytes off", func(t *testing.T) {
		m := olderRevisionMatch(false)
		m.Entry.Torrents[0].Tracker = "AnimeBytes"
		m.Entry.Torrents[0].URL = "https://animebytes.tv/torrents.php?id=9&torrentid=10"
		if got := oneVerdict(t, New(Config{}), m).Verdict; got != VerdictOlderRevision {
			t.Errorf("verdict = %q, want %q", got, VerdictOlderRevision)
		}
	})
}

// TestAuditDecoratedSeaDexLabelsReadAsHeldGroup pins that the verdict reads a
// held group as holding SeaDex's decorated best labels: a film whose bests are
// labelled "Baws (1080p SDR)" and "Baws (4k HDR)" while Radarr parsed Baws
// reads have_best.
func TestAuditDecoratedSeaDexLabelsReadAsHeldGroup(t *testing.T) {
	item := &library.Item{Arr: library.ArrRadarr, ArrID: 3, Title: "Violet Evergarden: The Movie", TmdbID: 533514, Groups: []string{"baws"}, HasFile: true}
	entry := seadex.Entry{AniListID: 103047, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "Baws (1080p SDR)", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
		{IsBest: true, ReleaseGroup: "Baws (4k HDR)", Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
	}}
	m := match.Match{Item: item, Arr: library.ArrRadarr, Source: match.SourceID, Entry: entry, Record: mapping.Record{TmdbMovies: []int{533514}}}
	if got := oneVerdict(t, New(Config{}), m).Verdict; got != VerdictBest {
		t.Errorf("Verdicts(held baws, SeaDex bests Baws (1080p SDR) + Baws (4k HDR)) verdict = %q, want %q", got, VerdictBest)
	}
}

// TestAuditJudgesANonAiredOrderSeries pins the verdict half of order
// translation: a Monogatari-shaped series in Sonarr's Book Order is judged on
// its translated scope, and one whose ids do not resolve is unattributed with
// its order cause.
func TestAuditJudgesANonAiredOrderSeries(t *testing.T) {
	entry := seadex.Entry{AniListID: 11597, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "best", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
	}}
	book := library.Order{Type: "alternate", Name: "Book Order"}
	rec := mapping.Record{TvdbID: 102261, SeasonTvdb: 2, SeasonKind: mapping.SeasonPresent}
	placements := []mapping.Placement{{Season: 2, Episode: 1, TVDBID: 11}, {Season: 2, Episode: 2, TVDBID: 12}}
	item := func(ids ...int) *library.Item {
		tvdb := map[int]int{}
		listed := map[int]library.ListedEpisode{}
		for i, id := range ids {
			tvdb[i+1] = id
			listed[i+1] = library.ListedEpisode{Group: "wrong", HasFile: true}
		}
		return &library.Item{
			Arr: library.ArrSonarr, ArrID: 2189, Title: "Monogatari", TvdbID: 102261, HasFile: true, Order: &book,
			SeasonGroups: map[int][]string{3: {"wrong"}}, Groups: []string{"wrong"},
			Listed: map[int]map[int]library.ListedEpisode{3: listed}, EpisodeTVDB: map[int]map[int]int{3: tvdb},
		}
	}
	verdicts := func(it *library.Item) []CopyVerdict {
		return New(Config{}).Verdicts([]match.Match{{Item: it, Arr: library.ArrSonarr, Source: match.SourceID, Entry: entry, Record: rec, Placements: placements}}, nil, nil)
	}

	translated := verdicts(item(11, 12))
	if len(translated) != 1 || translated[0].Verdict != VerdictUnlisted || translated[0].Scope != align.ScopeSeason || translated[0].Season != 3 {
		t.Errorf("translated verdicts = %+v, want one have_unlisted on Book season 3", translated)
	}
	unplaced := verdicts(item(0, 0))
	if len(unplaced) != 1 || unplaced[0].Verdict != VerdictUnattributed {
		t.Fatalf("unplaced verdicts = %+v, want one unattributed", unplaced)
	}
	if tr := unplaced[0].Translated; tr == nil || tr.Cause != align.OrderNoSonarrID || tr.Total != 2 {
		t.Errorf("unplaced translation = %+v, want order_no_sonarr_id of 2 episodes", tr)
	}
}

// TestAuditWithholdsAnAniListExcludedEntry pins the verdict half of the
// AniList guard: a season entry whose AniList id Sonarr's ids for the series
// exclude is withheld for AniList; a member entry is compared. The record carries no AniList id, as on a title-fallback match,
// so the guard reads the SeaDex entry's own id.
func TestAuditWithholdsAnAniListExcludedEntry(t *testing.T) {
	codeGeass := []int{1575, 2904, 12685, 97880}
	item := &library.Item{
		Arr: library.ArrSonarr, ArrID: 33, Title: "Code Geass", TvdbID: 79525, HasFile: true,
		SeasonGroups: map[int][]string{2: {"wrong"}}, Groups: []string{"wrong"}, AniListIDs: codeGeass,
	}
	rec := mapping.Record{TvdbID: 79525, SeasonTvdb: 2, SeasonKind: mapping.SeasonPresent}
	verdict := func(aniListID int) CopyVerdict {
		entry := seadex.Entry{AniListID: aniListID, Torrents: []seadex.Torrent{
			{IsBest: true, ReleaseGroup: "best", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
		}}
		return oneVerdict(t, New(Config{}), match.Match{Item: item, Arr: library.ArrSonarr, Source: match.SourceID, Entry: entry, Record: rec})
	}

	v := verdict(20)
	if v.Verdict != verdictWithheld || v.Withheld != align.WithheldAniList {
		t.Errorf("verdict, reason = %q, %v, want %q, %v", v.Verdict, v.Withheld, verdictWithheld, align.WithheldAniList)
	}
	if v.Scope != align.ScopeSeason || v.Season != 2 || len(v.Groups) != 0 {
		t.Errorf("scope, season, groups = %v, %d, %v, want season, 2, none", v.Scope, v.Season, v.Groups)
	}

	if member := verdict(2904); member.Verdict != VerdictUnlisted || member.Withheld != align.WithheldNone {
		t.Errorf("member verdict, reason = %q, %v, want %q compared", member.Verdict, member.Withheld, VerdictUnlisted)
	}
}
