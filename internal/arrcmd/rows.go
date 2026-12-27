package arrcmd

import (
	"encoding/binary"
	"slices"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// batchRow is a Batch as arr.grab_batches keeps it. Lines are keyed by
// their place in the selection, so the row has no order of its own to keep.
type batchRow struct {
	Lines          map[int]lineRow `json:"lines,omitempty"`
	State          string          `json:"state"`
	CredentialKind string          `json:"credential_kind"`
	CredentialID   string          `json:"credential_id"`
	Started        store.Millis    `json:"started"`
	Ended          store.Millis    `json:"ended,omitempty"`
}

type lineRow struct {
	Arr        string   `json:"arr"`
	State      string   `json:"state"`
	Reason     string   `json:"reason,omitempty"`
	Code       string   `json:"code,omitempty"`
	OfferID    string   `json:"offer_id,omitempty"`
	Title      string   `json:"title,omitempty"`
	Indexer    string   `json:"indexer,omitempty"`
	Verdict    string   `json:"verdict,omitempty"`
	Rejections []string `json:"rejections,omitempty"`
	AniListID  int      `json:"al_id"`
	OfferIndex int      `json:"offer_index,omitempty"`
}

// Canonicalize sorts each line's rejections, the arr's texts, which the
// panel shows as a list with no order of its own.
func (r *batchRow) Canonicalize() {
	if len(r.Lines) == 0 {
		r.Lines = nil
		return
	}
	lines := make(map[int]lineRow, len(r.Lines))
	for i := range r.Lines {
		l := r.Lines[i]
		l.Rejections = sortedSet(l.Rejections)
		lines[i] = l
	}
	r.Lines = lines
}

// redactText puts every line's rejections, the arr's words, through redact
// before r is stored, the lines the write carries from the stored row
// included, so every write meets the rule held now.
func (r *batchRow) redactText(redact arrwalk.Redact) {
	for i := range r.Lines {
		l := r.Lines[i]
		l.Rejections = redact.All(l.Rejections)
		r.Lines[i] = l
	}
}

// lineRowOf is l as the batch row keeps it.
func lineRowOf(l *Line) lineRow {
	return lineRow{
		Arr: l.Copy.Arr, AniListID: l.Copy.AniListID, State: string(l.State), Reason: l.Reason, Code: l.Code,
		OfferID: l.OfferID, OfferIndex: l.OfferIndex, Title: l.Offered.Title, Indexer: l.Offered.Indexer,
		Verdict: l.Offered.Verdict, Rejections: slices.Clone(l.Offered.Rejections),
	}
}

func (l *lineRow) line() Line {
	return Line{
		Copy: view.Key{Arr: l.Arr, AniListID: l.AniListID}, State: LineState(l.State), Reason: l.Reason, Code: l.Code,
		OfferID: l.OfferID, OfferIndex: l.OfferIndex,
		Offered: Offered{Title: l.Title, Indexer: l.Indexer, Verdict: l.Verdict, Rejections: slices.Clone(l.Rejections)},
	}
}

func sortedSet(xs []string) []string {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.Sort(out)
	return slices.Compact(out)
}

func runningEntries(_ uint64, v *batchRow) []bolttable.Entry {
	if BatchState(v.State) != BatchRunning {
		return nil
	}
	return []bolttable.Entry{{Key: millisKey(v.Started)}}
}

func endedEntries(_ uint64, v *batchRow) []bolttable.Entry {
	if v.Ended == 0 {
		return nil
	}
	return []bolttable.Entry{{Key: millisKey(v.Ended)}}
}

func millisKey(m store.Millis) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(m)) //nolint:gosec // a stored time is after the epoch
}
