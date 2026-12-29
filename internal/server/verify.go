package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// EntryVerifier runs the entry open check of one AniList entry, answering
// one CopyCheck per copy that names an arr item.
type EntryVerifier interface {
	VerifyEntry(ctx context.Context, aniListID int) ([]scout.CopyCheck, error)
}

// verifyRoute is entries.verify. Each call reads the arrs itself; a copy
// answering updated or gone queues the entry's re-check, which writes what
// the check found.
type verifyRoute struct {
	rd    *Reads
	check EntryVerifier
	pr    *passRoutes
}

func (vr *verifyRoute) verify(ctx context.Context, c httpwire.Call[wire.EntryParams, none, none, none]) (wire.EntryChecked, error) {
	id := int(c.Params.ALID)
	if _, err := vr.rd.storedEntry(ctx, id, nil); err != nil {
		return wire.EntryChecked{}, err
	}
	checks, err := vr.check.VerifyEntry(ctx, id)
	if err != nil {
		return wire.EntryChecked{}, err
	}
	out := wire.EntryChecked{Copies: make([]wire.CopyChecked, 0, len(checks))}
	changed := false
	for i := range checks {
		w, err := vr.project(&checks[i])
		if err != nil {
			return wire.EntryChecked{}, err
		}
		out.Copies = append(out.Copies, w)
		changed = changed || checks[i].Answer == scout.CheckUpdated || checks[i].Answer == scout.CheckGone
	}
	if !changed {
		return out, nil
	}
	// Start refuses while this entry's re-check or a full check is queued or
	// running; a queued one reads the arrs after this check, and the next open
	// queues again after a running one.
	if _, err := vr.pr.queueRecheck(ctx, id); err != nil && !errors.Is(err, passes.ErrJobRunning) {
		return wire.EntryChecked{}, err
	}
	return out, nil
}

func (vr *verifyRoute) project(c *scout.CopyCheck) (wire.CopyChecked, error) {
	w := wire.CopyChecked{Answer: wire.OpenCheck(c.Answer), Arr: wire.Arr(c.Key.Arr)}
	switch c.Answer {
	case scout.CheckError:
		f, ok := wireFailure(vr.rd.redactor(), &c.Failure)
		if !ok {
			return w, fmt.Errorf("entry check of %s: failure %q has no wire class", c.Key.Arr, c.Failure.Code)
		}
		w.Failure = &f
	case scout.CheckUpdated:
		it := projectItem(&c.Item)
		w.Item = &it
	case scout.CheckSame, scout.CheckGone:
	}
	return w, nil
}
