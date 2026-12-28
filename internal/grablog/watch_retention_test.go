package grablog_test

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/grablog"
)

// testBackfillRetention runs the daily care over a first read's records:
// the summary keeps its count until the prune removed the last record the
// read created, then holds only its read_at.
func testBackfillRetention(t *testing.T) {
	t.Run("the summary is emptied once its last record is pruned", func(t *testing.T) {
		f, a := startWatch(t, sonarr4Wire, watchStart)
		a.set(nil, grabbed(1, watchStart.Add(-48*time.Hour), "OLD", 1), grabbed(2, watchStart.Add(-time.Hour), "NEW", 1))
		read := f.watchTick(t, a, time.Minute)
		b, _ := f.backfill(t, "sonarr")
		if b.Count != 2 {
			t.Fatalf("the first read's summary counts %d records, want 2", b.Count)
		}
		a.add(grabbed(3, read.Add(24*time.Hour), "LATER", 1))
		f.watchTick(t, a, 24*time.Hour)

		f.care(read.Add(grablog.Kept - time.Minute))
		if got, _ := f.backfill(t, "sonarr"); got != b {
			t.Errorf("a care before the records' 365 days left the summary %+v, want %+v", got, b)
		}
		f.care(read.Add(grablog.Kept))
		if got, found := f.backfill(t, "sonarr"); !found || got != (arrwatch.Backfill{ReadAt: read}) {
			t.Errorf("after the prune removed the read's records the summary is %+v (found %t), want only its read_at %s", got, found, read)
		}
		if got := f.all(); len(got) != 1 || got[0].DownloadID != "LATER" {
			t.Errorf("the log holds %+v after the care, want only the later grab", got)
		}
	})

	t.Run("a record of the read that does not decode never holds the summary", func(t *testing.T) {
		f, a := startWatch(t, sonarr4Wire, watchStart)
		broken := grabbed(1, watchStart.Add(-time.Hour), "BROKEN", 1)
		broken.title = corruptTitle
		a.set(nil, broken, grabbed(2, watchStart.Add(-time.Hour), "FINE", 1))
		read := f.watchTick(t, a, time.Minute)
		f.corrupt()
		f.care(read.Add(grablog.Kept))
		if got, found := f.backfill(t, "sonarr"); !found || got != (arrwatch.Backfill{ReadAt: read}) {
			t.Errorf("the summary is %+v (found %t), want only its read_at %s", got, found, read)
		}
	})

	t.Run("a tick interleaved with the prune leaves the summary emptied", func(t *testing.T) {
		f, a := startWatch(t, sonarr4Wire, watchStart)
		a.set(nil, grabbed(1, watchStart.Add(-time.Hour), "OLD", 1))
		read := f.watchTick(t, a, time.Minute)
		later := f.advance(grablog.Kept)
		a.set(nil, grabbed(2, later.Add(-time.Minute), "NEW", 1))
		a.onRead(historyRead, func() { f.care(later) })
		f.tickAt(t, a, later)
		if got, found := f.backfill(t, "sonarr"); !found || got != (arrwatch.Backfill{ReadAt: read}) {
			t.Errorf("the summary is %+v (found %t) after a tick whose reads the care ran between, want only its read_at %s", got, found, read)
		}
		if rec := f.only(t, "NEW"); rec.Baseline {
			t.Error("the tick after the care made a baseline record, want an ordinary grab")
		}
		if got := f.byDownload("OLD"); len(got) != 0 {
			t.Errorf("the care kept %+v, want the read's record pruned", got)
		}
	})
}
