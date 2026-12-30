package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The v2 report recording: the fixture library's upstream answers and the
// verdict and action v2's in-memory report gave each copy over them.
const (
	v2RecordingPath = repoRoot + "/internal/view/testdata/v2-report.json"
	// v2MappingPath is the animap release the recording was made over, with
	// the sha256 it was recorded at.
	v2MappingPath   = repoRoot + "/internal/scout/testdata/route_by_mapping.animap.json"
	v2MappingSHA256 = "5d87748ceda697d75c760e5b690e21b029fdac084d3a7306c0b2c98e6ee9db52"
)

// The nine verdicts of internal/audit's Verdict type, in v2's recording's
// vocabulary; two of them are unexported, so they are listed here.
var v2Verdicts = []string{
	"have_unlisted", "have_alt", "have_older_revision", "unverified", "unattributed",
	"withheld", "no_file", "have_best", "not_on_seadex",
}

type v2Recording struct {
	Header           json.RawMessage `json:"header"`
	Overrides        json.RawMessage `json:"override_records"`
	Sonarr           []v2Series      `json:"sonarr_series"`
	Radarr           []v2Movie       `json:"radarr_movies"`
	SeaDex           []v2Entry       `json:"seadex_entries"`
	AniListTransient []int           `json:"anilist_transient_ids"`
	Copies           []v2Copy        `json:"copies"`
	Incomplete       []int           `json:"incomplete_mappings"`
}

type v2File struct {
	ReleaseGroup string `json:"release_group"`
	RelativePath string `json:"relative_path"`
	ID           int    `json:"id"`
	Season       int    `json:"season"`
	Size         int64  `json:"size"`
	Revision     int    `json:"revision_version"`
}

type v2Episode struct {
	ID      int  `json:"id"`
	Season  int  `json:"season"`
	Number  int  `json:"number"`
	TVDBID  int  `json:"tvdb_episode_id"`
	FileID  int  `json:"file_id"`
	HasFile bool `json:"has_file"`
}

type v2Series struct {
	Title      string      `json:"title"`
	Files      []v2File    `json:"episode_files"`
	Episodes   []v2Episode `json:"episodes"`
	AniListIDs []int       `json:"anilist_ids"`
	ID         int         `json:"id"`
	TVDBID     int         `json:"tvdb_id"`
	Year       int         `json:"year"`
}

type v2Movie struct {
	File    *v2File `json:"file"`
	Title   string  `json:"title"`
	ID      int     `json:"id"`
	TMDBID  int     `json:"tmdb_id"`
	Year    int     `json:"year"`
	HasFile bool    `json:"has_file"`
}

type v2Entry struct {
	Notes           string      `json:"notes"`
	TheoreticalBest string      `json:"theoretical_best"`
	Torrents        []v2Torrent `json:"torrents"`
	AniListID       int         `json:"al_id"`
}

type v2Torrent struct {
	ReleaseGroup string        `json:"release_group"`
	Tracker      string        `json:"tracker"`
	InfoHash     string        `json:"info_hash"`
	URL          string        `json:"url"`
	Files        []seadex.File `json:"files"`
	IsBest       bool          `json:"is_best"`
}

type v2Action struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Scope  string `json:"scope"`
}

// v2Copy is one row of v2's report. A row with AniList id 0 is the report's
// not-on-SeaDex row of an arr item, which names no entry.
type v2Copy struct {
	Title           string     `json:"title"`
	Arr             string     `json:"arr"`
	Scope           string     `json:"scope"`
	Verdict         string     `json:"verdict"`
	Withheld        string     `json:"withheld"`
	MatchSource     string     `json:"match_source"`
	CurrentRevision string     `json:"current_revision"`
	BestRevision    string     `json:"best_revision"`
	CurrentGroups   []string   `json:"current_groups"`
	Episodes        []int      `json:"episodes"`
	Actions         []v2Action `json:"actions"`
	ArrItemID       int        `json:"arr_item_id"`
	AniListID       int        `json:"al_id"`
	Season          int        `json:"season"`
	Special         bool       `json:"special"`
	Approx          bool       `json:"approx"`
}

// readV2Recording decodes the recording strictly, so a field the replay
// does not serve fails here instead of being dropped.
func readV2Recording(t *testing.T) v2Recording {
	t.Helper()
	b, err := os.ReadFile(v2RecordingPath)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var rec v2Recording
	if err := dec.Decode(&rec); err != nil {
		t.Fatalf("decoding %s: %v", v2RecordingPath, err)
	}
	return rec
}

// wantAction is the v3 action of a v2 row: the status of its one finding,
// or the no-action code the row's verdict takes.
func (c *v2Copy) wantAction(t *testing.T) string {
	t.Helper()
	switch {
	case len(c.Actions) == 1:
		return c.Actions[0].Status
	case len(c.Actions) > 1:
		t.Fatalf("%s %s %d has %d actions, want at most one", c.Title, c.Arr, c.AniListID, len(c.Actions))
	case c.Verdict == "have_best":
		return string(wire.ActionNoneAtBest)
	case slices.Contains([]string{"no_file", "withheld", "unattributed", "not_on_seadex"}, c.Verdict):
		return string(wire.ActionNoneNotJudged)
	}
	t.Fatalf("%s %s %d: no action rule for verdict %s with no finding", c.Title, c.Arr, c.AniListID, c.Verdict)
	return ""
}

func (f *v2File) fake() fakeFile {
	rev := f.Revision
	if rev == 0 {
		rev = -1
	}
	return fakeFile{Path: f.RelativePath, Group: f.ReleaseGroup, Season: f.Season, Size: f.Size, ID: f.ID, Revision: rev}
}

// serveV2Recording points up at the recording's inputs, its SeaDex entries
// updated at updated. Sonarr is Sonarr 5, the one API that carries a
// series' AniList ids, which the recording's series hold.
func serveV2Recording(t *testing.T, up *upstreamFakes, rec *v2Recording, updated time.Time) {
	t.Helper()
	body, err := os.ReadFile(v2MappingPath)
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != v2MappingSHA256 {
		t.Fatalf("%s has sha256 %x, want the recorded %s", v2MappingPath, sum, v2MappingSHA256)
	}
	up.setMappingBytes(body)
	up.serveSonarrV5()
	var series []fakeSeries
	for _, s := range rec.Sonarr {
		fs := fakeSeries{Title: s.Title, ID: s.ID, TVDBID: s.TVDBID, Year: s.Year, AniListIDs: s.AniListIDs, Episodes: []fakeEpisode{}}
		for i := range s.Files {
			fs.Files = append(fs.Files, s.Files[i].fake())
		}
		for _, e := range s.Episodes {
			if e.HasFile != (e.FileID != 0) {
				t.Fatalf("series %d episode %d: has_file %t with file id %d", s.ID, e.ID, e.HasFile, e.FileID)
			}
			fs.Episodes = append(fs.Episodes, fakeEpisode{ID: e.ID, Season: e.Season, Number: e.Number, TVDBID: e.TVDBID, FileID: e.FileID})
		}
		series = append(series, fs)
	}
	var movies []fakeMovie
	for _, m := range rec.Radarr {
		fm := fakeMovie{Title: m.Title, ID: m.ID, TMDBID: m.TMDBID, Year: m.Year}
		if m.HasFile != (m.File != nil) {
			t.Fatalf("movie %d: has_file %t with file %v", m.ID, m.HasFile, m.File)
		}
		if m.File != nil {
			f := m.File.fake()
			fm.File = &f
		}
		movies = append(movies, fm)
	}
	up.setSeries(series...)
	up.setMovies(movies...)
	var entries []seadex.Entry
	for _, e := range rec.SeaDex {
		se := seadex.Entry{AniListID: e.AniListID, Notes: e.Notes, TheoreticalBest: e.TheoreticalBest}
		for _, tr := range e.Torrents {
			se.Torrents = append(se.Torrents, seadex.Torrent{
				ReleaseGroup: tr.ReleaseGroup, Tracker: tr.Tracker, InfoHash: tr.InfoHash, URL: tr.URL, Files: tr.Files, IsBest: tr.IsBest,
			})
		}
		entries = append(entries, se)
	}
	up.setCatalogue(updated, entries...)
	up.setAniListTransient(rec.AniListTransient...)
}

// saveV2Overrides saves each of the recording's override records as its
// entry's override.
func saveV2Overrides(t *testing.T, p *passHarness, rec *v2Recording) {
	t.Helper()
	var records []json.RawMessage
	if err := json.Unmarshal(rec.Overrides, &records); err != nil {
		t.Fatalf("the recording's override records: %v", err)
	}
	for _, body := range records {
		var id struct {
			AniListID int `json:"anilist_id"`
		}
		if err := json.Unmarshal(body, &id); err != nil {
			t.Fatal(err)
		}
		p.saveOverride(t, id.AniListID, string(body))
	}
}

// TestViewMatchesV2Report is the v2 parity test: a full check over the
// v2 report recording's inputs publishes, per copy, the verdict and action
// v2's report gave it.
func TestViewMatchesV2Report(t *testing.T) {
	t.Parallel()
	rec := readV2Recording(t)

	t.Run("the recording covers every verdict, both arrs and an incomplete mapping", func(t *testing.T) {
		verdicts, arrs := map[string]bool{}, map[string]bool{}
		for _, c := range rec.Copies {
			verdicts[c.Verdict], arrs[c.Arr] = true, true
		}
		for _, v := range v2Verdicts {
			if !verdicts[v] {
				t.Errorf("no recorded copy has verdict %s", v)
			}
		}
		for _, arr := range []string{"sonarr", "radarr"} {
			if !arrs[arr] {
				t.Errorf("no recorded copy is in %s", arr)
			}
		}
		if len(rec.Incomplete) == 0 {
			t.Error("the recording has no incomplete-mapping row")
		}
	})

	t.Run("each copy's verdict and action equal the recording", func(t *testing.T) {
		up := newUpstreamFakes(t)
		serveV2Recording(t, up, &rec, newHarnessClock().now())
		p := newPassHarness(t, up, harnessOptions{})
		saveV2Overrides(t, p, &rec)
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
			t.Fatalf("the full check over the recording = %+v, want a clean pass", rep)
		}
		got := p.copies(t)
		listed := map[int]bool{}
		for _, e := range rec.SeaDex {
			listed[e.AniListID] = true
		}
		for _, c := range rec.Copies {
			want := c.wantAction(t)
			if c.AniListID == 0 {
				// A v3 copy is keyed by AniList id. When the mapping routes no
				// unlisted id to the item, v2's row is the remainder of an item
				// a SeaDex entry also matched, which v3 shows as that copy.
				if !hasUnlistedCopy(got, c.Arr, c.ArrItemID, listed) && !hasListedCopy(got, c.Arr, c.ArrItemID, listed) {
					t.Errorf("%s (%s item %d): no copy of the item, want a not_on_seadex copy at an entry SeaDex does not list, or its listed entry's copy; view %v", c.Title, c.Arr, c.ArrItemID, got)
				}
				continue
			}
			k := view.Key{Arr: c.Arr, AniListID: c.AniListID}
			v, ok := got[k]
			switch {
			case !ok:
				t.Errorf("%s (%s %d): no copy, want verdict %s action %s", c.Title, c.Arr, c.AniListID, c.Verdict, want)
			case v.Shape != view.ShapeJudged || v.Item != c.ArrItemID:
				t.Errorf("%s (%s %d) = shape %s item %d, want a judged copy of item %d", c.Title, c.Arr, c.AniListID, v.Shape, v.Item, c.ArrItemID)
			case v.Judged.Verdict != c.Verdict || v.Judged.Action != want:
				t.Errorf("%s (%s %d) = verdict %s action %s, want v2's %s %s", c.Title, c.Arr, c.AniListID, v.Judged.Verdict, v.Judged.Action, c.Verdict, want)
			}
		}

		answered := map[view.Key]wire.Copy{}
		for _, c := range p.libraryCopies(t, p.ownerSession(t, time.Now())) {
			answered[view.Key{Arr: string(c.Arr), AniListID: int(c.ALID)}] = c.Copy
		}
		for _, c := range rec.Copies {
			if c.AniListID == 0 {
				continue
			}
			want := c.wantAction(t)
			w, ok := answered[view.Key{Arr: c.Arr, AniListID: c.AniListID}]
			switch {
			case !ok:
				t.Errorf("GET /api/library: %s (%s %d) not answered, want verdict %s action %s", c.Title, c.Arr, c.AniListID, c.Verdict, want)
			case string(w.Verdict) != c.Verdict || string(w.Action) != want:
				t.Errorf("GET /api/library: %s (%s %d) = verdict %s action %s, want v2's %s %s", c.Title, c.Arr, c.AniListID, w.Verdict, w.Action, c.Verdict, want)
			}
		}
	})
}

// hasUnlistedCopy reports whether the view holds a not_on_seadex copy of
// arr's item at an AniList id SeaDex does not list.
func hasUnlistedCopy(copies map[view.Key]view.Copy, arr string, item int, listed map[int]bool) bool {
	for k, c := range copies {
		if k.Arr == arr && c.Item == item && !listed[k.AniListID] && c.Shape == view.ShapeJudged &&
			c.Judged.Verdict == string(wire.VerdictNotOnSeaDex) && c.Judged.Action == string(wire.ActionNoneNotJudged) {
			return true
		}
	}
	return false
}

// hasListedCopy reports whether the view holds a copy of arr's item at an
// AniList id SeaDex lists.
func hasListedCopy(copies map[view.Key]view.Copy, arr string, item int, listed map[int]bool) bool {
	for k, c := range copies {
		if k.Arr == arr && c.Item == item && listed[k.AniListID] {
			return true
		}
	}
	return false
}
