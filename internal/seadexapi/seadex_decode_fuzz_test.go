package seadexapi

import (
	"reflect"
	"testing"
)

// FuzzDecodePage_bounds: an accepted page keeps every bound, costs the fetch's
// budget exactly what it keeps, and reads the same under any limit that takes
// it, so that a limit made small by earlier pages never changes what is read.
func FuzzDecodePage_bounds(f *testing.F) {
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
		f.Add([]byte(s), uint16(6))
	}
	f.Fuzz(func(t *testing.T, body []byte, limit uint16) {
		got, kept, err := decodePage(body, maxPageElements)
		if err != nil {
			return
		}
		if n := retainedElements(got); kept != n {
			t.Errorf("decodePage(%q) charges %d elements and keeps %d", body, kept, n)
		}
		if len(got.Items) > perPage {
			t.Errorf("decodePage took %d entries", len(got.Items))
		}
		for i := range got.Items {
			for _, tor := range got.Items[i].Expand.Trs {
				if err := checkTorrent(&tor); err != nil {
					t.Errorf("decodePage took a torrent that breaks a bound: %v", err)
				}
			}
		}
		if limit == 0 {
			return
		}
		if small, n, err := decodePage(body, int(limit)); err == nil && (n > int(limit) || !reflect.DeepEqual(small, got)) {
			t.Errorf("decodePage(%q, %d) = %+v keeping %d, want %+v within the limit", body, limit, small, n, got)
		}
	})
}

// retainedElements counts the elements a decoded page keeps.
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
