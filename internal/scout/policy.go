package scout

import (
	"errors"
	"log/slog"
	"sync/atomic"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/audit"
	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Policy is what a judgement reads of the owner's settings: the Filters
// part and the override records, with the versions they were stored at,
// and the version of the Connections part the same read saw; a pass's
// State holds the one its arr walk was built from instead (Scout.load).
type Policy struct {
	Overrides          []mapping.Record
	Filters            settings.Filters
	FiltersVersion     uint64
	OverridesVersion   uint64
	ConnectionsVersion uint64
}

// sameVersions reports whether p and q were read at one version of each
// part: a save that committed between the two reads raised one.
func (p *Policy) sameVersions(q *Policy) bool {
	return p.FiltersVersion == q.FiltersVersion && p.OverridesVersion == q.OverridesVersion &&
		p.ConnectionsVersion == q.ConnectionsVersion
}

// filtersRead is one decoded read of the Filters part.
type filtersRead struct {
	filters settings.Filters
	version uint64
}

// overrideSet is one decoded read of the override set.
type overrideSet struct {
	records []mapping.Record
	version uint64
}

// policyMode says whether a policy read may answer a corrupt table with the
// copy this process holds.
type policyMode bool

const (
	// policyHeld is a pass's or an entry check's read.
	policyHeld policyMode = false
	// policyStrict is a save's re-judge: the save commits only a judgement
	// of the table as stored, never of a copy held from before it.
	policyStrict policyMode = true
)

// policy reads the policy r holds. Under policyHeld a table r holds corrupt
// is read as the copy this process last decoded from it, with one ERROR
// per change of state; with no such copy, or under policyStrict, the read
// fails with the ErrCorrupt naming the table, so no judgement is made under
// a guessed policy. Inside a write, pass its AfterCommit as afterCommit: a
// value the write may still roll back is kept only once it committed. A
// read-only r passes nil.
func (s *StoreState) policy(r *bolttable.ReadTx, afterCommit func(func()), mode policyMode) (Policy, error) {
	f, err := s.filters.read(afterCommit, mode, func() (filtersRead, error) { return s.readFilters(r) })
	if err != nil {
		return Policy{}, err
	}
	set, err := s.overrides.read(afterCommit, mode, func() (overrideSet, error) { return s.readOverrides(r) })
	if err != nil {
		return Policy{}, err
	}
	conn, err := s.connectionsVersion(r)
	if err != nil {
		return Policy{}, err
	}
	return Policy{
		Filters: f.filters, FiltersVersion: f.version, Overrides: set.records, OverridesVersion: set.version,
		ConnectionsVersion: conn,
	}, nil
}

// connectionsVersion is the version of the Connections part r holds, 0
// while its row does not decode: no save can commit over that row, so a
// corrupt part never reads as a save.
func (s *StoreState) connectionsVersion(r *bolttable.ReadTx) (uint64, error) {
	meta, err := s.t.Settings.Meta(r, settings.PartConnections)
	if errors.Is(err, bolttable.ErrCorrupt) {
		return 0, nil
	}
	return meta.Version, err
}

// IgnoreSet is the ignore set of the Filters part tx holds, read as a pass
// reads it: beside a corrupt row, the copy this process last decoded. A
// write that judges no copy (a dismissal) hands it to the alert ledger, so
// the ledger's firing set never meets an ignore list the passes do not.
func (s *StoreState) IgnoreSet(tx *store.Tx) (map[int]struct{}, error) {
	f, err := s.filters.read(tx.AfterCommit, policyHeld, func() (filtersRead, error) { return s.readFilters(tx.Read()) })
	if err != nil {
		return nil, err
	}
	return f.filters.IgnoreSet(), nil
}

func (s *StoreState) readFilters(r *bolttable.ReadTx) (filtersRead, error) {
	f, err := s.t.Settings.Filters(r)
	if err != nil {
		return filtersRead{}, err
	}
	meta, err := s.t.Settings.Meta(r, settings.PartFilters)
	return filtersRead{filters: f, version: meta.Version}, err
}

func (s *StoreState) readOverrides(r *bolttable.ReadTx) (overrideSet, error) {
	recs, err := s.t.Overrides.Records(r)
	if err != nil {
		return overrideSet{}, err
	}
	version, err := s.t.Overrides.SetVersion(r)
	return overrideSet{records: recs, version: version}, err
}

// heldRead is the one holder of a policy table's last decoded value. It is
// safe beside a save's re-judge.
type heldRead[T any] struct {
	last    *atomic.Pointer[T]
	failing *atomic.Bool
	// version is the version a value was stored at.
	version func(*T) uint64
	// unreadable is logged once each time the table turns unreadable.
	unreadable string
}

func newHeldRead[T any](unreadable string, version func(*T) uint64) heldRead[T] {
	return heldRead[T]{last: &atomic.Pointer[T]{}, failing: &atomic.Bool{}, version: version, unreadable: unreadable}
}

// read is read's answer, kept through afterCommit when it is set, or under
// policyHeld the value last kept when read meets a corrupt row.
func (h heldRead[T]) read(afterCommit func(func()), mode policyMode, read func() (T, error)) (T, error) {
	v, err := read()
	switch {
	case err == nil:
		keep := func() { h.keep(&v) }
		if afterCommit != nil {
			afterCommit(keep)
		} else {
			keep()
		}
		return v, nil
	case !errors.Is(err, bolttable.ErrCorrupt):
		return v, err
	}
	last := h.last.Load()
	if last == nil || mode == policyStrict {
		var zero T
		return zero, err
	}
	if h.failing.CompareAndSwap(false, true) {
		slog.Error(h.unreadable, "error", err)
	}
	return *last, nil
}

// keep holds v unless the value held is of a later version: a read-only
// read that began before a save committed may finish after it. Only a value
// it holds marks the table readable again.
func (h heldRead[T]) keep(v *T) {
	for {
		cur := h.last.Load()
		if cur != nil && h.version(cur) > h.version(v) {
			return
		}
		if h.last.CompareAndSwap(cur, v) {
			h.failing.Store(false)
			return
		}
	}
}

// comparer is the compare policy p sets.
func (p *Policy) comparer(log *slog.Logger) *compare.Comparer {
	return compare.New(compare.Config{
		Logger:    log,
		TagFilter: p.Filters.TagFilter(),
		Filter: filter.Options{
			ExcludeRemux:     p.Filters.ExcludeRemux,
			RequireDualAudio: p.Filters.RequireDualAudio,
		},
		AnimeBytes: p.Filters.AnimeBytes,
	})
}

// auditor is the verdict policy p sets.
func (p *Policy) auditor() *audit.Auditor {
	return audit.New(audit.Config{
		TagFilter:       p.Filters.TagFilter(),
		ExcludeSpecials: p.Filters.ExcludeSpecials,
		AnimeBytes:      p.Filters.AnimeBytes,
	})
}

// matcher is m under p's specials policy.
func (p *Policy) matcher(m *match.Matcher) *match.Matcher {
	return m.WithExcludeSpecials(p.Filters.ExcludeSpecials)
}

// feedInfo is the feed's per-pass input under p: idx's per-show metadata
// over lib and memo, and p's exclude tags.
func (p *Policy) feedInfo(idx *mapping.Index, lib *library.Snapshot, memo match.Memo) indexer.FeedInfo {
	info := feedInfo(idx, lib, memo)
	info.Tags = p.Filters.TagFilter()
	return info
}

// judged is one judgement made inside a publish, with what it was made from.
type judged struct {
	j        *Judgement
	feed     *indexer.Publication
	result   *match.Result
	idx      *mapping.Index
	findings []compare.Finding
	policy   Policy
}
