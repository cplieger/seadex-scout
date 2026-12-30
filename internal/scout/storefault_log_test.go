package scout

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestStoreFaultsAreLoggedOnce: an unknown write and a damaged file already
// have the store's ERROR, so the scout adds no line; any other store error
// is one WARN naming it, never an ERROR.
func TestStoreFaultsAreLoggedOnce(t *testing.T) {
	loggedByStore := map[string]error{
		"a write fault":  fmt.Errorf("publish: %w", store.ErrUnknown),
		"a damaged file": fmt.Errorf("publish: %w", store.ErrDamaged),
	}
	for name, err := range loggedByStore {
		t.Run(name+" on save", func(t *testing.T) {
			logger, rec := capture.New()
			s := newScout(&Deps{Logger: logger, Store: &fakeStore{saveErr: err}})
			s.save(t.Context(), &State{})
			if rec.Len() != 0 {
				t.Errorf("save logged %v, want nothing beside the store's ERROR", rec.Messages())
			}
		})
		t.Run(name+" on load", func(t *testing.T) {
			logger, rec := capture.New()
			s := newScout(&Deps{Logger: logger, Store: &fakeStore{loadErr: err}})
			s.loadState(t.Context())
			if rec.Len() != 0 {
				t.Errorf("loadState logged %v, want nothing beside the store's ERROR", rec.Messages())
			}
		})
		for kind, msg := range map[passes.Kind]string{passes.KindReevaluate: "re-evaluate", passes.KindEntry: "entry re-check"} {
			t.Run(name+" on a "+msg+" load", func(t *testing.T) {
				logger, rec := capture.New()
				s := newScout(&Deps{Logger: logger, Store: &fakeStore{loadErr: err}})
				s.Run(t.Context(), passes.Request{Kind: kind, AniListIDs: []int{1}})
				if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
					t.Errorf("%s logged %d ERROR lines (%v), want none beside the store's", msg, n, rec.Messages())
				}
			})
		}
	}
	plain := errors.New("disk said no")
	t.Run("another error on save", func(t *testing.T) {
		logger, rec := capture.New()
		s := newScout(&Deps{Logger: logger, Store: &fakeStore{saveErr: plain}})
		s.save(t.Context(), &State{})
		if n := rec.CountLevel(slog.LevelWarn, "publish not stored"); n != 1 {
			t.Errorf("publish not stored WARN = %d, want 1 (%v)", n, rec.Messages())
		}
		if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
			t.Errorf("save logged %d ERROR lines, want 0", n)
		}
	})
	t.Run("another error on load", func(t *testing.T) {
		logger, rec := capture.New()
		s := newScout(&Deps{Logger: logger, Store: &fakeStore{loadErr: plain}})
		s.loadState(t.Context())
		if n := rec.CountLevel(slog.LevelWarn, "stored state not read; the check ends"); n != 1 {
			t.Errorf("stored state not read WARN = %d, want 1 (%v)", n, rec.Messages())
		}
		if n := rec.CountLevel(slog.LevelError, ""); n != 0 {
			t.Errorf("loadState logged %d ERROR lines, want 0", n)
		}
	})
}
