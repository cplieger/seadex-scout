package scout

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
)

// windowRecords renders n PocketBase entry records with AniList ids from first.
func windowRecords(first, n int) string {
	items := make([]string, n)
	for i := range items {
		id := first + i
		items[i] = fmt.Sprintf(`{"alID":%d,"id":"rec%06d","created":"2026-01-02 03:04:05.000Z","expand":{"trs":[]}}`, id, id)
	}
	return strings.Join(items, ",")
}

// TestTheFeedTakesOnlyAWindowTheClientFoundComplete drives a changed tick through
// the real SeaDex client over a test server: response n reports totals[n-1] (the
// records after its cursor, as PocketBase counts a keyset filter) and delivers
// chunks[n-1] records. The feed takes the window, and the held catalogue gains it,
// only when the client finds it complete (seadexapi.Window.Complete), whatever the
// probe counted; an incomplete window leaves both as they are with one WARN, and
// the tick still completes its scoped comparison.
func TestTheFeedTakesOnlyAWindowTheClientFoundComplete(t *testing.T) {
	const first = 5001
	page := seadexapi.MaxWindowEntries
	tests := map[string]struct {
		probe          int
		totals, chunks []int
		taken          bool
	}{
		// Round 2 finding 1: the delivered count equals the probe's, but the
		// response that delivered it counted one more.
		"a shortfall the probe's count hides":    {probe: 2, totals: []int{3}, chunks: []int{2}},
		"one more than the probe, all delivered": {probe: 1, totals: []int{2}, chunks: []int{2}, taken: true},
		"two chunks, the last one counted":       {probe: page - 1, totals: []int{page + 1, 1}, chunks: []int{page, 1}, taken: true},
		"two chunks, one more counted after the cursor": {
			probe: page - 1, totals: []int{page + 1, 2}, chunks: []int{page, 1},
		},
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
				fmt.Fprintf(w, `{"totalItems":%d,"totalPages":%d,"items":[%s]}`, tc.totals[reqs], len(tc.chunks), windowRecords(first+next, n))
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
			warned := recorder.CountExact("seadex change window incomplete; feed left as it is until a complete window")
			if warned != 1-wantQuick {
				t.Errorf("incomplete-window WARN = %d, want %d", warned, 1-wantQuick)
			}
			if n := recorder.CountExact("tick complete"); n != 1 {
				t.Errorf("'tick complete' = %d, want 1", n)
			}
		})
	}
}
