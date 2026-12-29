package seadexapi

import (
	"strings"
	"testing"
)

// FuzzDecodePage checks the page's own bounds over any body. An accepted page
// names no file past 4096 bytes and 15 slashes, holds no torrent past 2048 files
// and 128 KiB of names, and charges the fetch-wide budget exactly the elements it
// keeps, never more than the limit it was handed: an undercharge would raise the
// memory ceiling, and an overcharge would end an honest walk early.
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
		f.Add([]byte(s), uint16(200))
		f.Add([]byte(s), uint16(5))
	}
	f.Add([]byte(fileNamePage(strings.Repeat("d/", 15)+"x.mkv")), uint16(200))
	f.Add([]byte(fileNamePage(strings.Repeat("d/", 16)+"x.mkv")), uint16(200))
	f.Add([]byte(filesPage(named(namesOf(32, 4096, "n")...))), uint16(200))
	f.Add([]byte(filesPage(named(append(namesOf(32, 4096, "n"), "x")...))), uint16(200))
	f.Fuzz(func(t *testing.T, body []byte, limit uint16) {
		if limit == 0 {
			return // zero reads as jsonx's default limit, and the walk never hands it on
		}
		got, elems, err := decodePage(body, int(limit))
		if err != nil {
			return
		}
		if elems > int(limit) {
			t.Errorf("decodePage(%q, %d) charged %d elements, over the budget it was handed", body, limit, elems)
		}
		if retained := retainedElements(got); elems != retained {
			t.Errorf("decodePage(%q) charged %d elements and kept %d", body, elems, retained)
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
	})
}

// retainedElements counts the array elements retained in a decoded pbList
// (items + torrents + files + tags).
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
