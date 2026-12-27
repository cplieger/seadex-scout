package audit

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

var (
	revOriginal = release.ArrRevision(1, false)
	revV2       = release.ArrRevision(2, false)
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

func TestAuditOlderRevisionVerdict(t *testing.T) {
	v := oneVerdict(t, New(Config{}), olderRevisionMatch(false))
	if v.Verdict != VerdictOlderRevision || v.Qualifier != "" {
		t.Errorf("verdict/qualifier = %q/%q, want %q unqualified", v.Verdict, v.Qualifier, VerdictOlderRevision)
	}
}

func TestAuditOlderRevisionOnIncompleteEntryIsQualified(t *testing.T) {
	v := oneVerdict(t, New(Config{}), olderRevisionMatch(true))
	if v.Verdict != VerdictOlderRevision || v.Qualifier != QualifierIncomplete {
		t.Errorf("verdict/qualifier = %q/%q, want %q qualified %q", v.Verdict, v.Qualifier, VerdictOlderRevision, QualifierIncomplete)
	}
}
