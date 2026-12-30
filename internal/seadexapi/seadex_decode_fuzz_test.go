package seadexapi

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/go/jsonx/v2"
)

// FuzzDecodePage checks decodePage against the json.Unmarshal oracle: an
// accepted body decodes to a deeply-equal pbList (case-insensitive keys,
// null-into-container no-ops, duplicate-key order, trailing data, scalar type
// errors, nil-vs-empty slices), a body stdlib rejects is rejected, and the
// only other refusals are the deliberate bounds: a jsonx cardinality cap, the
// element budget, a file-name bound and the per-torrent name bound. Accepted
// names stay within 4096 bytes and 15 slashes, and accepted torrents within
// 2048 files and 128 KiB of names.
func FuzzDecodePage(f *testing.F) {
	seeds := []string{
		`{"totalItems":1,"totalPages":1,"items":[{"alID":7,"notes":"n","theoreticalBest":"tb","updated":"2026-01-02 03:04:05.000Z","incomplete":true,"expand":{"trs":[{"releaseGroup":"PMR","tracker":"Nyaa","infoHash":"abc","url":"https://nyaa.si/view/1","isBest":true,"dualAudio":true,"files":[{"name":"a.mkv","length":1}],"tags":["best"]}]}}]}`,
		`{"TOTALITEMS":1,"TOTALPAGES":1,"ITEMS":[{"ALID":7,"EXPAND":{"TRS":[]}}]}`,
		`{"totalItems":1,"totalPages":1,"items":[{"alID":7,"expand":{"trs":[{"releaseGroup":"PMR"}]},"expand":null}]}`,
		`{"items":null,"totalPages":null,"totalItems":null}`,
		`null`,
		`{}`,
		`{"unknown":{"deep":[{"nested":true}]},"items":[]}`,
		`{"unknown":1e1000,"items":[{}]}`,
		`{"items":[{"alID":1}],"items":[{"alID":2}]}`,
		`{"items":[{"alID":1,"notes":"x"}],"items":[{"alID":2}]}`,
		`{"items":[{"alID":1,"notes":"x"},{"alID":3,"notes":"y"}],"items":[{"alID":2}]}`,
		`{"items":[{"alID":1,"notes":"x"},{"alID":3,"notes":"y"}],"items":[{"alID":2}],"items":[{"alID":9},{}]}`,
		`{"items":[{"expand":{"trs":[{"tags":["a","b"],"tags":[],"tags":[null]}]}}]}`,
		`{"items":[{"expand":{"trs":[{"files":[{"name":"a","length":1},{"name":"b","length":2}],"files":[{"name":"c"}],"files":[{},{"length":9}]}]}}]}`,
		`{"totalItems":"not-a-number"}`,
		`{"items":{}}`,
		`{"items":[`,
		`{"totalPages":1} trailing`,
		`[]`,
		`true`,
		``,
		`{"items":[{"expand":{"trs":[{"files":null,"tags":null}]}}]}`,
		`{"items":[{`,
		`{"items":[5]}`,
		`{"items":[{"notes":5}]}`,
		`{"items":[{"expand":{`,
		`{"items":[{"expand":[]}]}`,
		`{"items":[{"expand":{"trs":{}}}]}`,
		`{"items":[{"expand":{"trs":[5]}}]}`,
		`{"items":[{"expand":{"trs":[{`,
		`{"items":[{"expand":{"trs":[{"url":5}]}}]}`,
		`{"items":[{"expand":{"trs":[{"files":[`,
		`{"items":[{"expand":{"trs":[{"files":[5]}]}}]}`,
		`{"items":[{"expand":{"trs":[{"tags":[5]}]}}]}`,
		`{"items":[{"alID":1}],"items":null}`,
		`{"items":[{"expand":{"trs":[{"files":[{"name":"a","length":1}],"files":null,"tags":["x"],"tags":null}]}}]}`,
		`{"unknown":{"deep":[`,
		`{"`,
		`{"items":[{"`,
		`{"items":[{"expand":{"`,
		`{"items":[{"expand":{"trs":[{"`,
		`{"items":[{"expand":{"unknown":1}}]}`,
		`{"items":[{"expand":{"trs":[{"unknown":1}]}}]}`,
		`{} []`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Add([]byte(fileNamePage(strings.Repeat("d/", 15) + "x.mkv")))
	f.Add([]byte(fileNamePage(strings.Repeat("d/", 16) + "x.mkv")))
	f.Add([]byte(filesPage(named(namesOf(32, 4096, "n")...))))
	f.Add([]byte(filesPage(named(append(namesOf(32, 4096, "n"), "x")...))))
	f.Fuzz(func(t *testing.T, body []byte) {
		got, elems, gotErr := decodePage(body, maxPageElements)
		var want pbList
		wantErr := json.Unmarshal(body, &want)
		if gotErr != nil {
			bound := errors.Is(gotErr, jsonx.ErrArrayCap) || errors.Is(gotErr, jsonx.ErrElementBudget) ||
				errors.Is(gotErr, errFileNameBounds) || errors.Is(gotErr, errTorrentNameBytes)
			if wantErr == nil && !bound {
				t.Errorf("decodePage(%q) = error %v, but json.Unmarshal accepts it (only cardinality caps, the element budget and the file-name and per-torrent name bounds may diverge)", body, gotErr)
			}
			return
		}
		for _, e := range got.Items {
			for _, tr := range e.Expand.Trs {
				nameBytes := 0
				for _, file := range tr.Files {
					if len(file.Name) > 4096 || strings.Count(file.Name, "/") > 15 {
						t.Errorf("decodePage accepted a %d-byte name with %d slashes", len(file.Name), strings.Count(file.Name, "/"))
					}
					nameBytes += len(file.Name)
				}
				if len(tr.Files) > 2048 || nameBytes > 128<<10 {
					t.Errorf("decodePage accepted a torrent of %d files and %d name bytes", len(tr.Files), nameBytes)
				}
			}
		}
		// Accounting invariants on the element count the fetch-wide budget
		// (maxTotalElements, charged by fetchAndAppend) is billed from: an
		// accepted page never reports more elements than its budget, and
		// never fewer than it retained (duplicate occurrences only add).
		if elems > maxPageElements {
			t.Errorf("decodePage(%q) accepted but charged %d elements, over the %d budget", body, elems, maxPageElements)
		}
		if retained := retainedElements(got); elems < retained {
			t.Errorf("decodePage(%q) charged %d elements, fewer than the %d it retained (budget undercharge)", body, elems, retained)
		}
		if wantErr != nil {
			t.Errorf("decodePage(%q) accepted a body json.Unmarshal rejects: %v", body, wantErr)
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("decodePage(%q) = %+v, want json.Unmarshal parity %+v", body, got, want)
		}
	})
}

// FuzzDecodePageHonorsElementBudget is the budget-enforcement half of the
// decoder's contract, which the parity target cannot see: FuzzDecodePage always
// decodes at the full per-page bound, while the FETCH-wide element budget hands
// decodePage a REDUCED limit, and that reduced limit is what keeps a run of
// compact-but-huge chunks from amplifying into structs that OOM-kill the 256 MiB
// container. An accepted page must charge no more elements than its limit, at
// least what it retained (an undercharge raises the real ceiling), and decode to
// exactly what the full budget produces. A zero limit is out of contract.
func FuzzDecodePageHonorsElementBudget(f *testing.F) {
	bodies := []string{
		`{"items":[{"alID":1,"expand":{"trs":[{"tags":["a","b"]}]}}]}`,
		`{"items":[{"alID":1,"expand":{"trs":[{"files":[{"name":"a","length":1},{"name":"b","length":2}]}]}}]}`,
		`{"items":[{"alID":1,"expand":{"trs":[{"tags":["a"],"tags":[],"tags":[null]}]}}]}`,
		`{"totalItems":1,"totalPages":1,"items":[]}`,
	}
	for _, body := range bodies {
		for _, limit := range []uint16{1, 2, 3, 4, 5, 8} {
			f.Add([]byte(body), limit)
		}
	}
	f.Fuzz(func(t *testing.T, body []byte, limit uint16) {
		if limit == 0 {
			return
		}
		got, elems, err := decodePage(body, int(limit))
		if err != nil {
			return
		}
		if elems > int(limit) {
			t.Fatalf("decodePage(%q, %d) accepted the page and charged %d elements, over the budget it was handed", body, limit, elems)
		}
		if retained := retainedElements(got); retained > elems {
			t.Fatalf("decodePage(%q, %d) charged %d elements but retained %d (an undercharge raises the fetch-wide ceiling)", body, limit, elems, retained)
		}
		full, fullElems, fullErr := decodePage(body, maxPageElements)
		if fullErr != nil {
			t.Fatalf("decodePage(%q, %d) succeeded but the same body at the full budget failed: %v", body, limit, fullErr)
		}
		if fullElems != elems || !reflect.DeepEqual(full, got) {
			t.Errorf("decodePage(%q) differs by budget: limit %d gave %d elements %+v, the full budget gave %d elements %+v",
				body, limit, elems, got, fullElems, full)
		}
	})
}

// retainedElements counts the array elements retained in a decoded pbList
// (items + torrents + files + tags): a lower bound on the decoder's charged
// element count, since duplicate key occurrences and truncated-away elements
// only add charges.
func retainedElements(l pbList) int {
	n := len(l.Items)
	for i := range l.Items {
		trs := l.Items[i].Expand.Trs
		n += len(trs)
		for j := range trs {
			n += len(trs[j].Files) + len(trs[j].Tags)
		}
	}
	return n
}
