package indexer

import (
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
)

// envKeyID is the id envKey verifies its key as.
const envKeyID = 7

// TestFactsOfRequests: only an answered RSS check or search of Sonarr's or
// Radarr's categories counts as a read, any request with a known key as its
// use, and one with no known key as refused.
func TestFactsOfRequests(t *testing.T) {
	tv, movies := Reader{Class: ClassTV, KeyID: envKeyID}, Reader{Class: ClassMovies, KeyID: envKeyID}
	at := time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		target  string
		reads   map[Reader]time.Time
		used    bool
		refused int
	}{
		"Sonarr's rss check":      {"/nyaa?t=tvsearch&cat=5000,5070&apikey=k", map[Reader]time.Time{tv: at}, true, 0},
		"Radarr's rss check":      {"/nyaa?t=search&cat=2000&apikey=k", map[Reader]time.Time{movies: at}, true, 0},
		"Sonarr's search":         {"/nyaa?t=tvsearch&q=Frieren&season=1&cat=5070&apikey=k", map[Reader]time.Time{tv: at}, true, 0},
		"a search of no app":      {"/nyaa?t=search&q=Frieren&apikey=k", map[Reader]time.Time{}, true, 0},
		"the capabilities":        {"/nyaa?t=caps&cat=5070&apikey=k", map[Reader]time.Time{}, true, 0},
		"a tracker that is off":   {"/ab?t=search&cat=5070&apikey=k", map[Reader]time.Time{}, true, 0},
		"an episode nobody lists": {"/nyaa?t=tvsearch&q=Frieren&season=1&ep=2&cat=5070&apikey=k", map[Reader]time.Time{}, true, 0},
		"no tracker":              {"/?t=search&cat=5070&apikey=k", map[Reader]time.Time{}, true, 0},
		"a wrong key":             {"/nyaa?t=search&cat=5070&apikey=wrong", map[Reader]time.Time{}, false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := NewFacts()
			ix := freshNyaaIndexer(t, &Config{Facts: f, Now: func() time.Time { return at }}, nil)
			ix.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, tc.target, nil))
			if got := f.LastReads(); !maps.Equal(got, tc.reads) {
				t.Errorf("last reads = %v, want %v", got, tc.reads)
			}
			if got, used := f.LastUses()[envKeyID]; used != tc.used || used && !got.Equal(at) {
				t.Errorf("last use = %v, %t, want used %t", got, used, tc.used)
			}
			if n, _ := f.Refused(); n != tc.refused {
				t.Errorf("refused = %d, want %d", n, tc.refused)
			}
		})
	}

	t.Run("a feed with no snapshot is no read", func(t *testing.T) {
		f := NewFacts()
		ix := New(&Config{Keys: envKey("k"), Facts: f, Feed: &Feed{}, NyaaTorznabURL: "http://prowlarr/1/api"}, nil, nil)
		ix.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/nyaa?t=search&cat=5070&apikey=k", nil))
		if got := f.LastReads(); len(got) != 0 {
			t.Errorf("last reads = %v, want none", got)
		}
	})
}

// TestFactsKeepTheLatest: requests that end in another order than they began
// never move a time back.
func TestFactsKeepTheLatest(t *testing.T) {
	f, late := NewFacts(), time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	r := Reader{Class: ClassTV, KeyID: 1}
	for _, at := range []time.Time{late, late.Add(-time.Minute)} {
		f.use(1, at)
		f.read(r, at)
		f.refuse(at)
		f.cut(at)
	}
	n, refused := f.Refused()
	if !f.LastUses()[1].Equal(late) || !f.LastReads()[r].Equal(late) || !refused.Equal(late) || n != 2 || f.CutLately(late.Add(24*time.Hour-time.Second)) != true {
		t.Errorf("after an earlier request ended last: use %v, read %v, refused %d at %v", f.LastUses()[1], f.LastReads()[r], n, refused)
	}
}

// TestFactsBrokenAnswer: an arr that went away before the feed was written
// has read nothing.
func TestFactsBrokenAnswer(t *testing.T) {
	f := NewFacts()
	ix := freshNyaaIndexer(t, &Config{Facts: f}, nil)
	ix.Handler().ServeHTTP(brokenWriter{httptest.NewRecorder()}, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&cat=5070&apikey=k", nil))
	if got := f.LastReads(); len(got) != 0 {
		t.Errorf("last reads = %v, want none", got)
	}
}

type brokenWriter struct{ *httptest.ResponseRecorder }

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("the client went away") }

func (brokenWriter) WriteString(string) (int, error) { return 0, errors.New("the client went away") }

// TestFactsCutAnswer: an answer that left items out counts for a day.
func TestFactsCutAnswer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed")
	feed := make([]journalItem, 500)
	now := time.Now().UTC()
	for i := range feed {
		id := strconv.Itoa(i + 1)
		feed[i] = journalItem{Title: strings.Repeat("&", maxPersistedFieldBytes), GUID: "https://nyaa.si/view/" + id, PubDate: now, Key: "nyaa:" + id, FirstSeen: now}
	}
	writeSnapshotFile(t, path, &snapshot{Owners: owns(), Published: map[string]bool{}, NyaaFeed: feed})
	f := NewFacts()
	ix := warmedIndexer(&Config{Keys: envKey("k"), Facts: f, Feed: storeAt(t, path).feed, NyaaTorznabURL: "http://prowlarr/1/api", Now: func() time.Time { return now }}, nil, nil)
	ix.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/nyaa?t=search&apikey=k&limit=1000", nil))
	if !f.CutLately(now.Add(24*time.Hour-time.Second)) || f.CutLately(now.Add(24*time.Hour)) {
		t.Errorf("cut within the day = %t, a day later = %t, want true, false", f.CutLately(now.Add(24*time.Hour-time.Second)), f.CutLately(now.Add(24*time.Hour)))
	}
	if f.RefusedLately(now) {
		t.Error("a cut answer reads as a refused request")
	}
}

func TestFactsRefused(t *testing.T) {
	f, at := NewFacts(), time.Date(2026, 12, 28, 4, 0, 0, 0, time.UTC)
	if f.RefusedLately(at) {
		t.Error("RefusedLately before any request = true")
	}
	f.refuse(at)
	f.refuse(at.Add(time.Hour))
	if n, last := f.Refused(); n != 2 || !last.Equal(at.Add(time.Hour)) {
		t.Errorf("Refused = %d, %v, want 2 with the later time", n, last)
	}
	if !f.RefusedLately(at.Add(25*time.Hour-time.Second)) || f.RefusedLately(at.Add(25*time.Hour)) {
		t.Error("the last refusal does not count for exactly a day")
	}
}

// TestFactsNil: with no facts the feed serves and nothing is told.
func TestFactsNil(t *testing.T) {
	ix := freshNyaaIndexer(t, &Config{}, nil)
	rec := httptest.NewRecorder()
	ix.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nyaa?t=tvsearch&cat=5070&apikey=k", nil))
	if rec.Code != http.StatusOK || ix.facts.LastReads() != nil {
		t.Errorf("a read with no facts = %d, %v, want 200 and none", rec.Code, ix.facts.LastReads())
	}
}

// TestRequestLineAtDebug pins the request line's level.
func TestRequestLineAtDebug(t *testing.T) {
	for name, query := range map[string]string{"caps": "t=caps", "rss": "cat=5070", "search": "t=tvsearch&q=Frieren"} {
		t.Run(name, func(t *testing.T) {
			log, rec := capture.New()
			ix := freshNyaaIndexer(t, &Config{}, log)
			if _, code := serveRaw(ix, "/nyaa", query); code != http.StatusOK {
				t.Fatalf("GET /nyaa?%s = %d, want 200", query, code)
			}
			var debug, other int
			for _, r := range rec.Records() {
				if r.Message != "indexer request" {
					continue
				}
				if r.Level == slog.LevelDebug {
					debug++
				} else {
					other++
				}
			}
			if debug != 1 || other != 0 {
				t.Errorf("indexer request lines: %d at DEBUG, %d at another level; want one at DEBUG", debug, other)
			}
		})
	}
}
