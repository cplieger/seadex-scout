package scout

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v3/radarr"
	"github.com/cplieger/arrapi/v3/sonarr"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// importFixture is a scout after its full check, which found that SeaDex
// lists SubsPlease as Frieren's best while Sonarr holds another group's file.
type importFixture struct {
	s   *Scout
	sea *fakeSeaDex
	fs  *fakeSonarr
	fr  *fakeRadarr
	rec *capture.Recorder
	st  *fakeStore
}

func newImportFixture(t *testing.T) *importFixture {
	t.Helper()
	logger, rec := capture.New()
	f := &importFixture{rec: rec, sea: &fakeSeaDex{entries: seadexFrierenEntry()}, fr: &fakeRadarr{}}
	deps, st := tickDeps(logger, f.sea, nil, nil, 96)
	f.fs = &fakeSonarr{
		series: []sonarr.Series{{ID: 7, Title: "Frieren", IDs: sonarr.ExternalIDs{TVDB: 123}, Year: 2023}},
		files:  map[int][]sonarr.EpisodeFile{7: {{ID: 1, Season: 1, ReleaseGroup: "Other", Path: "Frieren S01E01 [Other].mkv", Size: 2}}},
	}
	deps.Library = arrwalk.NewWalker(&arrwalk.Config{Sonarr: onePass{f.fs}, Radarr: f.fr, Logger: scoutTestLogger()})
	f.s, f.st = New(deps), st
	f.check(t, "after the full check", 1)
	return f
}

// check runs one pass and wants n findings to stand after it.
func (f *importFixture) check(t *testing.T, when string, n int64) {
	t.Helper()
	if !f.s.Cycle(t.Context()) {
		t.Fatalf("%s: the pass is unhealthy", when)
	}
	if got, _ := lastSummaryCounter(t, f.rec, "total"); got != n {
		t.Fatalf("%s: %d findings stand, want %d; %v", when, got, n, f.rec.Messages())
	}
}

// importBest is Sonarr importing SubsPlease's file of Frieren.
func (f *importFixture) importBest() {
	f.fs.files[7] = []sonarr.EpisodeFile{{ID: 2, Season: 1, ReleaseGroup: "SubsPlease", Path: "Frieren S01E01 [SubsPlease].mkv", Size: 1}}
	f.fs.history = []sonarr.HistoryRecord{{ID: 1, SeriesID: 7, Date: time.Now(), EventType: sonarr.EventDownloadImported}}
}

func TestAnImportSettlesItsFindingAtTheNextQuickCheck(t *testing.T) {
	t.Run("while SeaDex is quiet", func(t *testing.T) {
		f := newImportFixture(t)
		f.check(t, "a quick check with no import", 1)
		f.importBest()
		f.check(t, "the quick check after the import", 0)
		f.check(t, "the one after that", 0)
	})
	t.Run("while SeaDex changed something else", func(t *testing.T) {
		f := newImportFixture(t)
		f.importBest()
		f.sea.windowEntries = []seadex.Entry{windowEntry(1001, 501)}
		f.check(t, "the quick check after the import", 0)
	})
}

// TestAnImportIsComparedOnlyWithACurrentCatalogue: what SeaDex recommends may
// have changed while it could not be read whole, so the finding stands until
// it can.
func TestAnImportIsComparedOnlyWithACurrentCatalogue(t *testing.T) {
	for name, tc := range map[string]struct{ fail, heal func(*fakeSeaDex) }{
		"the changes cannot be fetched": {
			func(s *fakeSeaDex) {
				s.windowEntries, s.windowErr = []seadex.Entry{windowEntry(1001, 501)}, errors.New("down")
			},
			func(s *fakeSeaDex) { s.windowErr = nil },
		},
		"the changes came in parts": {
			func(s *fakeSeaDex) { s.windowEntries, s.windowSplit = []seadex.Entry{windowEntry(1001, 501)}, true },
			func(s *fakeSeaDex) { s.windowSplit = false },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newImportFixture(t)
			f.importBest()
			tc.fail(f.sea)
			f.check(t, "while SeaDex is not read whole", 1)
			tc.heal(f.sea)
			f.check(t, "once it is", 0)
		})
	}
}

// TestAnImportBeforeItsEntryIsRemembered: SeaDex lists the title only after
// the import, and the window's comparison sees the imported file.
func TestAnImportBeforeItsEntryIsRemembered(t *testing.T) {
	f := newImportFixture(t)
	f.sea.entries = nil
	f.s.cat = nil
	f.importBest()
	f.check(t, "the import, with no catalogue held", 1)
	f.sea.windowEntries = seadexFrierenEntry()
	f.check(t, "the entry in a later window", 0)
}

// TestOneArrAwayKeepsNothingFromTheOther: while Radarr does not answer,
// Sonarr's import settles its finding, and Radarr is asked again.
func TestOneArrAwayKeepsNothingFromTheOther(t *testing.T) {
	f := newImportFixture(t)
	f.fr.listErr = errors.New("radarr is restarting")
	f.importBest()
	f.check(t, "with Radarr away", 0)
	if n := f.rec.Count("imports could not be read; the next check tries again"); n != 1 {
		t.Errorf("%d warnings, want one for Radarr", n)
	}
	f.fr.listErr = nil
	f.fr.movies = []radarr.Movie{{ID: 3, Title: "Film"}}
	f.fr.history = []radarr.HistoryRecord{{ID: 1, MovieID: 3, Date: time.Now().Add(-time.Minute), EventType: radarr.EventDownloadImported}}
	f.check(t, "with Radarr back", 0)
	if got := f.s.imports.items; len(got) != 2 {
		t.Errorf("titles read anew = %v, want Frieren and the film", got)
	}
}

// TestAnImportWritesNoState: the state is one large file, and a new process
// reads the whole library anyway.
func TestAnImportWritesNoState(t *testing.T) {
	f := newImportFixture(t)
	f.check(t, "a quick check with no import", 1)
	before := f.st.saves
	f.importBest()
	f.check(t, "the quick check after the import", 0)
	if f.st.saves != before {
		t.Errorf("%d writes of the state after an import, want none", f.st.saves-before)
	}
}
