package compare

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestCompareAuditConsistency runs the SAME (item, entry) through both align consumers -
// the daemon's compare pass and the audit's verdict - and pins that they tell one story across
// the six states the shared vocabulary covers: no-file, aligned, unverifiable, mixed-group,
// theoretical-only and incomplete. The daemon is report-by-exception, so silence is its
// no-file and aligned outcome, while the audit judges every copy and carries the daemon's
// vocabulary as the verdict's Qualifier (an unverifiable comparison needs no qualifier: its
// verdict, unverified, IS the daemon's story).
func TestCompareAuditConsistency(t *testing.T) {
	nyaaBest := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
	}}
	nogrpBest := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
		{IsBest: true, Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
	}}
	seasonRec := mapping.Record{SeasonTvdb: 1}
	wholeRec := mapping.Record{}
	abUntagged := seadex.Torrent{IsBest: true, Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=2"}
	unknownUntagged := seadex.Torrent{IsBest: true, Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"}
	heldUDFv1 := map[int]map[string]release.Revision{1: {"udf": revOriginal}}
	theoretical := func(e *seadex.Entry) { e.TheoreticalBest = "a stated remux" }
	incomplete := func(e *seadex.Entry) { e.Incomplete = true }

	tests := []struct {
		name          string
		seasons       map[int][]string
		revisions     map[int]map[string]release.Revision
		record        mapping.Record
		entry         seadex.Entry
		wantStatus    Status // "" = the daemon is silent
		wantVerdict   audit.Verdict
		wantQualifier audit.Qualifier
	}{
		{
			name:        "season no-file: daemon silent, audit no_file",
			seasons:     map[int][]string{2: {"erai-raws"}},
			record:      seasonRec,
			entry:       nyaaBest,
			wantVerdict: audit.VerdictNoFile,
		},
		{
			name:        "season aligned: daemon silent, audit have_best",
			seasons:     map[int][]string{1: {"subsplease"}},
			record:      seasonRec,
			entry:       nyaaBest,
			wantVerdict: audit.VerdictBest,
		},
		{
			name:        "season aligned multi-group: daemon silent (alignment wins), audit have_best unqualified",
			seasons:     map[int][]string{1: {"subsplease", "erai-raws"}},
			record:      seasonRec,
			entry:       nyaaBest,
			wantVerdict: audit.VerdictBest,
		},
		{
			name:          "season mixed-group not aligned: daemon mixed_group_manual, audit qualifier mixed",
			seasons:       map[int][]string{1: {"a", "b"}},
			record:        seasonRec,
			entry:         nyaaBest,
			wantStatus:    StatusMixedGroup,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: audit.QualifierMixed,
		},
		{
			name:          "season theoretical-only: daemon theoretical_best, audit qualifier theoretical",
			seasons:       map[int][]string{1: {"a"}},
			record:        seasonRec,
			entry:         seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux"},
			wantStatus:    StatusTheoretical,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: audit.QualifierTheoretical,
		},
		{
			name:          "season incomplete nothing recommended: daemon incomplete, audit qualifier incomplete",
			seasons:       map[int][]string{1: {"a"}},
			record:        seasonRec,
			entry:         seadex.Entry{AniListID: 1, Incomplete: true},
			wantStatus:    StatusIncomplete,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: audit.QualifierIncomplete,
		},
		{
			name:    "season incomplete with listed best not aligned: daemon and audit both mark incomplete",
			seasons: map[int][]string{1: {"erai-raws"}},
			record:  seasonRec,
			entry: func() seadex.Entry {
				e := nyaaBest
				e.Incomplete = true
				return e
			}(),
			wantStatus:    StatusIncomplete,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: audit.QualifierIncomplete,
		},
		{
			name:        "whole-series no real season: daemon silent, audit no_file",
			seasons:     map[int][]string{0: {"subsplease"}},
			record:      wholeRec,
			entry:       nyaaBest,
			wantVerdict: audit.VerdictNoFile,
		},
		{
			name:        "whole-series aligned multi-group: daemon silent, audit have_best unqualified",
			seasons:     map[int][]string{1: {"subsplease"}, 2: {"subsplease", "erai-raws"}},
			record:      wholeRec,
			entry:       nyaaBest,
			wantVerdict: audit.VerdictBest,
		},
		{
			name:          "whole-series mixed-group not aligned: daemon mixed_group_manual, audit qualifier mixed",
			seasons:       map[int][]string{1: {"subsplease"}, 2: {"erai-raws"}},
			record:        wholeRec,
			entry:         nyaaBest,
			wantStatus:    StatusMixedGroup,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: audit.QualifierMixed,
		},
		{
			name:          "whole-series single-group not aligned: daemon better_release, audit unqualified have_unlisted",
			seasons:       map[int][]string{1: {"erai-raws"}, 2: {"erai-raws"}},
			record:        wholeRec,
			entry:         nyaaBest,
			wantStatus:    StatusBetter,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: "",
		},
		{
			name:        "season unknown library evidence: daemon unverifiable, audit unverified",
			seasons:     map[int][]string{1: {"nogrp"}},
			record:      seasonRec,
			entry:       nyaaBest,
			wantStatus:  StatusUnverifiable,
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "season known group against a NOGRP-only best: daemon unverifiable, audit unverified",
			seasons:     map[int][]string{1: {"erai-raws"}},
			record:      seasonRec,
			entry:       nogrpBest,
			wantStatus:  StatusUnverifiable,
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "season sentinel both sides: daemon silent, audit have_best",
			seasons:     map[int][]string{1: {"nogrp"}},
			record:      seasonRec,
			entry:       nogrpBest,
			wantVerdict: audit.VerdictBest,
		},
		{
			name:    "season held AnimeBytes best with AnimeBytes off: daemon silent, audit have_best",
			seasons: map[int][]string{1: {"pmr"}},
			record:  seasonRec,
			entry: seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "PMR", Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=2"},
				nyaaBest.Torrents[0],
			}},
			wantVerdict: audit.VerdictBest,
		},
		{
			name:    "season held unknown-tracker best on a theoretical entry: daemon silent, audit have_best unqualified",
			seasons: map[int][]string{1: {"pmr"}},
			record:  seasonRec,
			entry: seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "PMR", Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"},
			}},
			wantVerdict: audit.VerdictBest,
		},
		{
			name:    "season unheld unknown-tracker best on a theoretical entry: daemon theoretical_best, audit qualifier theoretical",
			seasons: map[int][]string{1: {"a"}},
			record:  seasonRec,
			entry: seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{
				{IsBest: true, ReleaseGroup: "PMR", Tracker: "SomePrivateTracker", URL: "https://tracker.example/view/1"},
			}},
			wantStatus:    StatusTheoretical,
			wantVerdict:   audit.VerdictUnlisted,
			wantQualifier: audit.QualifierTheoretical,
		},
		{
			name:        "season older revision of an AnimeBytes-only best on a theoretical entry: daemon silent, audit have_older_revision unqualified",
			seasons:     map[int][]string{1: {"udf"}},
			revisions:   heldUDFv1,
			record:      seasonRec,
			entry:       udfOnlyAt(abBest("UDF"), theoretical),
			wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name:        "season older revision of an AnimeBytes-only best on an incomplete entry: daemon silent, audit have_older_revision unqualified",
			seasons:     map[int][]string{1: {"udf"}},
			revisions:   heldUDFv1,
			record:      seasonRec,
			entry:       udfOnlyAt(abBest("UDF"), incomplete),
			wantVerdict: audit.VerdictOlderRevision,
		},
		{
			name:        "season unknown library evidence against an AnimeBytes-only best on a theoretical entry: daemon silent, audit unverified",
			seasons:     map[int][]string{1: {"nogrp"}},
			record:      seasonRec,
			entry:       seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{abBest("PMR")}},
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "season unknown library evidence against an unknown-tracker best on a theoretical entry: daemon silent, audit unverified",
			seasons:     map[int][]string{1: {"nogrp"}},
			record:      seasonRec,
			entry:       seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{unknownTrackerBest("PMR")}},
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "season untagged AnimeBytes best beside a Nyaa best with AnimeBytes off: daemon unverifiable, audit unverified",
			seasons:     map[int][]string{1: {"pmr"}},
			record:      seasonRec,
			entry:       seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{abUntagged, nyaaBest.Torrents[0]}},
			wantStatus:  StatusUnverifiable,
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "season untagged unknown-tracker best beside a Nyaa best: daemon unverifiable, audit unverified",
			seasons:     map[int][]string{1: {"pmr"}},
			record:      seasonRec,
			entry:       seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{unknownUntagged, nyaaBest.Torrents[0]}},
			wantStatus:  StatusUnverifiable,
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "season untagged unknown-tracker best on a theoretical entry: daemon silent, audit unverified",
			seasons:     map[int][]string{1: {"pmr"}},
			record:      seasonRec,
			entry:       seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{unknownUntagged}},
			wantVerdict: audit.VerdictUnverified,
		},
		{
			name:        "whole-series unknown season blocks have_best: daemon unverifiable, audit unverified",
			seasons:     map[int][]string{1: {"subsplease"}, 2: {"nogrp"}},
			record:      wholeRec,
			entry:       nyaaBest,
			wantStatus:  StatusUnverifiable,
			wantVerdict: audit.VerdictUnverified,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := &library.Item{Title: "Same Story", Arr: library.ArrSonarr, SeasonGroups: tt.seasons, SeasonRevisions: tt.revisions, HasFile: true}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Source: match.SourceID, Entry: tt.entry, Record: tt.record}

			findings := Findings(comparer(filter.Options{}).Compare([]match.Match{m}))
			if tt.wantStatus == "" {
				if len(findings) != 0 {
					t.Errorf("daemon must be silent, got %+v", findings)
				}
			} else {
				if len(findings) != 1 {
					t.Fatalf("daemon findings = %d, want 1: %+v", len(findings), findings)
				}
				if findings[0].Status != tt.wantStatus {
					t.Errorf("daemon status = %q, want %q", findings[0].Status, tt.wantStatus)
				}
			}

			verdicts := audit.New(audit.Config{}).Verdicts([]match.Match{m}, nil, nil)
			if len(verdicts) != 1 {
				t.Fatalf("audit verdicts = %d, want 1", len(verdicts))
			}
			v := verdicts[0]
			if v.Verdict != tt.wantVerdict {
				t.Errorf("audit verdict = %q, want %q", v.Verdict, tt.wantVerdict)
			}
			if v.Qualifier != tt.wantQualifier {
				t.Errorf("audit qualifier = %q, want %q", v.Qualifier, tt.wantQualifier)
			}
		})
	}
}
