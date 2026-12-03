package compare

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestCompareAuditConsistency runs the SAME (item, entry) through both align consumers -
// the daemon's compare pass and the audit report - and pins that they tell one story across
// the six states the shared vocabulary covers: no-file, aligned, unverifiable, mixed-group,
// theoretical-only and incomplete. The daemon is report-by-exception, so silence is its
// no-file and aligned outcome, while the audit enumerates and carries the daemon's
// vocabulary as the row Qualifier (an unverifiable comparison needs no qualifier: its
// verdict, unverified, IS the daemon's story).
func TestCompareAuditConsistency(t *testing.T) {
	nyaaBest := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
	}}
	nogrpBest := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
		{IsBest: true, Tracker: "Nyaa", URL: "https://nyaa.si/view/2"},
	}}
	abBest := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
		{IsBest: true, ReleaseGroup: "PMR", Tracker: "AB", URL: "/torrents.php?id=1&torrentid=2"},
	}}
	unknownTheoretical := seadex.Entry{AniListID: 1, TheoreticalBest: "a stated remux", Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "PMR", Tracker: "SomePrivateTracker", URL: "https://private.example/t/3"},
	}}
	untaggedAB := seadex.Entry{AniListID: 1, Torrents: []seadex.Torrent{
		{IsBest: true, ReleaseGroup: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"},
		{IsBest: true, Tracker: "AB", URL: "/torrents.php?id=1&torrentid=4"},
	}}
	seasonRec := mapping.Record{Type: "TV", SeasonTvdb: 1}
	wholeRec := mapping.Record{Type: "TV"}

	tests := []struct {
		name          string
		seasons       map[int][]string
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
			name:        "held AnimeBytes best with AnimeBytes off: daemon silent, audit have_best",
			seasons:     map[int][]string{1: {"pmr"}},
			record:      seasonRec,
			entry:       abBest,
			wantVerdict: audit.VerdictBest,
		},
		{
			name:        "held unknown-tracker best on a theoretical entry: daemon silent, audit have_best unqualified",
			seasons:     map[int][]string{1: {"pmr"}},
			record:      seasonRec,
			entry:       unknownTheoretical,
			wantVerdict: audit.VerdictBest,
		},
		{
			name:        "copy that may hold an untagged AnimeBytes best: daemon unverifiable, audit unverified",
			seasons:     map[int][]string{1: {"erai-raws"}},
			record:      seasonRec,
			entry:       untaggedAB,
			wantStatus:  StatusUnverifiable,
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
			item := &library.Item{Title: "Same Story", Arr: library.ArrSonarr, SeasonGroups: tt.seasons, HasFile: true}
			m := match.Match{Item: item, Arr: library.ArrSonarr, Source: match.SourceID, Entry: tt.entry, Record: tt.record}

			findings := comparer(filter.Options{}, false).Compare([]match.Match{m})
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

			rep := audit.New(audit.Config{}).Audit([]match.Match{m}, nil, nil, nil)
			if len(rep.Rows) != 1 {
				t.Fatalf("audit rows = %d, want 1", len(rep.Rows))
			}
			row := rep.Rows[0]
			if row.Verdict != tt.wantVerdict {
				t.Errorf("audit verdict = %q, want %q", row.Verdict, tt.wantVerdict)
			}
			if row.Qualifier != tt.wantQualifier {
				t.Errorf("audit qualifier = %q, want %q", row.Qualifier, tt.wantQualifier)
			}
		})
	}
}
