package seadexapi

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

func warnings(rec *capture.Recorder) int {
	n := 0
	for _, r := range rec.Records() {
		if r.Level >= slog.LevelWarn {
			n++
		}
	}
	return n
}

// idRecord renders one entries record for AniList id al with a keyset pair
// ordered by seq.
func idRecord(al, seq int) string {
	return fmt.Sprintf(`{"alID":%d,"id":"rec%06d","created":"2026-01-02 03:04:05.000Z","expand":{"trs":[]}}`, al, seq)
}

// TestFetchIDsRequestContract pins the wire filter literally, as the window
// test does: the ids are one parenthesised disjunction, sorted and deduplicated,
// and Since is ignored outside FetchWindow.
func TestFetchIDsRequestContract(t *testing.T) {
	var filters []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		filters = append(filters, q.Get("filter"))
		if got := q.Get("sort"); got != "created,id" {
			t.Errorf("sort query = %q, want created,id", got)
		}
		if got := q.Get("perPage"); got != strconv.Itoa(perPage) {
			t.Errorf("perPage query = %q, want %d", got, perPage)
		}
		if got := q.Get("expand"); got != "trs" {
			t.Errorf("expand query = %q, want trs", got)
		}
		fmt.Fprintf(w, `{"totalItems":2,"totalPages":1,"items":[%s,%s]}`, idRecord(7, 1), idRecord(154587, 2))
	}))
	defer server.Close()

	ids := []int{154587, 7, 154587}
	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(),
		Options{Mode: FetchIDs, AniListIDs: ids, Since: windowSince})
	if err != nil {
		t.Fatalf("FetchEntries returned error: %v", err)
	}
	if len(entries) != 2 || entries[0].AniListID != 7 || entries[1].AniListID != 154587 {
		t.Errorf("entries = %+v, want AniList ids 7 and 154587", entries)
	}
	if len(filters) != 1 {
		t.Fatalf("requests = %d, want 1", len(filters))
	}
	if want := `(alID=7||alID=154587)`; filters[0] != want {
		t.Errorf("filter = %q, want exactly %q", filters[0], want)
	}
	if ids[0] != 154587 || ids[1] != 7 || ids[2] != 154587 {
		t.Errorf("caller's AniListIDs = %v, want it left as passed", ids)
	}
}

// TestFetchIDsAfterACursor pins the conjunct order a second chunk would carry:
// the keyset clause first, then the id disjunction, ANDed.
func TestFetchIDsAfterACursor(t *testing.T) {
	cur := cursor{created: "2026-01-02 03:04:05.000Z", id: "rec000001"}
	got := joinFilters(cur, Options{Mode: FetchIDs, AniListIDs: []int{3, 9}})
	want := `(created>"2026-01-02 03:04:05.000Z"||(created="2026-01-02 03:04:05.000Z"&&id>"rec000001"))&&(alID=3||alID=9)`
	if got != want {
		t.Errorf("joinFilters = %q, want %q", got, want)
	}
}

// TestFetchOtherModesSendNoIDConjunct: AniListIDs set on a full or window
// fetch must not narrow it, or a reconcile would drop the rest of the catalogue.
func TestFetchOtherModesSendNoIDConjunct(t *testing.T) {
	var filters []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		filters = append(filters, r.URL.Query().Get("filter"))
		fmt.Fprintf(w, `{"totalItems":1,"totalPages":1,"items":[%s]}`, keysetRecords(1, 1))
	}))
	defer server.Close()

	client := NewClient(server.Client(), server.URL)
	if _, err := client.FetchEntries(t.Context(), Options{AniListIDs: []int{1}}); err != nil {
		t.Fatalf("full FetchEntries returned error: %v", err)
	}
	if _, err := client.FetchEntries(t.Context(), Options{Mode: FetchWindow, Since: windowSince, AniListIDs: []int{1}}); err != nil {
		t.Fatalf("window FetchEntries returned error: %v", err)
	}
	if len(filters) != 2 {
		t.Fatalf("requests = %d, want 2", len(filters))
	}
	if filters[0] != "" {
		t.Errorf("full filter = %q, want empty", filters[0])
	}
	if filters[1] != wantWindowFilter {
		t.Errorf("window filter = %q, want %q", filters[1], wantWindowFilter)
	}
}

// TestFetchIDsEmptyResultSucceeds: an entry SeaDex no longer lists is an
// answer, while the same response fails a full walk.
func TestFetchIDsEmptyResultSucceeds(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"totalItems":0,"totalPages":0,"items":[]}`)
	}))
	defer server.Close()

	logger, recorder := capture.New()
	client := NewClient(server.Client(), server.URL, WithLogger(logger))
	entries, err := client.FetchEntries(t.Context(), Options{Mode: FetchIDs, AniListIDs: []int{42}})
	if err != nil {
		t.Fatalf("FetchEntries returned error: %v, want an empty answer", err)
	}
	if len(entries) != 0 {
		t.Errorf("entries = %d, want 0", len(entries))
	}
	if n := warnings(recorder); n != 0 {
		t.Errorf("an empty id fetch logged %d warnings, want none", n)
	}
	if _, err := client.FetchEntries(t.Context(), Options{}); err == nil {
		t.Error("full FetchEntries accepted an empty catalogue")
	}
}

// TestFetchIDsDoesNotTouchTheShrinkBaseline: an id fetch is not a catalogue,
// so a full walk after it compares against the previous full walk.
func TestFetchIDsDoesNotTouchTheShrinkBaseline(t *testing.T) {
	const fullCount = 8
	var idMode bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if idMode {
			fmt.Fprintf(w, `{"totalItems":1,"totalPages":1,"items":[%s]}`, keysetRecords(1, 1))
			return
		}
		fmt.Fprintf(w, `{"totalItems":%d,"totalPages":1,"items":[%s]}`, fullCount, keysetRecords(1, fullCount))
	}))
	defer server.Close()

	logger, recorder := capture.New()
	client := NewClient(server.Client(), server.URL, WithLogger(logger))
	if _, err := client.FetchEntries(t.Context(), Options{}); err != nil {
		t.Fatalf("first full fetch: %v", err)
	}
	idMode = true
	if _, err := client.FetchEntries(t.Context(), Options{Mode: FetchIDs, AniListIDs: []int{1}}); err != nil {
		t.Fatalf("id fetch: %v", err)
	}
	idMode = false
	if _, err := client.FetchEntries(t.Context(), Options{}); err != nil {
		t.Fatalf("second full fetch: %v", err)
	}
	if n := warnings(recorder); n != 0 {
		t.Errorf("logged %d warnings, want none (no shrink, no mismatch)", n)
	}
}

// TestFetchIDsRejectsBadOptions: each refusal comes before any request, since
// an empty set would render no filter and walk the whole catalogue unguarded.
func TestFetchIDsRejectsBadOptions(t *testing.T) {
	tooMany := make([]int, maxFetchIDs+1)
	for i := range tooMany {
		tooMany[i] = i + 1
	}
	tests := map[string]struct {
		ids  []int
		want string
	}{
		"no ids":       {ids: nil, want: "FetchIDs needs at least one AniList id"},
		"zero id":      {ids: []int{5, 0}, want: "invalid AniList id 0"},
		"negative id":  {ids: []int{-3}, want: "invalid AniList id -3"},
		"too many ids": {ids: tooMany, want: fmt.Sprintf("at most %d AniList ids", maxFetchIDs)},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var reqs int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reqs++
				fmt.Fprintf(w, `{"totalItems":1,"totalPages":1,"items":[%s]}`, keysetRecords(1, 1))
			}))
			defer server.Close()

			entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(),
				Options{Mode: FetchIDs, AniListIDs: tc.ids})
			if err == nil {
				t.Fatalf("FetchEntries = %d entries, want a refusal", len(entries))
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.want)
			}
			if reqs != 0 {
				t.Errorf("requests = %d, want 0", reqs)
			}
		})
	}
}

// TestFetchIDsAcceptsMaxFetchIDs is the boundary's other side.
func TestFetchIDsAcceptsMaxFetchIDs(t *testing.T) {
	ids := make([]int, maxFetchIDs)
	for i := range ids {
		ids[i] = i + 1
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"totalItems":0,"totalPages":0,"items":[]}`)
	}))
	defer server.Close()

	if _, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(),
		Options{Mode: FetchIDs, AniListIDs: ids}); err != nil {
		t.Errorf("FetchEntries with %d ids returned error: %v", maxFetchIDs, err)
	}
}

// TestFetchIDsFilterFitsPocketBaseLimits: PocketBase refuses a filter over
// 3500 bytes or 200 expressions (tools/search MaxFilterLength and
// DefaultFilterExprLimit, https://github.com/pocketbase/pocketbase/blob/master/tools/search/provider.go).
// The worst case is maxFetchIDs seven-digit ids behind the longest cursor.
func TestFetchIDsFilterFitsPocketBaseLimits(t *testing.T) {
	ids := make([]int, maxFetchIDs)
	for i := range ids {
		ids[i] = 9_000_000 + i
	}
	longest := strings.Repeat("a", maxCursorValueBytes)
	filter := joinFilters(cursor{created: longest, id: longest}, Options{Mode: FetchIDs, AniListIDs: ids})
	if len(filter) > 3500 {
		t.Errorf("filter is %d bytes, want at most 3500", len(filter))
	}
	exprs := strings.Count(filter, "=") + strings.Count(filter, ">")
	if exprs > 200 {
		t.Errorf("filter holds %d comparisons, want at most 200", exprs)
	}
}

// TestFetchIDsKeepsStructuralGuards: an id fetch is judged on the wire answer
// as strictly as a full walk, plus two guards only its filter makes possible.
func TestFetchIDsKeepsStructuralGuards(t *testing.T) {
	tests := map[string]struct {
		body string
		want string
	}{
		"non-positive AniList ID": {
			body: `{"totalItems":1,"totalPages":1,"items":[{"alID":0,"id":"rec000001","created":"2026-01-02 03:04:05.000Z"}]}`,
			want: "page 1 item 1 has invalid AniList ID 0",
		},
		"repeated AniList ID": {
			body: fmt.Sprintf(`{"totalItems":2,"totalPages":1,"items":[%s,%s]}`, idRecord(7, 1), idRecord(7, 2)),
			want: "page 1 repeats AniList ID 7",
		},
		"entry outside the asked ids": {
			body: fmt.Sprintf(`{"totalItems":2,"totalPages":1,"items":[%s,%s]}`, idRecord(7, 1), idRecord(8, 2)),
			want: "page 1 item 2 has AniList ID 8, which the fetch did not ask for",
		},
		"unusable cursor": {
			body: `{"totalItems":1,"totalPages":1,"items":[{"alID":7,"created":"2026-01-02 03:04:05.000Z"}]}`,
			want: "carries no usable keyset cursor",
		},
		"disordered records": {
			body: fmt.Sprintf(`{"totalItems":2,"totalPages":1,"items":[%s,%s]}`, idRecord(7, 2), idRecord(9, 1)),
			want: "keyset cursor did not advance",
		},
		"total that cannot fit the pages": {
			body: fmt.Sprintf(`{"totalItems":%d,"totalPages":1,"items":[%s]}`, perPage+1, idRecord(7, 1)),
			want: "cannot fit the reported",
		},
		"fewer entries than reported": {
			body: fmt.Sprintf(`{"totalItems":2,"totalPages":1,"items":[%s]}`, idRecord(7, 1)),
			want: "delivered 1 of the 2 entries it reported",
		},
		"more entries than reported": {
			body: fmt.Sprintf(`{"totalItems":1,"totalPages":1,"items":[%s,%s]}`, idRecord(7, 1), idRecord(9, 2)),
			want: "delivered 2 of the 1 entries it reported",
		},
		"too many torrents on an entry": {
			body: `{"totalItems":1,"totalPages":1,"items":[{"alID":7,"id":"rec000001","created":"2026-01-02 03:04:05.000Z","expand":{"trs":[` +
				repeatJSON(`{}`, maxTorrentsPerEntry+1) + `]}}]}`,
			want: "torrents per entry",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			logger, _ := capture.New()
			entries, err := NewClient(server.Client(), server.URL, WithLogger(logger)).FetchEntries(t.Context(),
				Options{Mode: FetchIDs, AniListIDs: []int{7, 9}})
			if err == nil {
				t.Fatalf("FetchEntries = %d entries, want a structural refusal", len(entries))
			}
			if entries != nil {
				t.Errorf("entries = %d items, want nil", len(entries))
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}
