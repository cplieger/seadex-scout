package store

import (
	"context"

	"github.com/cplieger/go/sqlitestore"
)

// An end that nobody asked for leaves the file saying that the app serves: it was killed, it
// had no memory left, or it ended itself over a save whose end nobody knows. The next start
// counts it.

// UncleanEnds is how often the app has ended so, as this start has found it.
func (st *Store) UncleanEnds() uint64 { return st.uncleanEnds }

// CutOff is whether the last run ended so.
func (st *Store) CutOff() bool { return st.cutOff }

func (st *Store) readEnds(r *ReadTx) error {
	return Each(r, func(scan Scan) error { return scan(&st.uncleanEnds, &st.cutOff) }, "select unclean_ends + serving, serving from meta")
}

// countEnd takes the end of the last run into the count.
func countEnd(tx *Tx) error {
	_, err := tx.Exec("update meta set unclean_ends = unclean_ends + serving, serving = 0")
	return err
}

var opServing = Op{Name: "start.serving"}

// Serving notes that the app serves from now on, or with false that somebody has asked it to
// end. One that ends before it served is not counted: no metric could ever tell of it.
func (st *Store) Serving(ctx context.Context, serves bool) error {
	return st.Write(ctx, opServing, func(tx *Tx) error {
		_, err := tx.Exec("update meta set serving = ?", serves)
		return err
	})
}

// forgetEnds begins the count anew in a file of then, which was copied from an app that
// served: an older count would look like new ends.
func forgetEnds(ctx context.Context, tx *sqlitestore.Tx) error {
	_, err := tx.ExecContext(ctx, "update meta set unclean_ends = 0, serving = 0")
	return err
}
