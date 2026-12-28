package scout

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// verifyReadTimeout bounds one copy's by-id read.
const verifyReadTimeout = 10 * time.Second

// CheckAnswer is one copy's answer to the entry open check.
type CheckAnswer string

// The answers.
const (
	CheckSame    CheckAnswer = "same"
	CheckUpdated CheckAnswer = "updated"
	CheckGone    CheckAnswer = "gone"
	CheckError   CheckAnswer = "error"
)

// CopyCheck is one copy's answer. Item is what the arr returned for an
// updated copy; Failure is an error answer's class.
type CopyCheck struct {
	Answer  CheckAnswer
	Key     view.Key
	Failure arrwalk.ArrFailure
	Item    library.Item
}

// VerifyEntry is the entry open check of aniListID: it reads each stored
// copy's arr item by id, one copy at a time, and compares it with the stored
// library row. It writes nothing and sends the arrs only reads. A copy
// naming no arr item is not checked. It returns the context's error, and no
// answers, when ctx ends; it is safe to call while a pass runs.
func (s *Scout) VerifyEntry(ctx context.Context, st *StoreState, aniListID int) ([]CopyCheck, error) {
	var copies map[view.Key]view.Copy
	err := st.db.View(ctx, func(r *store.ReadTx) (err error) {
		copies, err = st.t.View.Entry(r, aniListID)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]CopyCheck, 0, len(copies))
	for _, k := range slices.SortedFunc(maps.Keys(copies), compareKeys) {
		item := copies[k].Item
		if item <= 0 {
			continue
		}
		c, err := s.verifyCopy(ctx, st, k, item)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// verifyCopy checks copy k, whose arr item is item.
func (s *Scout) verifyCopy(ctx context.Context, st *StoreState, k view.Key, item int) (CopyCheck, error) {
	var before library.Item
	var had bool
	err := st.db.View(ctx, func(r *store.ReadTx) (err error) {
		before, had, err = st.t.Inputs.LibraryItem(r, k.Arr, item)
		return err
	})
	if err != nil {
		return CopyCheck{}, err
	}
	got, found, err := s.next.Load().Library.ReadItem(ctx, arrwalk.ItemRef{Arr: k.Arr, ID: item}, verifyReadTimeout)
	if cerr := ctx.Err(); cerr != nil {
		return CopyCheck{}, cerr
	}
	check := CopyCheck{Key: k}
	switch {
	case err != nil:
		f, ok := arrwalk.Classify(err)
		if !ok {
			return CopyCheck{}, err
		}
		// With ctx alive, a deadline under the read is verifyReadTimeout's:
		// arrapi's own attempt bound is longer.
		if f.Code == arrwalk.FailureTimeout && errors.Is(err, context.DeadlineExceeded) {
			f.DeadlineMS = verifyReadTimeout.Milliseconds()
		}
		check.Answer, check.Failure = CheckError, f
	case !found:
		check.Answer = CheckGone
	case had && inputs.SameItem(&before, &got):
		check.Answer = CheckSame
	default:
		check.Answer, check.Item = CheckUpdated, got
	}
	return check, nil
}
