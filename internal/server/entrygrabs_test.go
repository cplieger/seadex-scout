package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestEntryGrabs: the call lists what the arr's history knows. An arr that does
// not answer leaves the week's, or no record at all, and the list says so; an
// answer stands when the arr's tick failed since.
func TestEntryGrabs(t *testing.T) {
	old := frierenGrab(9, readsT0.Add(-720*time.Hour))
	old.State = grablog.Imported
	for name, tc := range map[string]struct {
		history     []grablog.Download
		err         error
		lost        bool
		want        []string
		unavailable bool
	}{
		"the whole history":                {history: []grablog.Download{old, frierenGrab(3, readsT0)}, want: []string{"sonarr-3", "sonarr-9"}},
		"an arr that does not answer":      {err: errors.New("no answer"), want: []string{"sonarr-3", "sonarr-2", "sonarr-1"}, unavailable: true},
		"none that answers, and no record": {err: errors.New("no answer"), lost: true, unavailable: true},
		"an arr whose tick fails after it": {history: []grablog.Download{old}, lost: true, want: []string{"sonarr-9"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReadsFixture(t)
			seedLibrary(t, f)
			f.rd.History = func(_ context.Context, arr string, item int) ([]grablog.Download, error) {
				if arr != "sonarr" || item != 501 {
					t.Errorf("asked for %s's item %d, want sonarr's 501", arr, item)
				}
				if tc.lost {
					f.rd.Grabs.Heard("sonarr", nil)
				}
				return tc.history, tc.err
			}
			var e wire.EntryGrabs
			if w := f.get(t, "/api/entries/154587/grabs", &e); w.Code != http.StatusOK || len(e.Grabs) != 1 {
				t.Fatalf("the grabs = %d %+v, want sonarr's list", w.Code, e.Grabs)
			}
			var ids []string
			for _, g := range e.Grabs[0].Records {
				ids = append(ids, g.ID)
			}
			if !slices.Equal(ids, tc.want) || e.Grabs[0].HistoryUnavailable != tc.unavailable {
				t.Errorf("records %v, history unavailable %t; want %v and %t", ids, e.Grabs[0].HistoryUnavailable, tc.want, tc.unavailable)
			}
		})
	}
}

// Two arrs that take 8 seconds each are asked at once, so the call takes 8.
func TestEntryGrabsAsksBothArrsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newReadsFixture(t)
		seedLibrary(t, f)
		f.write(t, func(tx *store.Tx) error {
			c := frierenCopy()
			c.Item = 88
			_, err := f.rd.View.Put(tx, view.Key{Arr: "radarr", AniListID: frieren}, c, view.PutOptions{Now: readsT0})
			return err
		})
		f.rd.History = func(_ context.Context, arr string, _ int) ([]grablog.Download, error) {
			time.Sleep(8 * time.Second)
			d := frierenGrab(9, readsT0)
			d.Copy.Arr = arr
			return []grablog.Download{d}, nil
		}
		start := time.Now()
		var e wire.EntryGrabs
		if w := f.get(t, "/api/entries/154587/grabs", &e); w.Code != http.StatusOK || len(e.Grabs) != 2 {
			t.Fatalf("the grabs = %d %+v, want a list per arr", w.Code, e.Grabs)
		}
		if took := time.Since(start); took != 8*time.Second {
			t.Errorf("the call took %v, want the 8s of one arr", took)
		}
	})
}
