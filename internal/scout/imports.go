package scout

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/match"
)

// earlyReconcileAfter is how old the last full pass must be before an import
// brings the next one forward. A full pass loads SeaDex's whole catalogue from
// a community-run server, so one evening's imports share a few.
const earlyReconcileAfter = time.Hour

// importWatch is what a full pass leaves for the quick checks after it, so
// that one of them sees when a file it compared has changed. The zero value
// watches nothing: a full pass that did not end clean leaves it, because the
// degradation streaks count daily passes.
type importWatch struct {
	start time.Time
	// listed are the keys of the library items SeaDex lists.
	listed map[string]bool
	// unread are the arrs whose history could not be read since they last
	// answered.
	unread map[string]bool
}

func newImportWatch(start time.Time, matches []match.Match) importWatch {
	w := importWatch{start: start, listed: make(map[string]bool, len(matches)), unread: map[string]bool{}}
	w.add(matches)
	return w
}

// add watches the library items of matches, unless w is the zero value.
func (w *importWatch) add(matches []match.Match) {
	if w.listed == nil {
		return
	}
	for i := range matches {
		for _, it := range []*library.Item{matches[i].Item, matches[i].Uncompared} {
			if it != nil {
				w.listed[it.Key()] = true
			}
		}
	}
}

// importedSince reports whether an arr imported or deleted a file of a listed
// title since the last full pass began, once that pass is old enough. A full
// pass compares it: no other pass reads the library, or a torrent SeaDex
// edited without dating the entry. It needs both arrs and SeaDex, so while one
// of them does not answer the import waits.
func (s *Scout) importedSince(ctx context.Context) bool {
	if len(s.watch.listed) == 0 || time.Since(s.watch.start) < earlyReconcileAfter || s.unreachableRun > 0 {
		return false
	}
	var changed []any
	for _, arr := range s.library.EnabledArrs() {
		ids, err := s.library.ChangedSince(ctx, arr, s.watch.start)
		if err != nil && ctx.Err() == nil && !s.watch.unread[arr] {
			s.log.Warn("import history could not be read; each check tries again", "arr", arr, "error", logSafeUpstreamError(err), "cause", httpclient.CauseOf(err))
		}
		if s.watch.unread[arr] = err != nil; err != nil {
			return false
		}
		i := slices.IndexFunc(ids, func(id int) bool {
			item := library.Item{Arr: arr, ArrID: id}
			return s.watch.listed[item.Key()]
		})
		if i >= 0 {
			changed = []any{"arr", arr, "id", ids[i]}
		}
	}
	if changed == nil {
		return false
	}
	s.log.Info("the files of a listed title changed; running the full pass early", changed...)
	return true
}
