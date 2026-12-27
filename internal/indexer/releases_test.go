package indexer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

var releasesNow = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)

// putItems writes rows under their keys in one transaction.
func putItems(t *testing.T, fs *feedStore, rows map[string]*itemRow) {
	t.Helper()
	err := fs.st.Write(t.Context(), opTestSeed, func(tx *store.Tx) error {
		for k, row := range rows {
			if err := fs.tables.items.Put(tx.Tx, []byte(k), row); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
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
	err := fs.st.View(t.Context(), func(r *store.ReadTx) error {
		var err error
		out, err = Releases(fs.tables, r, &q, func(rel *Release) (string, bool, error) { return rel.Key, keep(rel), nil })
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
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
	return firstSeenKey([]byte(key), store.MillisOf(at))
}

// TestReleasesPages pins the Releases pager over 120 served items: the
// newest page, the older and newer cursors, total and offset counted over
// the matching items, and pages that hold still across a commit between
// two reads.
func TestReleasesPages(t *testing.T) {
	fs := newFeedStore(t)
	rows := map[string]*itemRow{}
	at := func(i int) time.Time { return releasesNow.Add(-time.Duration(i) * time.Minute) }
	for i := 1; i <= 120; i++ {
		rows[nyaaKey(i)] = &itemRow{Title: "r" + strconv.Itoa(i), FirstSeen: store.MillisOf(at(i)), Pos: i}
	}
	rows["nyaa:500"] = &itemRow{FirstSeen: store.MillisOf(releasesNow.Add(-15 * 24 * time.Hour))}
	putItems(t, fs, rows)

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
		putItems(t, fs, map[string]*itemRow{"nyaa:999": {FirstSeen: store.MillisOf(releasesNow.Add(time.Second))}})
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
	same := store.MillisOf(releasesNow.Add(-time.Hour))
	putItems(t, fs, map[string]*itemRow{
		"nyaa:1": {FirstSeen: same}, "nyaa:2": {FirstSeen: same},
		"nyaa:3": {FirstSeen: store.MillisOf(releasesNow.Add(-2 * time.Hour))},
	})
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
	back := page(t, fs, ReleaseQuery{Limit: 1, After: cursorOf("nyaa:1", same.Time())})
	if !slices.Equal(back.Rows, []string{"nyaa:2"}) || back.Offset != 0 {
		t.Errorf("after nyaa:1 = %+v", back)
	}
}

// TestReleaseFields pins what a listed release carries from its row: the
// tracker, the best marker and the arrs whose copy it is for.
func TestReleaseFields(t *testing.T) {
	fs := newFeedStore(t)
	seen := store.MillisOf(releasesNow)
	putItems(t, fs, map[string]*itemRow{
		"nyaa:1": {Title: "series", NonFilm: true, AniListID: 1, Size: 10, DownloadVolumeFactor: dvfBest, FirstSeen: seen},
		"nyaa:2": {Title: "film", AniListID: 2, FirstSeen: seen},
		"ab:3":   {Title: "film twin", AniListID: 3, SonarrTitle: "Show S00E01", FirstSeen: seen},
	})
	got := map[string]Release{}
	q := ReleaseQuery{Now: releasesNow, Limit: 50}
	err := fs.st.View(t.Context(), func(r *store.ReadTx) error {
		_, err := Releases(fs.tables, r, &q, func(rel *Release) (struct{}, bool, error) {
			got[rel.Key] = *rel
			return struct{}{}, true, nil
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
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

// ghostFeedStore is a feed store whose by_first_seen index names an item
// feed.items lacks. bolttable writes an index with its table in one
// transaction and Open's Verify repairs a stale entry, so the disagreement
// is built from a second table's index: ghost holds every key, items only
// those in kept.
func ghostFeedStore(t *testing.T, rows map[string]*itemRow, kept ...string) (*store.Store, *Tables) {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	ghost, err := store.Define[[]byte, itemRow](s, store.TableSpec{Namespace: store.NSFeed, Name: "ghost", Prefix: 0x2F}, bolttable.BytesKey{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	ghostIndex, err := bolttable.DefineIndex(ghost, "ghost.by_first_seen", bolttable.IndexOptions{Unique: true, Version: 1}, firstSeenEntries)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	err = st.Write(t.Context(), opTestSeed, func(tx *store.Tx) error {
		for k, row := range rows {
			if err := ghost.Put(tx.Tx, []byte(k), row); err != nil {
				return err
			}
			if slices.Contains(kept, k) {
				if err := tables.items.Put(tx.Tx, []byte(k), row); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	broken := *tables
	broken.byFirstSeen = ghostIndex
	return st, &broken
}

// TestReleasesMissingItem pins that an index entry naming an absent
// feed.items row fails the read as a corrupt feed.items, never a short
// page whose total and offset disagree with its rows.
func TestReleasesMissingItem(t *testing.T) {
	seen := func(m int) store.Millis { return store.MillisOf(releasesNow.Add(-time.Duration(m) * time.Minute)) }
	st, tables := ghostFeedStore(t, map[string]*itemRow{
		"nyaa:1": {FirstSeen: seen(1)}, "nyaa:2": {FirstSeen: seen(2)}, "nyaa:3": {FirstSeen: seen(3)},
	}, "nyaa:1", "nyaa:3")
	q := ReleaseQuery{Now: releasesNow, Limit: 50}
	var got ReleasePage[string]
	err := st.View(t.Context(), func(r *store.ReadTx) error {
		var err error
		got, err = Releases(tables, r, &q, func(rel *Release) (string, bool, error) { return rel.Key, true, nil })
		return err
	})
	if !errors.Is(err, bolttable.ErrCorrupt) {
		t.Fatalf("err = %v, page %+v; want ErrCorrupt", err, got)
	}
	if c := st.Corrupt(); !slices.Equal(c, []string{"feed.items"}) {
		t.Errorf("corrupt = %v, want [feed.items]", c)
	}
}

// TestReleasesMatchError pins that match's error ends the read as itself,
// marking no table corrupt.
func TestReleasesMatchError(t *testing.T) {
	fs := newFeedStore(t)
	putItems(t, fs, map[string]*itemRow{"nyaa:1": {FirstSeen: store.MillisOf(releasesNow)}})
	boom := errors.New("boom")
	q := ReleaseQuery{Now: releasesNow, Limit: 50}
	err := fs.st.View(t.Context(), func(r *store.ReadTx) error {
		_, err := Releases(fs.tables, r, &q, func(*Release) (string, bool, error) { return "", false, boom })
		return err
	})
	if !errors.Is(err, boom) || errors.Is(err, bolttable.ErrCorrupt) {
		t.Errorf("err = %v, want boom", err)
	}
	if c := fs.st.Corrupt(); len(c) != 0 {
		t.Errorf("corrupt = %v, want none", c)
	}
}

// TestReleasesUndecodableItem pins that a feed.items row that does not
// decode ends the read with bolttable's own corrupt-row error for that key,
// not the missing-row error, and no page. Open's Verify resets a derived
// row corrupted while closed, so the row is broken in the file under the
// open store; bbolt reads through a shared mmap and sees the write.
func TestReleasesUndecodableItem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seadex-scout.db")
	fs := openFeedStore(t, path)
	putItems(t, fs, map[string]*itemRow{"nyaa:1": {Title: "UndecodableMarker", FirstSeen: store.MillisOf(releasesNow)}})
	breakStoredRow(t, path, []byte(`{"title":"UndecodableMarker"`))
	q := ReleaseQuery{Now: releasesNow, Limit: 50}
	var got ReleasePage[string]
	err := fs.st.View(t.Context(), func(r *store.ReadTx) error {
		var err error
		got, err = Releases(fs.tables, r, &q, func(rel *Release) (string, bool, error) { return rel.Key, true, nil })
		return err
	})
	// bolttable names a corrupt row by 8 bytes of SHA-256 over its encoded
	// key, in hex (bolttable corrupt.go).
	sum := sha256.Sum256([]byte("nyaa:1"))
	fp := hex.EncodeToString(sum[:8])
	if !errors.Is(err, bolttable.ErrCorrupt) || errors.Is(err, errMissingItem) || !strings.Contains(err.Error(), "key "+fp) {
		t.Fatalf("err = %v; want ErrCorrupt naming key %s, not the missing-row error", err, fp)
	}
	if len(got.Rows) != 0 || got.Total != 0 {
		t.Errorf("page = %+v, want none", got)
	}
}

// breakStoredRow overwrites the first byte of every copy of row in the
// store file at path, so the row no longer decodes.
func breakStoredRow(t *testing.T, path string, row []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, row) {
		t.Fatalf("no stored row %q in %s", row, path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for off := 0; ; {
		i := bytes.Index(b[off:], row)
		if i < 0 {
			break
		}
		if _, err := f.WriteAt([]byte("x"), int64(off+i)); err != nil {
			t.Fatal(err)
		}
		off += i + len(row)
	}
}
