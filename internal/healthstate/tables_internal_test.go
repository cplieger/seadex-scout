package healthstate

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// secondFactorOn is a Security part requiring a second factor.
func secondFactorOn(*bolttable.ReadTx) (bool, error) { return false, nil }

// TestBySeqMissingEpisode pins that a by_seq entry naming an absent
// problems row fails the scan as a corrupt health.problems, never a short
// problems list. bolttable writes an index with its table and Open's
// Verify repairs a stale entry, so the disagreement is built from a second
// table's index: ghost holds episodes 1 to 3, health.problems only 1 and 3.
func TestBySeqMissingEpisode(t *testing.T) {
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	tables, err := Declare(s, secondFactorOn, func(s string) string { return s })
	if err != nil {
		t.Fatal(err)
	}
	ghost, err := store.Define[uint64, problemRow](s, store.TableSpec{Namespace: store.NSHealth, Name: "ghost", Prefix: 0x1F}, bolttable.Uint64Key{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	ghostSeq, err := bolttable.DefineIndex(ghost, "ghost.by_seq", bolttable.IndexOptions{Unique: true, Version: 1}, seqEntries)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	op := store.Op{Name: "test.ghost", Kind: store.KindObserve}
	err = st.Write(t.Context(), op, func(tx *store.Tx) error {
		for id := uint64(1); id <= 3; id++ {
			row := problemRow{Component: "scout", Worst: Degraded, Started: 1, Ended: 2, Seq: id}
			if err := ghost.Put(tx.Tx, id, &row); err != nil {
				return err
			}
			if id != 2 {
				if err := tables.problems.Put(tx.Tx, id, &row); err != nil {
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
	broken.bySeq = ghostSeq
	var seen []uint64
	err = st.View(t.Context(), func(r *bolttable.ReadTx) error {
		return broken.BySeq(r, &bolttable.Range{}, func(e *Episode) (bool, error) {
			seen = append(seen, e.ID)
			return true, nil
		})
	})
	if !errors.Is(err, bolttable.ErrCorrupt) {
		t.Fatalf("err = %v, episodes %v; want ErrCorrupt", err, seen)
	}
	if c := st.Corrupt(); !slices.Equal(c, []string{"health.problems"}) {
		t.Errorf("corrupt = %v, want [health.problems]", c)
	}
}

// TestWholeReadWithSameFacts pins that a whole read repeating the stored
// facts rewrites only the read: AsOf moves, ChangedAt and OKAt stay.
func TestWholeReadWithSameFacts(t *testing.T) {
	t1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	for _, c := range []struct {
		observe func(*Tables, *store.Tx, time.Time) error
		name    string
		id      string
	}{
		{name: "arr", id: ComponentID(KindArr, "sonarr"), observe: func(h *Tables, tx *store.Tx, now time.Time) error {
			_, err := h.ObserveArr(tx, "sonarr", ArrFacts{Configured: true, Walk: WalkComplete}, nil, now)
			return err
		}},
		{name: "seadex", id: ComponentID(KindSeaDex, ""), observe: func(h *Tables, tx *store.Tx, now time.Time) error {
			_, err := h.ObserveSeaDex(tx, SeaDexFacts{Observed: true, Fetched: true}, now)
			return err
		}},
		{name: "anilist", id: ComponentID(KindAniList, ""), observe: func(h *Tables, tx *store.Tx, now time.Time) error {
			_, err := h.ObserveAniList(tx, AniListFacts{Observed: true}, now)
			return err
		}},
		{name: "mapping", id: ComponentID(KindMapping, ""), observe: func(h *Tables, tx *store.Tx, now time.Time) error {
			_, err := h.ObserveMapping(tx, &MappingFacts{Observed: true}, now)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := store.NewSchema()
			if err != nil {
				t.Fatal(err)
			}
			h, err := Declare(s, secondFactorOn, func(s string) string { return s })
			if err != nil {
				t.Fatal(err)
			}
			st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			op := store.Op{Name: "test.observe", Kind: store.KindObserve}
			for _, now := range []time.Time{t1, t2} {
				if err := st.Write(t.Context(), op, func(tx *store.Tx) error { return c.observe(h, tx, now) }); err != nil {
					t.Fatal(err)
				}
			}
			var row observationRow
			err = st.View(t.Context(), func(r *bolttable.ReadTx) error {
				var err error
				row, _, err = h.observations.Get(r, []byte(c.id))
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			at1, at2 := store.MillisOf(t1), store.MillisOf(t2)
			if row.ChangedAt != at1 || row.OKAt != at1 || row.Read.AsOf != at2 {
				t.Errorf("changed_at %d, ok_at %d, read as_of %d; want %d, %d, %d", row.ChangedAt, row.OKAt, row.Read.AsOf, at1, at1, at2)
			}
		})
	}
}
