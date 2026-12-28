package seadexapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// repeatJSON joins n copies of one JSON element with commas, for building
// hostile-cardinality array bodies.
func repeatJSON(elem string, n int) string {
	elems := make([]string, n)
	for i := range elems {
		elems[i] = elem
	}
	return strings.Join(elems, ",")
}

// keysetCursorItem renders one entries record carrying a unique (created, id)
// pair - the immutable keyset the walk pages on - with the given trs
// cardinality, so a repeated hostile chunk body still advances the cursor
// instead of tripping the no-progress guard. Its id sorts after every id
// distinctFillerItems hands the same chunk, because the walk validates a chunk's
// whole keyset sequence and the cursor record must be its LAST key, and before
// the next chunk's ids. Its alID is unique per seq too, since FetchEntries
// requires one positive, unique AniList ID per entry across the whole walk.
func keysetCursorItem(seq, torrents int) string {
	return fmt.Sprintf(`{"alID":%d,"id":%q,"created":"2026-01-02 03:04:05.000Z","expand":{"trs":[%s]}}`,
		(seq+1)*perPage, keysetID(seq, perPage), repeatJSON(`{}`, torrents))
}

// keysetID renders the chunk-scoped, strictly increasing keyset id the walk's
// sequence validation requires: chunk-major then record-minor, zero-padded so
// the byte ordering the client compares matches the numeric one.
func keysetID(seq, index int) string {
	return fmt.Sprintf("rec%04d%06d", seq, index)
}

// distinctFillerItems joins count entries records with per-chunk-unique
// positive alIDs, strictly increasing keyset ids, and the given trs
// cardinality, for hostile-cardinality chunk
// bodies that must still satisfy the catalogue's primary-key invariant (one
// positive, unique AniList ID per entry) and the keyset sequence the walk
// validates, so a cap assertion is not preempted by validatePageIdentities or
// the cursor guard.
func distinctFillerItems(seq, count, torrents int) string {
	trs := repeatJSON(`{}`, torrents)
	elems := make([]string, count)
	for i := range elems {
		elems[i] = fmt.Sprintf(`{"alID":%d,"id":%q,"created":"2026-01-02 03:04:05.000Z","expand":{"trs":[%s]}}`,
			seq*perPage+i+1, keysetID(seq, i), trs)
	}
	return strings.Join(elems, ",")
}

// fetchHostilePage serves one fixed page body and asserts FetchEntries rejects
// it with a nil slice and an error that names label and reaches want.
func fetchHostilePage(t *testing.T, page, label string, want error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
	if err == nil {
		t.Fatalf("FetchEntries returned nil error, want errors.Is %v", want)
	}
	if entries != nil {
		t.Errorf("entries = %d items, want nil on cap error", len(entries))
	}
	if !errors.Is(err, want) {
		t.Errorf("FetchEntries() error = %v, want errors.Is %v", err, want)
	}
	if !strings.Contains(err.Error(), label) {
		t.Errorf("FetchEntries() error = %q, want it to name %q", err.Error(), label)
	}
}

// TestFetchEntriesDecodeCardinalityCapsError pins the decode-layer allocation
// bounds json.Unmarshal could not provide: hostile array cardinality (a page
// stuffing more than the requested perPage items, or one item amplifying
// through its nested torrents/files/tags arrays) must be rejected DURING the
// bounded decode - before allocation scales with the hostile input - with an
// error and a nil slice. The "many tiny items" and "one item with an oversized
// nested files array" cases are the two amplification shapes the wire-size cap
// alone cannot stop.
func TestFetchEntriesDecodeCardinalityCapsError(t *testing.T) {
	tests := []struct {
		want  error
		name  string
		page  string
		label string
	}{
		{
			name: "many tiny items exceed perPage",
			page: `{"totalPages":1,"items":[` +
				repeatJSON(`{"alID":1,"expand":{"trs":[]}}`, perPage+1) + `]}`,
			label: "page items",
			want:  jsonx.ErrArrayCap,
		},
		{
			name: "oversized torrents array in one item",
			page: `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[` +
				repeatJSON(`{}`, maxTorrentsPerEntry+1) + `]}}]}`,
			label: "torrents per entry",
			want:  jsonx.ErrArrayCap,
		},
		{
			name: "oversized nested files array in one torrent",
			page: `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[{"files":[` +
				repeatJSON(`{}`, maxFilesPerTorrent+1) + `]}]}}]}`,
			label: "files per torrent",
			want:  jsonx.ErrArrayCap,
		},
		{
			name: "oversized tags array in one torrent",
			page: `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[{"tags":[` +
				repeatJSON(`""`, maxTagsPerTorrent+1) + `]}]}}]}`,
			label: "tags per torrent",
			want:  jsonx.ErrArrayCap,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fetchHostilePage(t, tc.page, tc.label, tc.want)
		})
	}
}

// TestDecodePageElementBudgetErrors pins the aggregate element budget: the
// per-parent cardinality caps compose multiplicatively (perPage x torrents x
// files/tags), so a page of minimal elements staying under every per-parent
// cap could still decode into hundreds of MB. The decoder must abort once the
// TOTAL decoded array elements cross maxPageElements, before the remainder is
// materialized.
func TestDecodePageElementBudgetErrors(t *testing.T) {
	// 40 items x 512 torrents x 60 tags = 1+512+30720 elements per item,
	// 1,249,320 total: over the 250K budget while every per-parent cap holds.
	torrent := `{"tags":[` + repeatJSON(`""`, 60) + `]}`
	item := `{"alID":1,"expand":{"trs":[` + repeatJSON(torrent, 512) + `]}}`
	page := `{"totalPages":1,"items":[` + repeatJSON(item, 40) + `]}`

	_, _, err := decodePage([]byte(page), maxPageElements)
	if err == nil {
		t.Fatal("decodePage returned nil error, want element-budget error")
	}
	if !errors.Is(err, jsonx.ErrElementBudget) {
		t.Errorf("error = %v, want errors.Is %v", err, jsonx.ErrElementBudget)
	}
}

// TestFetchEntriesCumulativeElementCapErrors pins the fetch-wide element
// budget the per-page cap cannot cover: chunks each individually below
// maxPageElements (and far under the cumulative byte cap) still accumulate
// retained decoded entries across the whole fetch, so their combined element
// count must trip maxTotalElements with errCumulativeElements and a nil slice
// - before the excess chunk's elements are materialized - instead of
// amplifying dozens of compact chunks into decoded slice backing arrays that
// OOM-kill the deployment container.
func TestFetchEntriesCumulativeElementCapErrors(t *testing.T) {
	// perPage items x (1 + 399 torrents) = 200,000 elements per chunk: under
	// the 250K per-chunk budget, over the 500K fetch-wide budget on chunk 3.
	// Each chunk is ~0.6 MB, so the byte caps never fire first. Every chunk is
	// FULL (perPage records) so the keyset walk continues, and its last record
	// carries a fresh cursor so the walk advances.
	const torrents = 399
	var reqs int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqs++
		fmt.Fprintf(w, `{"totalPages":3,"items":[%s,%s]}`,
			distinctFillerItems(reqs, perPage-1, torrents), keysetCursorItem(reqs, torrents))
	}))
	defer server.Close()

	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
	if !errors.Is(err, errCumulativeElements) {
		t.Fatalf("FetchEntries error = %v, want errCumulativeElements", err)
	}
	if entries != nil {
		t.Fatalf("entries = %d items, want nil on cap error", len(entries))
	}
}

// TestFetchEntriesByteCapErrors pins the cumulative-byte bound the entry cap
// cannot cover: pages holding FEW but HUGE items (far under the entry-count
// cap, each page under the per-page byte cap) must trip the total-byte cap
// (maxTotalBytes) with an error and a nil slice, instead of accumulating up to
// maxPages*maxPageBytes of memory. The bulk rides an unknown JSON field so the
// test itself stays cheap on retained memory while len(body) is what counts.
func TestFetchEntriesByteCapErrors(t *testing.T) {
	// One chunk just under the per-page cap; the cumulative cap trips after
	// ceil(maxTotalBytes/chunkSize) chunks, well before maxPages. Each chunk is
	// FULL (perPage records) so the keyset walk continues, with a fresh cursor
	// record at its tail.
	const padSize = 47 << 20
	pad := strings.Repeat("x", padSize)
	var reqs int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqs++
		fmt.Fprintf(w, `{"totalPages":200,"items":[%s,%s],"pad":"%s"}`,
			distinctFillerItems(reqs, perPage-1, 0), keysetCursorItem(reqs, 0), pad)
	}))
	defer server.Close()

	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
	if err == nil {
		t.Fatal("FetchEntries returned nil error, want byte-cap error")
	}
	if entries != nil {
		t.Errorf("entries = %d items, want nil on cap error", len(entries))
	}
	if !strings.Contains(err.Error(), "cumulative page bytes exceeded cap") {
		t.Errorf("error = %q, want cumulative-byte-cap context", err.Error())
	}
}

// TestFetchAndAppendExhaustedByteBudgetErrors pins the pre-fetch budget gate:
// once the cumulative byte budget is spent (tot.bytes == maxTotalBytes), the
// next fetchAndAppend must return errCumulativeBytes WITHOUT dialing the
// upstream (the base URL here is unroutable, so any request attempt fails the
// test with a different error) and without touching the accumulated entries.
func TestFetchAndAppendExhaustedByteBudgetErrors(t *testing.T) {
	c := NewClient(&http.Client{}, "http://unreachable.invalid")
	tot := fetchTotals{bytes: maxTotalBytes}
	all := []seadex.Entry{{AniListID: 1}}
	var cur cursor

	out, done, err := c.fetchAndAppend(t.Context(), 3, all, &tot, &cur, Options{})
	if !errors.Is(err, errCumulativeBytes) {
		t.Fatalf("fetchAndAppend error = %v, want errCumulativeBytes without any upstream request", err)
	}
	if done {
		t.Error("fetchAndAppend done = true, want false on exhausted budget")
	}
	if len(out) != 1 || out[0].AniListID != 1 {
		t.Errorf("out = %+v, want the accumulated entries untouched", out)
	}
}

// TestFetchAndAppendExhaustedElementBudgetErrors pins the pre-fetch element
// budget gate, the element twin of the byte-budget test: once the cumulative
// decoded-element budget is spent (tot.elements == maxTotalElements), the next
// fetchAndAppend must return errCumulativeElements WITHOUT dialing the
// upstream (the base URL here is unroutable, so any request attempt fails the
// test with a different error) and without touching the accumulated entries.
func TestFetchAndAppendExhaustedElementBudgetErrors(t *testing.T) {
	c := NewClient(&http.Client{}, "http://unreachable.invalid")
	tot := fetchTotals{elements: maxTotalElements}
	all := []seadex.Entry{{AniListID: 1}}
	var cur cursor

	out, done, err := c.fetchAndAppend(t.Context(), 3, all, &tot, &cur, Options{})
	if !errors.Is(err, errCumulativeElements) {
		t.Fatalf("fetchAndAppend error = %v, want errCumulativeElements without any upstream request", err)
	}
	if done {
		t.Error("fetchAndAppend done = true, want false on exhausted budget")
	}
	if len(out) != 1 || out[0].AniListID != 1 {
		t.Errorf("out = %+v, want the accumulated entries untouched", out)
	}
}

// TestFetchEntriesPerPageByteCapErrors pins the per-page arm of the wire-size
// guard's classification: a SINGLE page whose body exceeds the full per-page
// bound (maxPageBytes) is a per-page violation and must surface as the
// page-level fetch error naming page 1 - never as errCumulativeBytes, whose
// alert-stable "cumulative page bytes exceeded cap" message would
// misattribute a one-page anomaly to fetch-wide budget exhaustion.
func TestFetchEntriesPerPageByteCapErrors(t *testing.T) {
	// The pad pushes the body past maxPageBytes; it rides an unknown JSON
	// field so only len(body) matters (it is never decoded).
	page := `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[]}}],"pad":"` +
		strings.Repeat("x", maxPageBytes) + `"}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
	if err == nil {
		t.Fatal("FetchEntries returned nil error, want per-page byte-cap error")
	}
	if entries != nil {
		t.Errorf("entries = %d items, want nil on cap error", len(entries))
	}
	if errors.Is(err, errCumulativeBytes) {
		t.Errorf("error = %v, want the per-page violation NOT classified as the cumulative-byte cap", err)
	}
	if !strings.Contains(err.Error(), "fetch page 1") {
		t.Errorf("error = %q, want it to name the failed page 1", err.Error())
	}
}

// TestFetchEntriesPerPageElementCapErrors pins the per-page arm of the decode
// element budget's classification: a SINGLE page tripping the full per-page
// element bound (maxPageElements) is a per-page violation and must surface as
// the page-level decode error naming page 1 - never as errCumulativeElements,
// whose alert-stable message would misattribute a one-page anomaly to
// fetch-wide budget exhaustion.
func TestFetchEntriesPerPageElementCapErrors(t *testing.T) {
	// Same shape as TestDecodePageElementBudgetErrors: ~1.25M aggregate
	// elements while every per-parent cap holds, served over HTTP so the
	// classification in fetchPage runs with the FULL per-page element limit.
	torrent := `{"tags":[` + repeatJSON(`""`, 60) + `]}`
	item := `{"alID":1,"expand":{"trs":[` + repeatJSON(torrent, 512) + `]}}`
	page := `{"totalPages":1,"items":[` + repeatJSON(item, 40) + `]}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, page)
	}))
	defer server.Close()

	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
	if err == nil {
		t.Fatal("FetchEntries returned nil error, want per-page element-budget error")
	}
	if entries != nil {
		t.Errorf("entries = %d items, want nil on cap error", len(entries))
	}
	if errors.Is(err, errCumulativeElements) {
		t.Errorf("error = %v, want the per-page violation NOT classified as the cumulative-element cap", err)
	}
	if !strings.Contains(err.Error(), "fetch page 1") {
		t.Errorf("error = %q, want it to name the failed page 1", err.Error())
	}
	if !errors.Is(err, jsonx.ErrElementBudget) {
		t.Errorf("error = %v, want errors.Is %v", err, jsonx.ErrElementBudget)
	}
}

// TestSeadexWorkingSetBudget pins the JOINT sizing of the fetch-wide budgets
// against the deployment container: the caps are independently admissible, so
// their maxima can occur in the same fetch, and an admitted catalogue may
// simultaneously retain maxTotalBytes of decoded string content, the raw page
// fetchPage still holds (maxPageBytes), and maxTotalElements of element structs.
// That conservative working set must stay under a 192 MiB ceiling so the guards
// fire with at least 64 MiB of the 256 MiB container left for spare capacity,
// decoder buffers, the loaded snapshots and the runtime, instead of an OOM kill.
func TestSeadexWorkingSetBudget(t *testing.T) {
	const ceiling = 192 << 20 // 256 MiB container minus 64 MiB headroom
	workingSet := maxTotalBytes + maxPageBytes + maxTotalElements*int(unsafe.Sizeof(seadex.Torrent{}))
	if workingSet >= ceiling {
		t.Errorf("conservative SeaDex working set = %d bytes (%d MiB), want under the %d MiB ceiling; "+
			"resize maxTotalBytes/maxPageBytes/maxTotalElements jointly",
			workingSet, workingSet>>20, ceiling>>20)
	}
}

// TestFetchEntriesBoundsDecodeFailureDiagnostic pins the diagnostic budget on
// the page-DECODE failure, the twin of the keyset-cursor bound
// TestAdvanceCursorBoundsRejectedValueInDiagnostic pins. Stdlib json renders a
// rejected NUMBER literal verbatim ("cannot unmarshal number <literal> into Go
// value of type int"), so a page whose totalItems is a megabyte of digits yields
// a megabyte-long error, bounded only by maxPageBytes otherwise. It crosses the
// log boundary on BOTH fetch paths and only the daemon's is reduced downstream,
// so the cap has to hold here or one hostile page balloons a Loki record.
func TestFetchEntriesBoundsDecodeFailureDiagnostic(t *testing.T) {
	huge := strings.Repeat("9", 64<<10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"totalItems":%s,"totalPages":1,"items":[]}`, huge)
	}))
	defer server.Close()

	entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
	if err == nil {
		t.Fatalf("FetchEntries = %d entries, want a page-decode error", len(entries))
	}
	if entries != nil {
		t.Errorf("entries = %d items, want nil on a decode error", len(entries))
	}
	msg := err.Error()
	if strings.Contains(msg, huge) {
		t.Error("the diagnostic must not carry the whole rejected upstream literal")
	}
	if !strings.Contains(msg, "...") {
		t.Errorf("the diagnostic must mark the value as truncated, got %q", msg)
	}
	// Fixed prose plus one bounded value; a few hundred bytes of headroom keeps
	// this pinned to the budget rather than to the exact wording.
	if len(msg) > 4*maxLoggedDecodeBytes {
		t.Errorf("the diagnostic is %d bytes, want it bounded by the logged-decode cap", len(msg))
	}
}

// TestFetchEntriesDecodeBoundsError pins the decode-layer bounds
// json.Unmarshal could not provide: hostile array cardinality (more items than
// perPage, or one item amplifying through its torrents, files or tags) and a
// file name over its length or depth bound must refuse the page DURING the
// bounded decode, with an error and a nil slice.
func TestFetchEntriesDecodeBoundsError(t *testing.T) {
	tests := []struct {
		want  error
		name  string
		page  string
		label string
	}{
		{
			name: "many tiny items exceed perPage",
			page: `{"totalPages":1,"items":[` +
				repeatJSON(`{"alID":1,"expand":{"trs":[]}}`, perPage+1) + `]}`,
			label: "page items",
			want:  jsonx.ErrArrayCap,
		},
		{
			name: "oversized torrents array in one item",
			page: `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[` +
				repeatJSON(`{}`, maxTorrentsPerEntry+1) + `]}}]}`,
			label: "torrents per entry",
			want:  jsonx.ErrArrayCap,
		},
		{
			name: "oversized nested files array in one torrent",
			page: `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[{"files":[` +
				repeatJSON(`{}`, maxFilesPerTorrent+1) + `]}]}}]}`,
			label: "files per torrent",
			want:  jsonx.ErrArrayCap,
		},
		{
			name: "oversized tags array in one torrent",
			page: `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[{"tags":[` +
				repeatJSON(`""`, maxTagsPerTorrent+1) + `]}]}}]}`,
			label: "tags per torrent",
			want:  jsonx.ErrArrayCap,
		},
		{
			name:  "file name over the byte bound",
			page:  fileNamePage(strings.Repeat("a", maxFileNameBytes+1)),
			label: "file name",
			want:  errFileNameBounds,
		},
		{
			name:  "file name deeper than the depth bound",
			page:  fileNamePage(strings.Repeat("a/", maxFileNameDepth) + "x.mkv"),
			label: "file name",
			want:  errFileNameBounds,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fetchHostilePage(t, tc.page, tc.label, tc.want)
		})
	}
}

// fileNamePage is a one-entry page whose one torrent lists one file, name.
func fileNamePage(name string) string {
	return fmt.Sprintf(`{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[{"files":[{"name":%q,"length":1}]}]}}]}`, name)
}

// TestDecodePageFileNameBounds pins the file-name policy at its edges, in
// the test's own numbers: 4096 bytes (not runes) and 16 components counted by
// raw slashes (before any cleaning) decode; one byte or one slash more
// refuses the page.
func TestDecodePageFileNameBounds(t *testing.T) {
	deepest := strings.Repeat("d/", 15) + "x.mkv"
	longest := strings.Repeat("b", 4096)
	wide := strings.Repeat("\u00e9", 2048)
	for _, name := range []string{deepest, longest, wide} {
		list, _, err := decodePage([]byte(fileNamePage(name)), maxPageElements)
		if err != nil {
			t.Fatalf("decodePage(%d bytes, %d slashes) = %v, want it decoded", len(name), strings.Count(name, "/"), err)
		}
		if got := list.Items[0].Expand.Trs[0].Files[0].Name; got != name {
			t.Errorf("decoded name is %d bytes, want the %d-byte name", len(got), len(name))
		}
	}
	doubled := strings.Repeat("d/", 14) + "d//x.mkv"
	for _, name := range []string{"d/" + deepest, "/" + deepest, doubled, longest + "b", wide + "\u00e9"} {
		_, _, err := decodePage([]byte(fileNamePage(name)), maxPageElements)
		if !errors.Is(err, errFileNameBounds) {
			t.Errorf("decodePage(%d bytes, %d slashes) = %v, want errFileNameBounds", len(name), strings.Count(name, "/"), err)
		}
	}
}

// filesPage is a one-entry page whose one torrent carries the given JSON
// "files" members, in order, each a list of raw JSON file objects.
func filesPage(lists ...[]string) string {
	members := make([]string, len(lists))
	for i, files := range lists {
		members[i] = `"files":[` + strings.Join(files, ",") + `]`
	}
	return `{"totalPages":1,"items":[{"alID":1,"expand":{"trs":[{` + strings.Join(members, ",") + `}]}}]}`
}

// named is one JSON file object per name, each of length 1.
func named(names ...string) []string {
	files := make([]string, len(names))
	for i, name := range names {
		files[i] = fmt.Sprintf(`{"name":%q,"length":1}`, name)
	}
	return files
}

// namesOf is n distinct names of size bytes each, spelled with letter.
func namesOf(n, size int, letter string) []string {
	names := make([]string, n)
	for i := range names {
		stem := fmt.Sprintf("%06d", i)
		names[i] = stem + strings.Repeat(letter, size-len(stem))
	}
	return names
}

// TestDecodePageTorrentFileBounds pins the per-torrent bounds at their edges,
// in the test's own numbers: 2048 files and 131072 decoded name bytes (not
// runes, not escaped wire bytes) decode; one file or one byte more refuses
// the page. Each "files" member is checked over the list it leaves.
func TestDecodePageTorrentFileBounds(t *testing.T) {
	full := named(namesOf(32, 4096, "n")...)
	over := append(slices.Clone(full), named("x")...)
	// 32 names of 2048 escaped e-acutes: 4096 decoded bytes and 12288 wire
	// bytes each.
	escaped := slices.Repeat([]string{`{"name":"` + strings.Repeat(`\u00e9`, 2048) + `","length":1}`}, 32)
	// A later member's objects without a name keep the name decoded into
	// their slot by the earlier member (json.Unmarshal's semantics).
	nameless := slices.Repeat([]string{`{"length":2}`}, 32)
	accepted := []struct {
		name  string
		page  string
		files int
	}{
		{"2048 files", filesPage(named(namesOf(2048, 8, "n")...)), 2048},
		{"131072 name bytes", filesPage(full), 32},
		{"131072 decoded bytes of escaped two-byte runes", filesPage(escaped), 32},
		{"a later member shortens the list", filesPage(full, named("x")), 1},
		{"a later member keeps the earlier names", filesPage(full, nameless), 32},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			list, _, err := decodePage([]byte(tc.page), maxPageElements)
			if err != nil {
				t.Fatalf("decodePage = %v, want it decoded", err)
			}
			if got := len(list.Items[0].Expand.Trs[0].Files); got != tc.files {
				t.Errorf("decoded %d files, want %d", got, tc.files)
			}
		})
	}
	refused := []struct {
		want error
		name string
		page string
	}{
		{jsonx.ErrArrayCap, "2049 files", filesPage(named(namesOf(2049, 8, "n")...))},
		{errTorrentNameBytes, "131073 name bytes", filesPage(over)},
		{errTorrentNameBytes, "131073 decoded bytes of escaped two-byte runes", filesPage(append(slices.Clone(escaped), named("x")...))},
		{errTorrentNameBytes, "an earlier member over the bound", filesPage(over, named("x"))},
		{errTorrentNameBytes, "a later member over the bound", filesPage(named("x"), over)},
		{errTorrentNameBytes, "a later member adds a name to the kept ones", filesPage(full, append(slices.Clone(nameless), named("x")...))},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := decodePage([]byte(tc.page), maxPageElements); !errors.Is(err, tc.want) {
				t.Errorf("decodePage = %v, want errors.Is %v", err, tc.want)
			}
		})
	}
}

// TestFetchEntriesTorrentNameBytesRefusal pins that a torrent over its name
// byte bound fails the fetch with an error naming the bound and quoting none
// of its names: two lists of equal counts and lengths but no name in common
// give the same text.
func TestFetchEntriesTorrentNameBytesRefusal(t *testing.T) {
	var texts []string
	for _, letter := range []string{"p", "Q"} {
		page := filesPage(named(append(namesOf(32, 4096, letter), letter)...))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, page)
		}))
		entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
		server.Close()
		if entries != nil || !errors.Is(err, errTorrentNameBytes) || !strings.Contains(err.Error(), "file names per torrent exceed 131072 bytes") {
			t.Fatalf("FetchEntries = %d entries, %v; want nil and errTorrentNameBytes naming the bound", len(entries), err)
		}
		texts = append(texts, err.Error())
	}
	if texts[0] != texts[1] {
		t.Errorf("the refusal text depends on the names: %q and %q", texts[0], texts[1])
	}
}

// TestFetchEntriesFileNameRefusalQuotesNoName pins that the error an operator
// sees for a refused file name carries none of it: two different names of
// one length and depth give the same text.
func TestFetchEntriesFileNameRefusalQuotesNoName(t *testing.T) {
	var texts []string
	for _, name := range []string{strings.Repeat("p/", 16) + "secret-one.mkv", strings.Repeat("q/", 16) + "SECRET-TWO.mkv"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, fileNamePage(name))
		}))
		entries, err := NewClient(server.Client(), server.URL).FetchEntries(t.Context(), Options{})
		server.Close()
		if entries != nil || !errors.Is(err, errFileNameBounds) {
			t.Fatalf("FetchEntries = %d entries, %v; want nil and errFileNameBounds", len(entries), err)
		}
		texts = append(texts, err.Error())
	}
	if texts[0] != texts[1] {
		t.Errorf("the refusal text depends on the name: %q and %q", texts[0], texts[1])
	}
}
