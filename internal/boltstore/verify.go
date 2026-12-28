package boltstore

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/cplieger/bolttable"
)

// errUndecodable names the undecodable rows Verify counted, for the corrupt
// set's ERROR line; Verify reports no key.
var errUndecodable = errors.New("store: verify found rows that do not decode")

// Verify rescans every table and repairs every index and counter mismatch
// with one store verify repaired WARN each. A table holding an undecodable
// row joins the corrupt set, as a read meeting the row would; the next
// start resets a derived one. Its error is the rescan's.
func (st *Store) Verify(ctx context.Context) error {
	undecodable, err := st.verify(ctx)
	for _, table := range undecodable {
		st.noteCorrupt("verify", table, errUndecodable)
	}
	return err
}

// Inspect rescans every table and reports each mismatch, repairing nothing
// and marking nothing corrupt.
func (st *Store) Inspect(ctx context.Context) (bolttable.VerifyReport, error) {
	return st.db.Verify(ctx, false)
}

// verifyAtOpen is Verify at Open: it returns the derived namespaces holding
// an undecodable row, for this same Open to reset, and only a durable table
// joins the corrupt set. A failed rescan does not fail Open.
func (st *Store) verifyAtOpen() []string {
	undecodable, err := st.verify(context.Background())
	if err != nil {
		slog.Error("store verify at open failed", "error", err)
	}
	var derived []string
	for _, table := range undecodable {
		ns, _, _ := strings.Cut(table, ".")
		if st.schema.class[ns] != Derived {
			st.noteCorrupt("verify", table, errUndecodable)
			continue
		}
		if !slices.Contains(derived, ns) {
			derived = append(derived, ns)
		}
	}
	return derived
}

// verify runs bolttable's read-only Verify and, when it found an index or
// counter mismatch, the repairing one, returning the tables holding an
// undecodable row.
func (st *Store) verify(ctx context.Context) ([]string, error) {
	rep, err := st.db.Verify(ctx, false)
	if err != nil {
		return nil, err
	}
	var undecodable []string
	repair := false
	for _, m := range rep.Mismatches {
		// A counter's mismatch also counts the rows its sum skipped; the
		// table's own entry is the one that names the corrupt table.
		if m.Undecodable > 0 && st.schema.isTable(m.Name) {
			undecodable = append(undecodable, m.Name)
		}
		if m.Missing+m.Extra > 0 {
			repair = true
		}
	}
	if !repair {
		return undecodable, nil
	}
	rep, err = st.db.Verify(ctx, true)
	if err != nil {
		return undecodable, err
	}
	logRepairs(rep)
	return undecodable, nil
}

func logRepairs(rep bolttable.VerifyReport) {
	for _, m := range rep.Mismatches {
		if m.Repaired {
			slog.Warn("store verify repaired", "table", m.Name, "missing", m.Missing, "extra", m.Extra)
		}
	}
}
