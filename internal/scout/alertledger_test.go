package scout

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// ledgerCall is one call a publish made of its alert ledger.
type ledgerCall struct {
	at     time.Time
	gone   inputs.Gone
	ignore map[int]struct{}
	name   string
	copies []view.Key
	full   bool
}

// recordLedger makes s's publishes record their alert ledger calls.
func recordLedger(s *StoreState) *[]ledgerCall {
	var calls []ledgerCall
	s.t.Alerts = AlertLedger{
		Gate: func(_ *store.Tx, s AlertScope) error {
			calls = append(calls, ledgerCall{name: "Gate", copies: slices.Clone(s.Copies), at: s.Now, full: s.FullCheck, ignore: s.Ignore})
			return nil
		},
		MarkGone: func(_ *store.Tx, gone inputs.Gone, now time.Time) error {
			calls = append(calls, ledgerCall{name: "MarkGone", gone: gone, at: now})
			return nil
		},
	}
	return &calls
}

func names(calls []ledgerCall) []string {
	out := make([]string, len(calls))
	for i := range calls {
		out[i] = calls[i].name
	}
	return out
}

func TestPublishGatesTheAlertLedger(t *testing.T) {
	frieren := view.Key{Arr: library.ArrSonarr, AniListID: 154587}
	dandadan := view.Key{Arr: library.ArrSonarr, AniListID: 171018}
	radarr := view.Key{Arr: library.ArrRadarr, AniListID: 154587}
	judged := view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Item: 7, Judged: view.Judged{Verdict: "have_best", Action: "none_at_best"}}
	listed := seadex.Torrent{InfoHash: "0123456789abcdef0123456789abcdef01234567", Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}
	catalogue := []seadex.Entry{{AniListID: 154587, Torrents: []seadex.Torrent{listed}}}
	at := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

	// seeded is a store holding the copies of frieren and radarr, its
	// recorder reset after that first publish.
	seeded := func(t *testing.T) (*StoreState, *[]ledgerCall) {
		t.Helper()
		s := newStoreState(t)
		calls := recordLedger(s)
		first := &State{Judgement: &Judgement{Now: at, Copies: map[view.Key]view.Copy{frieren: judged, radarr: judged}}}
		if err := s.Save(t.Context(), asLoaded(t, s, first)); err != nil {
			t.Fatal(err)
		}
		*calls = nil
		return s, calls
	}

	t.Run("a full check marks the gone releases, then gates every copy it put or deleted", func(t *testing.T) {
		s, calls := seeded(t)
		later := at.Add(time.Hour)
		st := &State{
			Catalogue: &CatalogueFetch{FetchedAt: later, Entries: catalogue},
			Judgement: &Judgement{Now: later, Prune: true, Copies: map[view.Key]view.Copy{frieren: judged, dandadan: judged}},
		}
		if err := s.Save(t.Context(), asLoaded(t, s, st)); err != nil {
			t.Fatal(err)
		}
		if got := names(*calls); !slices.Equal(got, []string{"MarkGone", "Gate"}) {
			t.Fatalf("ledger calls = %v, want MarkGone then Gate", got)
		}
		mark, gate := (*calls)[0], (*calls)[1]
		if !mark.at.Equal(later) || !gate.at.Equal(later) {
			t.Errorf("MarkGone at %v, Gate at %v, want both at the judgement's time %v", mark.at, gate.at, later)
		}
		if id := finding.ReleaseIdentity(listed.InfoHash, listed.URL); mark.gone.Has(id) {
			t.Errorf("MarkGone's Gone reports the listed release %q gone", id)
		}
		if id := finding.ReleaseIdentity("", "https://nyaa.si/view/2"); !mark.gone.Has(id) {
			t.Errorf("MarkGone's Gone reports the unlisted release %q listed", id)
		}
		want := []view.Key{radarr, frieren, dandadan}
		if !slices.Equal(gate.copies, want) || !gate.full {
			t.Errorf("Gate(copies %v, full %v), want copies %v (the pruned radarr copy with the judged ones) and full", gate.copies, gate.full, want)
		}
	})

	t.Run("a window gates its copies and marks nothing gone", func(t *testing.T) {
		s, calls := seeded(t)
		st := &State{
			Catalogue: &CatalogueFetch{FetchedAt: at, Entries: catalogue, Window: true},
			Judgement: &Judgement{Now: at, Copies: map[view.Key]view.Copy{frieren: judged}},
		}
		if err := s.Save(t.Context(), asLoaded(t, s, st)); err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprint(names(*calls))
		if got != "[Gate]" || (*calls)[0].full || !slices.Equal((*calls)[0].copies, []view.Key{frieren}) {
			t.Errorf("ledger calls = %s %+v, want one Gate over frieren, not a full check", got, *calls)
		}
	})

	t.Run("a judgement that writes nothing still gates its copies", func(t *testing.T) {
		s, calls := seeded(t)
		st := &State{Judgement: &Judgement{Now: at, Copies: map[view.Key]view.Copy{frieren: judged}}}
		if err := s.Save(t.Context(), asLoaded(t, s, st)); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 1 || !slices.Equal((*calls)[0].copies, []view.Key{frieren}) {
			t.Errorf("ledger calls = %+v, want one Gate over frieren: an ignore changes no copy row", *calls)
		}
	})

	t.Run("a publish with no judgement makes no ledger call", func(t *testing.T) {
		s, calls := seeded(t)
		if err := s.Save(t.Context(), asLoaded(t, s, &State{Catalogue: &CatalogueFetch{FetchedAt: at, Entries: catalogue}})); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 0 {
			t.Errorf("ledger calls = %+v, want none", *calls)
		}
	})
}

func TestTheAlertLedgerJudgesUnderThePassPolicy(t *testing.T) {
	t.Run("a judgement carries the ignore set of the policy it was made under", func(t *testing.T) {
		s := &Scout{}
		j := s.judgeUnder(&Policy{Filters: settings.Filters{Ignore: []int{9, 5}}}, &JudgeInputs{Result: &match.Result{}, Index: mapping.NewIndex(mapping.Source{})})
		if !maps.Equal(j.Ignore, map[int]struct{}{5: {}, 9: {}}) {
			t.Errorf("Ignore = %v, want {5 9}", j.Ignore)
		}
	})
	t.Run("a publish hands Gate its judgement's ignore set", func(t *testing.T) {
		s := newStoreState(t)
		calls := recordLedger(s)
		k := view.Key{Arr: library.ArrSonarr, AniListID: 5}
		j := &Judgement{Now: time.Now(), Copies: map[view.Key]view.Copy{k: {Shape: view.ShapeJudged, Title: "x"}}, Ignore: map[int]struct{}{5: {}}}
		if err := s.Save(t.Context(), asLoaded(t, s, &State{Judgement: j})); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 1 || !maps.Equal((*calls)[0].ignore, j.Ignore) {
			t.Errorf("ledger calls = %+v, want one Gate with the ignore set %v", *calls, j.Ignore)
		}
	})
	t.Run("IgnoreSet reads the stored Filters part", func(t *testing.T) {
		s := newStoreState(t)
		s.t.Settings.Bind(settings.Hooks{Rejudge: func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil }})
		var got map[int]struct{}
		err := s.db.Write(t.Context(), OpPublish, func(tx *store.Tx) error {
			if _, err := s.t.Settings.Apply(tx, &settings.Filters{Ignore: []int{7}}, 0, time.Now()); err != nil {
				return err
			}
			var err error
			got, err = s.IgnoreSet(tx)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got, map[int]struct{}{7: {}}) {
			t.Errorf("IgnoreSet = %v, want {7}", got)
		}
	})
}
