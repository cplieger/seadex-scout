package audit

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

var (
	revOriginal = release.Revision{Version: 1, Marker: release.RevisionNone}
	revV2       = release.Revision{Version: 2, Marker: release.RevisionVersion}
)

func olderRevisionMatch(incomplete bool) match.Match {
	item := &library.Item{
		Title: "91 Days", Arr: library.ArrSonarr, HasFile: true,
		Groups:          []string{"udf"},
		SeasonGroups:    map[int][]string{1: {"udf"}},
		SeasonRevisions: map[int]map[string]release.Revision{1: {"udf": revOriginal}},
	}
	entry := seadex.Entry{AniListID: 21711, Incomplete: incomplete, Torrents: []seadex.Torrent{{
		IsBest: true, ReleaseGroup: "UDF", Tracker: "Nyaa", URL: "https://nyaa.si/view/1",
		Files: []seadex.File{{Name: "[UDF] 91 Days - 04v2 (BDRip 1080p x264 FLACx2).mkv", Length: 1 << 30}},
	}}}
	return match.Match{Item: item, Arr: library.ArrSonarr, Source: match.SourceID, Entry: entry, Record: mapping.Record{SeasonTvdb: 1}}
}

func TestAuditOlderRevisionRow(t *testing.T) {
	rep := New(Config{}).Audit([]match.Match{olderRevisionMatch(false)}, nil, nil, nil)
	if len(rep.Rows) != 1 {
		t.Fatalf("Audit rows = %d, want 1", len(rep.Rows))
	}
	row := rep.Rows[0]
	if row.Verdict != VerdictOlderRevision || row.Qualifier != "" {
		t.Errorf("row verdict/qualifier = %q/%q, want %q unqualified", row.Verdict, row.Qualifier, VerdictOlderRevision)
	}
	if row.CurrentRevision != revOriginal || row.BestRevision != revV2 {
		t.Errorf("row revisions = %+v/%+v, want v1/v2", row.CurrentRevision, row.BestRevision)
	}
	if rep.Totals[string(VerdictOlderRevision)] != 1 {
		t.Errorf("Totals[%s] = %d, want 1", VerdictOlderRevision, rep.Totals[string(VerdictOlderRevision)])
	}
}

func TestAuditOlderRevisionOnIncompleteEntryIsQualified(t *testing.T) {
	rep := New(Config{}).Audit([]match.Match{olderRevisionMatch(true)}, nil, nil, nil)
	if len(rep.Rows) != 1 || rep.Rows[0].Verdict != VerdictOlderRevision || rep.Rows[0].Qualifier != QualifierIncomplete {
		t.Fatalf("Audit(incomplete entry) rows = %+v, want one have_older_revision qualified incomplete", rep.Rows)
	}
}

func TestOlderRevisionOrderedAfterAltBeforeUnverified(t *testing.T) {
	alt := slices.Index(verdictOrder, VerdictAlt)
	older := slices.Index(verdictOrder, VerdictOlderRevision)
	unverified := slices.Index(verdictOrder, verdictUnverified)
	if alt < 0 || older != alt+1 || unverified != older+1 {
		t.Errorf("verdictOrder = %v, want have_older_revision right after have_alt and before unverified", verdictOrder)
	}
}
