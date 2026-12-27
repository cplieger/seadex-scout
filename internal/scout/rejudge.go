package scout

import (
	"context"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Rejudged is what a save re-judge changed: the copies whose state it began,
// and the transaction's seq, which those copies carry as their state_seq.
type Rejudged struct {
	Changed int
	Seq     uint64
}

// Rejudge is the save re-judge, run inside the save's own transaction tx: it
// judges every copy from the stored inputs, under the settings and overrides
// tx holds, ends the dismissals the judgement makes stale, and rebuilds the
// feed from the stored catalogue. It fetches nothing, so it is safe beside a
// running pass, and touches none of the scout's per-pass state; with no
// stored catalogue it judges nothing. Over a corrupt policy table it answers
// the ErrCorrupt naming it, so the save is refused.
func (s *Scout) Rejudge(tx *store.Tx, st *StoreState) (Rejudged, error) {
	// A transaction's body runs to its end once begun, so the judging has
	// nothing to cancel.
	ctx := context.Background()
	r := tx.Read()
	in, found, err := st.storedInputs(r)
	if err != nil || !found {
		return Rejudged{}, err
	}
	pol, err := st.policy(r, tx.AfterCommit, policyStrict)
	if err != nil {
		return Rejudged{}, err
	}
	out, err := s.judgeStored(ctx, r, &pol, &in)
	if err != nil {
		return Rejudged{}, err
	}
	cw := st.copies()
	w, err := st.writeJudgement(tx, cw, out.j)
	if err != nil {
		return Rejudged{}, err
	}
	if out.feed != nil {
		if ferr := out.feed.Write(tx, nil); ferr != nil {
			return Rejudged{}, ferr
		}
	}
	if gerr := cw.gate(tx, AlertScope{Now: out.j.Now, Ignore: out.j.Ignore}); gerr != nil {
		return Rejudged{}, gerr
	}
	seq, err := tx.Seq()
	return Rejudged{Changed: w.states, Seq: seq}, err
}

// storedInputs reads the stored catalogue, library, memo and mapping cache
// through r, with the stored catalogue's fetch time when SeaDex's last
// catalogue fetch failed; found is false with no stored catalogue.
func (s *StoreState) storedInputs(r *bolttable.ReadTx) (in storedInputs, found bool, err error) {
	if in.catalogue, err = s.t.Inputs.Catalogue(r); err != nil || len(in.catalogue) == 0 {
		return storedInputs{}, false, err
	}
	if in.memo, err = s.t.Inputs.Memo(r); err != nil {
		return storedInputs{}, false, err
	}
	cache, err := s.t.Inputs.MappingCache(r)
	if err != nil {
		return storedInputs{}, false, err
	}
	in.cache = &cache
	items, _, err := s.storedLibrary(r)
	if err != nil {
		return storedInputs{}, false, err
	}
	in.library = &library.Snapshot{Items: items}
	sd, err := s.t.Health.SeaDexFacts(r)
	if err != nil {
		return storedInputs{}, false, err
	}
	if sd.CatalogueFailures > 0 {
		meta, _, err := s.t.Inputs.CatalogueMetaOf(r)
		if err != nil {
			return storedInputs{}, false, err
		}
		in.staleAt = meta.FetchedAt
	}
	return in, true, nil
}
