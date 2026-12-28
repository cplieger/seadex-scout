package indexer

import (
	"bytes"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

var releasesNow = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

// putItems stores items beside what the feed holds.
func putItems(t *testing.T, fs *feedStore, items ...journalItem) {
	t.Helper()
	storetest.Write(t, fs.st, func(tx *store.Tx) error {
		for i := range items {
			if _, err := tx.Exec("insert into feed_items (item, first_seen_at, place, body) values (?, ?, ?, ?)",
				items[i].Key, store.MillisOf(items[i].FirstSeen), i, store.JSON(&items[i])); err != nil {
				return err
			}
		}
		return nil
	})
}

// page reads one Releases page of every served item's key.
func page(t *testing.T, fs *feedStore, q ReleaseQuery) ReleasePage[string] {
	t.Helper()
	return pageOf(t, fs, q, func(*Release) bool { return true })
}

func pageOf(t *testing.T, fs *feedStore, q ReleaseQuery, keep func(*Release) bool) ReleasePage[string] {
	t.Helper()
	q.Now = releasesNow
	var out ReleasePage[string]
	storetest.Read(t, fs.st, func(r *store.ReadTx) (err error) {
		out, err = Releases(r, &q, func(rel *Release) (string, bool, error) { return rel.Key, keep(rel), nil })
		return err
	})
	return out
}

func nyaaKey(i int) string { return "nyaa:" + strconv.Itoa(i) }

// keysOf lists keys first..last, newest first.
func keysOf(first, last int) []string {
	var out []string
	for i := first; i <= last; i++ {
		out = append(out, nyaaKey(i))
	}
	return out
}

func cursorOf(key string, at time.Time) []byte {
	return firstSeenKey(&journalItem{Key: key, FirstSeen: at})
}

// TestReleasesPages pins the Releases pager over 120 served items: the
// newest page, the older and newer cursors, total and offset counted over
// the matching items, and pages that hold still across a commit between
// two reads.
func TestReleasesPages(t *testing.T) {
	fs := newFeedStore(t)
	var items []journalItem
	at := func(i int) time.Time { return releasesNow.Add(-time.Duration(i) * time.Minute) }
	for i := 1; i <= 120; i++ {
		items = append(items, journalItem{Key: nyaaKey(i), Title: "r" + strconv.Itoa(i), FirstSeen: at(i)})
	}
	putItems(t, fs, append(items, journalItem{Key: "nyaa:500", FirstSeen: releasesNow.Add(-15 * 24 * time.Hour)})...)

	first := page(t, fs, ReleaseQuery{Limit: 50})
	t.Run("newest page", func(t *testing.T) {
		if !slices.Equal(first.Rows, keysOf(1, 50)) {
			t.Errorf("rows = %v", first.Rows)
		}
		if first.Total != 120 || first.Offset != 0 {
			t.Errorf("total, offset = %d, %d, want 120, 0", first.Total, first.Offset)
		}
		if !bytes.Equal(first.Newer, cursorOf(nyaaKey(1), at(1))) || !bytes.Equal(first.Older, cursorOf(nyaaKey(50), at(50))) {
			t.Errorf("newer, older = %x, %x", first.Newer, first.Older)
		}
	})
	second := page(t, fs, ReleaseQuery{Limit: 50, Before: first.Older})
	t.Run("older page", func(t *testing.T) {
		if !slices.Equal(second.Rows, keysOf(51, 100)) || second.Offset != 50 || second.Total != 120 {
			t.Errorf("rows %v, offset %d, total %d", second.Rows, second.Offset, second.Total)
		}
		last := page(t, fs, ReleaseQuery{Limit: 50, Before: second.Older})
		if !slices.Equal(last.Rows, keysOf(101, 120)) || last.Offset != 100 {
			t.Errorf("last page rows %v, offset %d", last.Rows, last.Offset)
		}
		if end := page(t, fs, ReleaseQuery{Limit: 50, Before: last.Older}); len(end.Rows) != 0 || end.Newer != nil || end.Older != nil || end.Offset != 120 {
			t.Errorf("past the last page = %+v", end)
		}
	})
	t.Run("newer page", func(t *testing.T) {
		back := page(t, fs, ReleaseQuery{Limit: 50, After: second.Newer})
		if !slices.Equal(back.Rows, first.Rows) || back.Offset != 0 || back.Total != 120 {
			t.Errorf("rows %v, offset %d, total %d", back.Rows, back.Offset, back.Total)
		}
		mid := page(t, fs, ReleaseQuery{Limit: 10, After: second.Older})
		if !slices.Equal(mid.Rows, keysOf(90, 99)) || mid.Offset != 89 {
			t.Errorf("ten above r100: rows %v, offset %d", mid.Rows, mid.Offset)
		}
	})
	t.Run("a commit between two reads", func(t *testing.T) {
		putItems(t, fs, journalItem{Key: "nyaa:999", FirstSeen: releasesNow.Add(time.Second)})
		again := page(t, fs, ReleaseQuery{Limit: 50, Before: first.Older})
		if !slices.Equal(again.Rows, second.Rows) || again.Offset != 51 || again.Total != 121 {
			t.Errorf("rows %v, offset %d, total %d", again.Rows, again.Offset, again.Total)
		}
	})
	t.Run("counts over the matching items", func(t *testing.T) {
		even := func(rel *Release) bool { n, _ := strconv.Atoi(rel.Key[len("nyaa:"):]); return n%2 == 0 && n <= 120 }
		p := pageOf(t, fs, ReleaseQuery{Limit: 10}, even)
		q := pageOf(t, fs, ReleaseQuery{Limit: 10, Before: p.Older}, even)
		if p.Total != 60 || q.Total != 60 || q.Offset != 10 || q.Rows[0] != nyaaKey(22) {
			t.Errorf("first %+v, second %+v", p, q)
		}
	})
}

// TestReleasesOneInstant pins the cursor's item-key half: two items first
// seen in one instant, paged one at a time, each answer once.
func TestReleasesOneInstant(t *testing.T) {
	fs := newFeedStore(t)
	same := releasesNow.Add(-time.Hour)
	putItems(t, fs, journalItem{Key: "nyaa:1", FirstSeen: same}, journalItem{Key: "nyaa:2", FirstSeen: same},
		journalItem{Key: "nyaa:3", FirstSeen: releasesNow.Add(-2 * time.Hour)})
	var got []string
	q := ReleaseQuery{Limit: 1}
	for range 4 {
		p := page(t, fs, q)
		got = append(got, p.Rows...)
		if p.Older == nil {
			break
		}
		q.Before = p.Older
	}
	if want := []string{"nyaa:2", "nyaa:1", "nyaa:3"}; !slices.Equal(got, want) {
		t.Errorf("paged = %v, want %v", got, want)
	}
	back := page(t, fs, ReleaseQuery{Limit: 1, After: cursorOf("nyaa:1", same)})
	if !slices.Equal(back.Rows, []string{"nyaa:2"}) || back.Offset != 0 {
		t.Errorf("after nyaa:1 = %+v", back)
	}
}

// TestReleaseFields pins what a listed release carries from its row: the
// tracker, the best marker and the arrs whose copy it is for.
func TestReleaseFields(t *testing.T) {
	fs := newFeedStore(t)
	putItems(t, fs,
		journalItem{Key: "nyaa:1", Title: "series", NonFilm: true, AniListID: 1, Size: 10, DownloadVolumeFactor: dvfBest, FirstSeen: releasesNow},
		journalItem{Key: "nyaa:2", Title: "film", AniListID: 2, FirstSeen: releasesNow},
		journalItem{Key: "ab:3", Title: "film twin", AniListID: 3, SonarrTitle: "Show S00E01", FirstSeen: releasesNow},
	)
	got := map[string]Release{}
	q := ReleaseQuery{Now: releasesNow, Limit: 50}
	storetest.Read(t, fs.st, func(r *store.ReadTx) error {
		_, err := Releases(r, &q, func(rel *Release) (struct{}, bool, error) {
			got[rel.Key] = *rel
			return struct{}{}, true, nil
		})
		return err
	})
	want := map[string]Release{
		"nyaa:1": {FirstSeen: releasesNow, Key: "nyaa:1", Title: "series", Size: 10, AniListID: 1, Best: true, Sonarr: true},
		"nyaa:2": {FirstSeen: releasesNow, Key: "nyaa:2", Title: "film", AniListID: 2, Radarr: true},
		"ab:3":   {FirstSeen: releasesNow, Key: "ab:3", Title: "film twin", AniListID: 3, Radarr: true, Sonarr: true},
	}
	for k, w := range want {
		g := got[k]
		if !g.FirstSeen.Equal(w.FirstSeen) {
			t.Errorf("%s first seen = %v", k, g.FirstSeen)
		}
		g.FirstSeen = w.FirstSeen
		if g != w {
			t.Errorf("%s = %+v, want %+v", k, g, w)
		}
	}
	if g := got["ab:3"]; g.Tracker() != "ab" {
		t.Errorf("tracker = %q", g.Tracker())
	}
}

// TestReleasesMatchError pins that match's error ends the read as itself.
func TestReleasesMatchError(t *testing.T) {
	fs := newFeedStore(t)
	putItems(t, fs, journalItem{Key: "nyaa:1", FirstSeen: releasesNow})
	boom := errors.New("boom")
	err := fs.st.View(t.Context(), func(r *store.ReadTx) error {
		_, err := Releases(r, &ReleaseQuery{Now: releasesNow, Limit: 50}, func(*Release) (string, bool, error) { return "", false, boom })
		return err
	})
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
}
