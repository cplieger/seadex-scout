package store

import (
	"context"
	"time"
)

// shutOut is that nobody can sign in, or since when somebody can again, zero for never. It is
// kept over a restart, since most often that is what ends it: somebody has put the key file back.
type shutOut struct {
	ended time.Time
	is    bool
}

func (st *Store) readShutOut(r *ReadTx) error {
	return Each(r, func(scan Scan) error {
		var is bool
		var at Millis
		err := scan(&is, &at)
		st.shut.Store(&shutOut{is: is, ended: at.TimeOrZero()})
		return err
	}, "select shut_out, let_in_at from meta")
}

// ShutOut is what NoteShutOut has noted last: whether nobody can sign in, and since when somebody
// can again, zero where that was never so.
func (st *Store) ShutOut() (is bool, ended time.Time) {
	s := st.shut.Load()
	return s.is, s.ended
}

var opShutOut = Op{Name: "sign_in.shut_out"}

// NoteShutOut notes whether nobody can sign in now. It writes only what is new.
func (st *Store) NoteShutOut(ctx context.Context, is bool) error {
	if was, _ := st.ShutOut(); was == is {
		return nil
	}
	next := &shutOut{is: is}
	if !is {
		next.ended = st.opts.now()
	}
	err := st.Write(ctx, opShutOut, func(tx *Tx) error {
		_, err := tx.Exec("update meta set shut_out = ?, let_in_at = ?", next.is, MillisOrZero(next.ended))
		return err
	})
	if err == nil {
		st.shut.Store(next)
	}
	return err
}
