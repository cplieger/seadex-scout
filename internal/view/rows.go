package view

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
)

// copyRow is one copies row: the state fields Put owns, then the shape's
// body. A hidden row carries no Judged; a kept row carries the judged body
// it was kept from.
type copyRow struct {
	Shape        Shape        `json:"shape"`
	LastChange   LastChange   `json:"last_change"`
	Title        string       `json:"title,omitempty"`
	HiddenReason string       `json:"hidden_reason,omitempty"`
	KeptReason   string       `json:"kept_reason,omitempty"`
	Judged       Judged       `json:"judged,omitzero"`
	StateSince   store.Millis `json:"state_since"`
	KeptFrom     store.Millis `json:"kept_from,omitempty"`
	StateSeq     uint64       `json:"state_seq"`
	Version      uint64       `json:"version"`
	Item         uint64       `json:"item"`
	Year         int          `json:"year,omitempty"`
	Baseline     bool         `json:"baseline,omitempty"`
}

func (r *copyRow) Canonicalize() { r.Judged.canonicalize() }

// rowOf is next's row with the caller's state fields dropped and every
// field its shape does not carry cleared.
func rowOf(next *Copy) (copyRow, error) {
	if next.Item < 0 {
		return copyRow{}, fmt.Errorf("view: copy names item %d", next.Item)
	}
	r := copyRow{Shape: next.Shape, Title: next.Title, Judged: next.Judged, Item: uint64(next.Item), Year: next.Year}
	switch next.Shape {
	case ShapeJudged:
	case ShapeHidden:
		r.HiddenReason, r.Judged = next.HiddenReason, Judged{}
	case ShapeKept:
		r.KeptReason, r.KeptFrom = next.KeptReason, millisOf(next.KeptFrom)
	default:
		return copyRow{}, fmt.Errorf("view: copy shape %q is not judged, hidden or kept", next.Shape)
	}
	return r, nil
}

func copyOf(r *copyRow) Copy {
	return Copy{
		StateSince: timeOf(r.StateSince), KeptFrom: timeOf(r.KeptFrom), Shape: r.Shape, LastChange: r.LastChange,
		Title: r.Title, HiddenReason: r.HiddenReason, KeptReason: r.KeptReason, Judged: r.Judged,
		StateSeq: r.StateSeq, Version: r.Version, Item: int(r.Item), Year: r.Year, Baseline: r.Baseline, //nolint:gosec // rowOf refuses a negative item
	}
}

func releaseKeyOf(s Shape, j *Judged) string {
	if s == ShapeHidden {
		return ""
	}
	return j.ReleaseKey
}

// millisOf stores the zero time as 0, so it reads back as the zero time.
func millisOf(t time.Time) store.Millis {
	if t.IsZero() {
		return 0
	}
	return store.MillisOf(t)
}

func timeOf(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}

func (j *Judged) canonicalize() {
	j.Scope.Episodes = sortedBy(j.Scope.Episodes, func(a, b Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	j.Aired = sortedBy(j.Aired, func(a, b Episode) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	j.Holds.Groups = sortedBy(j.Holds.Groups, cmp.Compare[string])
	j.Holds.canonicalize()
	j.Offers = sortedBy(j.Offers, func(a, b Offer) int { return cmp.Compare(a.Pos, b.Pos) })
	j.Releases = sortedBy(j.Releases, func(a, b FeedRelease) int { return cmp.Compare(a.Release, b.Release) })
	j.Feed = nil
}

// canonicalize zeroes each size or count its flag marks unknown, so an
// unknown value has one encoding.
func (h *Holds) canonicalize() {
	if !h.BytesKnown {
		h.Bytes = 0
	}
	if !h.EpisodesKnown {
		h.Episodes = 0
	}
	if !h.SpecialsKnown {
		h.Specials = 0
	}
}

// metaRow is the one view_meta row.
type metaRow struct {
	Parts     map[string]uint64 `json:"parts,omitempty"`
	Build     string            `json:"build,omitempty"`
	Overrides uint64            `json:"overrides,omitempty"`
}

func (r *metaRow) Canonicalize() {
	if len(r.Parts) == 0 {
		r.Parts = nil
	}
}

// sortedBy returns a sorted clone of xs, nil when xs is empty, so the
// caller's slice is never reordered.
func sortedBy[T any](xs []T, c func(a, b T) int) []T {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.SortStableFunc(out, c)
	return out
}
