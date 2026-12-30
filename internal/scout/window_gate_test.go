package scout

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// noCount in a test server's totals sends a response with no totalItems.
const noCount = math.MinInt

// windowRecords renders n PocketBase entry records with AniList ids from first.
func windowRecords(first, n int) string {
	items := make([]string, n)
	for i := range items {
		id := first + i
		items[i] = fmt.Sprintf(`{"alID":%d,"id":"rec%06d","created":"2026-01-02 03:04:05.000Z","expand":{"trs":[]}}`, id, id)
	}
	return strings.Join(items, ",")
}

// TestTheFeedTakesOnlyAWindowOneResponseDeliveredWhole drives a changed tick
// through the real SeaDex client over a test server: response n reports
// totals[n-1] (the records after its cursor, as PocketBase counts a keyset
// filter; noCount sends none) and delivers chunks[n-1] records. The feed takes
// the window, and the held catalogue gains it, only when one response counted
// exactly the records it delivered (seadexapi.Window.Whole), whatever the probe
// counted; any other window leaves both as they are with one WARN, and the tick
// still completes its scoped comparison.
func TestTheFeedTakesOnlyAWindowOneResponseDeliveredWhole(t *testing.T) {
	const first = 5001
	page := seadexapi.MaxWindowEntries
	tests := map[string]struct {
		probe          int
		totals, chunks []int
		taken          bool
	}{
		"one response, every counted record":     {probe: 2, totals: []int{2}, chunks: []int{2}, taken: true},
		"one more than the probe, all delivered": {probe: 1, totals: []int{2}, chunks: []int{2}, taken: true},
		// The delivered count equals the probe's, but the response that
		// delivered it counted one more.
		"a shortfall the probe's count hides":         {probe: 2, totals: []int{3}, chunks: []int{2}},
		"a response with no count":                    {probe: 2, totals: []int{noCount}, chunks: []int{2}},
		"an empty response with no count":             {probe: 1, totals: []int{noCount}, chunks: []int{0}},
		"a response with a negative count":            {probe: 1, totals: []int{-1}, chunks: []int{1}},
		"one full page, counted whole":                {probe: page, totals: []int{page}, chunks: []int{page}, taken: true},
		"one below a page at the probe, a page whole": {probe: page - 1, totals: []int{page}, chunks: []int{page}, taken: true},
		// Each count holds after its own cursor, yet two responses are not one view.
		"two responses whose counts add up":                {probe: page - 1, totals: []int{page + 1, 1}, chunks: []int{page, 1}},
		"two responses, one more counted after the cursor": {probe: page - 1, totals: []int{page + 1, 2}, chunks: []int{page, 1}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var reqs, next int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if reqs >= len(tc.chunks) {
					t.Errorf("window request %d, want at most %d", reqs+1, len(tc.chunks))
					fmt.Fprint(w, `{"totalItems":0,"totalPages":1,"items":[]}`)
					return
				}
				n := tc.chunks[reqs]
				count := fmt.Sprintf(`"totalItems":%d,`, tc.totals[reqs])
				if tc.totals[reqs] == noCount {
					count = ""
				}
				fmt.Fprintf(w, `{%s"totalPages":%d,"items":[%s]}`, count, len(tc.chunks), windowRecords(first+next, n))
				reqs++
				next += n
			}))
			defer server.Close()
			logger, recorder := capture.New()
			client := seadexapi.NewClient(server.Client(), server.URL, seadexapi.WithLogger(logger), seadexapi.WithPageDelay(0))
			sea := &fakeSeaDex{
				entries:  seadexFrierenEntry(),
				countFn:  func(context.Context, time.Time) (int, error) { return tc.probe, nil },
				windowFn: client.FetchWindow,
			}
			feed := &fakeFeed{}
			s, _ := newTickScout(logger, sea, feed, nil, 96)
			s.Cycle(t.Context())
			s.Cycle(t.Context())
			if reqs != len(tc.chunks) {
				t.Fatalf("window requests = %d, want %d: the tick did not fetch the window", reqs, len(tc.chunks))
			}
			want := []int{frierenAniListID}
			wantQuick := 0
			if tc.taken {
				wantQuick = 1
				for i := range next {
					want = append(want, first+i)
				}
			}
			if feed.quickCalls != wantQuick {
				t.Errorf("quick passes = %d, want %d", feed.quickCalls, wantQuick)
			}
			got := catalogueIDs(t, s.cat)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("catalogue holds %d entries, want %d (taken %v)", len(got), len(want), tc.taken)
			}
			warned := recorder.CountExact("seadex change window not delivered whole by one response; feed left as it is")
			if warned != 1-wantQuick {
				t.Errorf("window-not-whole WARN = %d, want %d", warned, 1-wantQuick)
			}
			if n := recorder.CountExact("tick complete"); n != 1 {
				t.Errorf("'tick complete' = %d, want 1", n)
			}
		})
	}
}

// TestAWindowMissingAWarnLeavesTheRealFeedAsItIs: entry 101 lists bytes H as
// nyaa:301, new entry 102 lists them as nyaa:309, and a curator tags 101's
// release broken (a WARN here) after the window's first response passed 101.
// Its two responses' counts add up, yet the real client and writer do not take
// the split window, and feed.json stays as it was. The next window, one
// response with the tag and an unrelated 103, serves 103 and not H. In the
// premise case one whole response with 101 untagged journals H.
func TestAWindowMissingAWarnLeavesTheRealFeedAsItIs(t *testing.T) {
	hash := strings.Repeat("5", 40)
	record := func(alID int, id string, tor seadex.Torrent) string {
		trs, err := json.Marshal([]seadex.Torrent{tor})
		if err != nil {
			t.Fatalf("encode torrents: %v", err)
		}
		return fmt.Sprintf(`{"alID":%d,"id":%q,"created":"2026-01-02 03:04:05.000Z","expand":{"trs":%s}}`, alID, id, trs)
	}
	untagged := record(101, "rec000101", oneScopeTorrent(301, hash))
	tagged := record(101, "rec000101", oneScopeTorrent(301, hash, "broken"))
	again := record(102, "rec009102", oneScopeTorrent(309, hash))
	other := record(103, "rec009103", oneScopeTorrent(310, strings.Repeat("6", 40)))
	page := seadexapi.MaxWindowEntries
	for name, split := range map[string]bool{"split": true, "taken": false} {
		t.Run(name, func(t *testing.T) {
			var responses []string
			if split {
				responses = []string{
					fmt.Sprintf(`{"totalItems":%d,"totalPages":2,"items":[%s,%s]}`, page+1, untagged, windowRecords(5001, page-1)),
					fmt.Sprintf(`{"totalItems":1,"totalPages":1,"items":[%s]}`, again),
				}
			} else {
				responses = []string{fmt.Sprintf(`{"totalItems":2,"totalPages":1,"items":[%s,%s]}`, untagged, again)}
			}
			responses = append(responses, fmt.Sprintf(`{"totalItems":3,"totalPages":1,"items":[%s,%s,%s]}`, tagged, again, other))
			var reqs int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if reqs >= len(responses) {
					t.Errorf("window request %d, want at most %d", reqs+1, len(responses))
					fmt.Fprint(w, `{"totalItems":0,"totalPages":1,"items":[]}`)
					return
				}
				fmt.Fprint(w, responses[reqs])
				reqs++
			}))
			defer server.Close()
			client := seadexapi.NewClient(server.Client(), server.URL, seadexapi.WithPageDelay(0))
			path := filepath.Join(t.TempDir(), "feed.json")
			writer := indexer.NewFeedWriter(&indexer.FeedWriterConfig{
				Path:           path,
				TagFilter:      tagfilter.New(map[string][]tagfilter.Surface{"broken": {tagfilter.SurfaceFeed}}),
				NyaaTorznabURL: "http://prowlarr/1/api",
			}, nil, nil)
			sea := &fakeSeaDex{
				entries:  seadexFrierenEntry(),
				countFn:  func(context.Context, time.Time) (int, error) { return 3, nil },
				windowFn: client.FetchWindow,
			}
			s, store := newTickScout(scoutTestLogger(), sea, writer, nil, 96)
			for alID := 101; alID <= 103; alID++ {
				store.st.Mapping.Records = append(store.st.Mapping.Records, mapping.Record{AniListID: alID, TvdbID: 400 + alID, SeasonTvdb: 1})
			}
			if !s.Cycle(t.Context()) {
				t.Fatal("reconcile unhealthy")
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the reconcile's snapshot: %v", err)
			}
			s.Cycle(t.Context())
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the tick's snapshot: %v", err)
			}
			first := readTickFeed(t, path)
			if keys := first.keys(); !split {
				if !slices.Contains(keys, "nyaa:301") && !slices.Contains(keys, "nyaa:309") {
					t.Fatalf("feed after a whole untagged window = %v, want H journaled (the fixture's premise)", keys)
				}
				return
			}
			if string(after) != string(before) {
				t.Errorf("a split window changed feed.json:\nbefore %s\nafter  %s", before, after)
			}
			s.Cycle(t.Context())
			final := readTickFeed(t, path)
			keys := final.keys()
			if slices.Contains(keys, "nyaa:301") || slices.Contains(keys, "nyaa:309") {
				t.Errorf("feed after the whole window = %v, want H warned and unserved", keys)
			}
			if !slices.Contains(keys, "nyaa:310") {
				t.Errorf("feed after the whole window = %v, want nyaa:310 journaled (the window was taken)", keys)
			}
		})
	}
}
