package scout

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// TestAnImportSettlesItsFindingAtTheNextQuickCheck: a full check finds a
// better release, Sonarr imports it, and the next quick check resolves the
// finding and stores the new files, though SeaDex changed nothing.
func TestAnImportSettlesItsFindingAtTheNextQuickCheck(t *testing.T) {
	logger, recorder := capture.New()
	deps, store := tickDeps(logger, &fakeSeaDex{entries: seadexFrierenEntry()}, nil, nil, 96)
	fs := &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files:  map[int][]sonarr.EpisodeFile{7: {{ID: 1, Season: 1, ReleaseGroup: "Other", Path: "Frieren S01E01 [Other].mkv", Size: 2}}},
	}
	deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{fs}, Logger: scoutTestLogger()})
	s := New(deps)
	findings := func() int64 { n, _ := lastSummaryCounter(t, recorder, "total"); return n }
	if !s.Cycle(t.Context()) || findings() != 1 {
		t.Fatalf("the full check reported %d findings, want 1", findings())
	}

	if !s.Cycle(t.Context()) || findings() != 1 {
		t.Fatalf("a quick check with no import left %d findings, want 1", findings())
	}

	fs.files[7] = []sonarr.EpisodeFile{{ID: 2, Season: 1, ReleaseGroup: "SubsPlease", Path: "Frieren S01E01 [SubsPlease].mkv", Size: 1}}
	fs.history = []sonarr.HistoryRecord{{SeriesID: 7, Date: time.Now(), EventType: sonarr.EventDownloadImported}}
	fs.listErr = errors.New("sonarr is restarting")
	if !s.Cycle(t.Context()) || findings() != 1 || !recorder.Contains("changed titles could not be read") {
		t.Fatalf("a quick check while Sonarr is away left %d findings, want 1 and a WARN: %v", findings(), recorder.Messages())
	}

	fs.listErr = nil
	if !s.Cycle(t.Context()) || findings() != 0 {
		t.Errorf("after the import a quick check left %d findings, want none", findings())
	}
	if items := store.st.Library.Items; len(items) != 1 || len(items[0].Groups) != 1 || items[0].Groups[0] != "subsplease" {
		t.Errorf("stored library = %+v, want the new file's group", items)
	}
}

// TestAnImportOfATitleSeaDexDoesNotListWritesNothing: most imports are no
// anime, and none of them costs a write of the whole state.
func TestAnImportOfATitleSeaDexDoesNotListWritesNothing(t *testing.T) {
	logger, recorder := capture.New()
	deps, store := tickDeps(logger, &fakeSeaDex{entries: []seadex.Entry{windowEntry(1001, 1)}}, nil, nil, 96)
	fs := &fakeSonarr{series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}}}}
	deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{fs}, Logger: scoutTestLogger()})
	s := New(deps)
	s.Cycle(t.Context())
	before := store.saves
	fs.history = []sonarr.HistoryRecord{{SeriesID: 7, Date: time.Now(), EventType: sonarr.EventDownloadImported}}
	s.Cycle(t.Context())
	if store.saves != before || recorder.Contains("changed titles read again") {
		t.Errorf("%d saves after the import, want none: %v", store.saves-before, recorder.Messages())
	}
}
