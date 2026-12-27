package server

import (
	"context"
	"errors"
	"strconv"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Ignores is the Filters part's ignore list writer.
type Ignores interface {
	// SetIgnored adds aniListID to the ignore list, or removes it, as a
	// Filters save that re-judges in its own transaction. A list that
	// already says so writes nothing and answers the stored version.
	SetIgnored(ctx context.Context, aniListID int, ignored bool) (settings.Saved, error)
}

// triageRoutes are the dismissal, ignore and last-seen routes.
type triageRoutes struct {
	cmd     *triage.Commands
	ignores Ignores
}

func keyOf(arr wire.Arr, id wire.ALID) view.Key {
	return view.Key{Arr: string(arr), AniListID: int(id)}
}

func (tr *triageRoutes) set(ctx context.Context, c httpwire.Call[wire.DismissalParams, none, wire.DismissalSet, none]) (wire.Dismissal, error) {
	k := keyOf(c.Params.Arr, c.Params.ALID)
	d, err := tr.cmd.Dismiss(ctx, k, string(c.Body.ReleaseKey))
	if err != nil {
		return wire.Dismissal{}, err
	}
	return projectDismissal(k, &d), nil
}

func (tr *triageRoutes) clear(ctx context.Context, c httpwire.Call[wire.DismissalParams, none, none, none]) (none, error) {
	return none{}, tr.cmd.ShowAgain(ctx, keyOf(c.Params.Arr, c.Params.ALID))
}

// dismissOutcomes are the bulk outcomes of the triage refusals.
var dismissOutcomes = []struct {
	err     error
	outcome wire.DismissalOutcome
}{
	{triage.ErrNoCopy, wire.OutcomeNotFound},
	{triage.ErrNothingToDismiss, wire.OutcomeNothingToDismiss},
	{triage.ErrFindingChanged, wire.OutcomeChanged},
}

func (tr *triageRoutes) bulkSet(ctx context.Context, c httpwire.Call[none, none, wire.DismissalBulkSet, none]) (wire.DismissalBulkResult, error) {
	items := make([]triage.BulkItem, len(c.Body.Items))
	keys := make([]view.Key, len(items))
	for i, it := range c.Body.Items {
		keys[i] = keyOf(it.Arr, it.ALID)
		items[i] = triage.BulkItem{Key: keys[i], ReleaseKey: string(it.ReleaseKey)}
	}
	if err := refuseDuplicates(keys); err != nil {
		return wire.DismissalBulkResult{}, err
	}
	refused, err := tr.cmd.DismissAll(ctx, items)
	return bulkResult(keys, refused, wire.OutcomeDismissed), err
}

func (tr *triageRoutes) bulkClear(ctx context.Context, c httpwire.Call[none, none, wire.DismissalBulkClear, none]) (wire.DismissalBulkResult, error) {
	keys := make([]view.Key, len(c.Body.Items))
	for i, it := range c.Body.Items {
		keys[i] = keyOf(it.Arr, it.ALID)
	}
	if err := refuseDuplicates(keys); err != nil {
		return wire.DismissalBulkResult{}, err
	}
	refused, err := tr.cmd.ShowAgainAll(ctx, keys)
	return bulkResult(keys, refused, wire.OutcomeRestored), err
}

// refuseDuplicates refuses a body that lists one copy twice, before any
// write.
func refuseDuplicates(keys []view.Key) error {
	seen := make(map[view.Key]bool, len(keys))
	for i, k := range keys {
		if seen[k] {
			return &httpwire.Error{Code: wire.CodeDuplicateItem, Message: "a copy is listed twice", Fields: []errcode.Field{
				{Path: "items[" + strconv.Itoa(i) + "]", Code: errcode.FieldDuplicate},
			}}
		}
		seen[k] = true
	}
	return nil
}

// bulkResult answers each copy's outcome in keys' order: done where it was
// not refused; skipped counts the rest.
func bulkResult(keys []view.Key, refused []error, done wire.DismissalOutcome) wire.DismissalBulkResult {
	if refused == nil {
		return wire.DismissalBulkResult{}
	}
	out := wire.DismissalBulkResult{Items: make([]wire.DismissalResult, len(keys))}
	for i, k := range keys {
		o := done
		for _, r := range dismissOutcomes {
			if errors.Is(refused[i], r.err) {
				o = r.outcome
			}
		}
		if o != done {
			out.Skipped++
		}
		out.Items[i] = wire.DismissalResult{ALID: wire.ALID(k.AniListID), Arr: wire.Arr(k.Arr), Outcome: o}
	}
	return out
}

func (tr *triageRoutes) ignore(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (wire.IgnoreSaved, error) {
	return tr.setIgnored(ctx, c.Params.ALID, true)
}

func (tr *triageRoutes) unignore(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (wire.IgnoreSaved, error) {
	return tr.setIgnored(ctx, c.Params.ALID, false)
}

func (tr *triageRoutes) setIgnored(ctx context.Context, id wire.ALID, ignored bool) (wire.IgnoreSaved, error) {
	saved, err := tr.ignores.SetIgnored(ctx, int(id), ignored)
	if err != nil {
		return wire.IgnoreSaved{}, err
	}
	return wire.IgnoreSaved{Version: wire.FromStore[wire.RowVersion](saved.Version), Changed: wire.Count(saved.Rejudged.Changed)}, nil
}

func (tr *triageRoutes) markSeen(ctx context.Context, c httpwire.Call[none, none, wire.LastSeenSet, none]) (wire.LastSeen, error) {
	user := userIDOf(ctx)
	seq := wire.ToStore(c.Body.Seq)
	m, err := tr.cmd.MarkSeen(ctx, user, seq)
	return projectMark(&m), err
}

func (tr *triageRoutes) undoSeen(ctx context.Context, c httpwire.Call[none, none, wire.LastSeenUndo, none]) (wire.LastSeen, error) {
	user := userIDOf(ctx)
	of := wire.ToStore(c.Body.UndoOf)
	m, err := tr.cmd.UndoSeen(ctx, user, of)
	return projectMark(&m), err
}
