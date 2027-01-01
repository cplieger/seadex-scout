package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// Millis is a stored time: milliseconds since the Unix epoch, UTC. 0 is no
// time.
type Millis int64

// MillisOf converts t, truncating below the millisecond.
func MillisOf(t time.Time) Millis { return Millis(t.UnixMilli()) }

// Time returns m in UTC.
func (m Millis) Time() time.Time { return time.UnixMilli(int64(m)).UTC() }

// MillisOrZero is MillisOf, 0 for the zero time.
func MillisOrZero(t time.Time) Millis {
	if t.IsZero() {
		return 0
	}
	return MillisOf(t)
}

// TimeOrZero is Time, the zero time for 0.
func (m Millis) TimeOrZero() time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}

// ReadTx is one moment of the file: every query on it sees the same state.
// It carries the context of the read or the write it belongs to, and ends
// with it.
type ReadTx struct {
	ctx context.Context //nolint:containedctx // the transaction's own, as database/sql keeps it
	tx  *sqlitestore.Tx
}

// SQL is r for a library that reads the file with statements of its own.
func (r *ReadTx) SQL() (context.Context, *sqlitestore.Tx) { return r.ctx, r.tx }

// Scan is a row's columns read into dest, in the query's order.
type Scan func(dest ...any) error

// All reads every row of query into a T.
func All[T any](r *ReadTx, scan func(Scan) (T, error), query string, args ...any) ([]T, error) {
	return sqlitestore.All(r.ctx, r.tx, func(rows *sql.Rows) (T, error) { return scan(rows.Scan) }, query, args...)
}

// One reads the first row of query into a T, found false for none.
func One[T any](r *ReadTx, scan func(Scan) (T, error), query string, args ...any) (v T, found bool, err error) {
	return sqlitestore.One(r.ctx, r.tx, func(rows *sql.Rows) (T, error) { return scan(rows.Scan) }, query, args...)
}

// Each calls do for each row of query and stops at its first error.
func Each(r *ReadTx, do func(Scan) error, query string, args ...any) error {
	return sqlitestore.Each(r.ctx, r.tx, func(rows *sql.Rows) error { return do(rows.Scan) }, query, args...)
}

// Value reads the one column of the first row of query, the zero T for none.
func Value[T any](r *ReadTx, query string, args ...any) (T, error) {
	v, _, err := One(r, Column[T], query, args...)
	return v, err
}

// Column scans a row of one column.
func Column[T any](scan Scan) (v T, err error) {
	err = scan(&v)
	return v, err
}

// Body scans a row whose one column is a JSON text.
func Body[T any](scan Scan) (v T, err error) {
	err = scan(JSON(&v))
	return v, err
}

// JSON is a column holding v as JSON text: v itself as an argument, a
// pointer to it as a scan target. Go writes a struct's fields and a map's
// keys in one order, so equal values are equal texts.
func JSON(v any) any { return jsonColumn{v} }

// Text is the text JSON stores for v.
func Text(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

type jsonColumn struct{ v any }

var (
	_ driver.Valuer = jsonColumn{}
	_ sql.Scanner   = jsonColumn{}
)

// Value implements driver.Valuer.
func (c jsonColumn) Value() (driver.Value, error) { return Text(c.v) }

// Scan implements sql.Scanner.
func (c jsonColumn) Scan(src any) error {
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("store: a JSON column holds %T", src)
	}
	reflect.ValueOf(c.v).Elem().SetZero()
	return json.Unmarshal([]byte(text), c.v)
}

// SeqHead is the change sequence's head: every seq a row carries is at most
// this value.
func (r *ReadTx) SeqHead() (uint64, error) { return Value[uint64](r, "select seq from meta") }

// Tx is the transaction a Write body runs in.
type Tx struct {
	topics  map[string][]string // by topic, whose rows changed
	r       ReadTx
	op      Op
	after   []func()
	lines   []line
	seq     uint64
	stamped bool
}

// line is a record that waits for its transaction, and where it goes then.
type line struct {
	to  slog.Handler
	rec slog.Record
}

// Read is the transaction for the functions that only read: they see what
// it has written.
func (tx *Tx) Read() *ReadTx { return &tx.r }

// Exec runs a statement and answers how many rows it changed.
func (tx *Tx) Exec(query string, args ...any) (int64, error) {
	res, err := tx.r.tx.ExecContext(tx.r.ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Insert runs an insert into a table that numbers its rows and answers the
// new row's number.
func (tx *Tx) Insert(query string, args ...any) (uint64, error) {
	res, err := tx.r.tx.ExecContext(tx.r.ctx, query, args...)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	return uint64(id), err //nolint:gosec // a row number is positive
}

// Changed says that this transaction changed what topics name; an open page
// hears of it once the write is on the disk.
func (tx *Tx) Changed(topics ...string) {
	for _, t := range topics {
		tx.ChangedOf(t)
	}
}

// ChangedOf is Changed for one topic of persons, naming whose rows changed.
func (tx *Tx) ChangedOf(topic string, persons ...string) {
	if tx.topics == nil {
		tx.topics = map[string][]string{}
	}
	tx.topics[topic] = append(tx.topics[topic], persons...)
}

// ExecFor is Exec for a statement whose changed rows are what topics name.
func (tx *Tx) ExecFor(topics []string, query string, args ...any) (int64, error) {
	n, err := tx.Exec(query, args...)
	if n > 0 {
		tx.Changed(topics...)
	}
	return n, err
}

// Seq returns this transaction's change sequence value, one above the head
// it started from; every call in one transaction returns the same value.
func (tx *Tx) Seq() (uint64, error) {
	if tx.stamped {
		return tx.seq, nil
	}
	seq, _, err := One(&tx.r, Column[uint64], "update meta set seq = seq + 1 returning seq")
	if err != nil {
		return 0, err
	}
	tx.seq, tx.stamped = seq, true
	return seq, nil
}

// Head returns the change sequence's head as this transaction sees it. It
// stamps nothing.
func (tx *Tx) Head() (uint64, error) { return tx.r.SeqHead() }

// AfterCommit runs fn once this transaction is on the disk, before the next
// write begins and before its lines are written.
func (tx *Tx) AfterCommit(fn func()) { tx.after = append(tx.after, fn) }

// Log is a logger whose lines are written once this transaction is on the disk, and never
// when it is not.
func (tx *Tx) Log() *slog.Logger { return tx.LogTo(slog.Default()) }

// LogTo is Log through log rather than the default logger, for a component that logs
// through its own.
func (tx *Tx) LogTo(log *slog.Logger) *slog.Logger {
	return slog.New(waiting{tx: tx, to: log.Handler()})
}

// waiting is the handler of Tx.Log.
type waiting struct {
	tx *Tx
	to slog.Handler
}

func (w waiting) Enabled(ctx context.Context, level slog.Level) bool { return w.to.Enabled(ctx, level) }

func (w waiting) Handle(_ context.Context, rec slog.Record) error { //nolint:gocritic // hugeParam: slog's own form
	w.tx.lines = append(w.tx.lines, line{to: w.to, rec: rec.Clone()})
	return nil
}

func (w waiting) WithAttrs(attrs []slog.Attr) slog.Handler {
	return waiting{tx: w.tx, to: w.to.WithAttrs(attrs)}
}

func (w waiting) WithGroup(name string) slog.Handler {
	return waiting{tx: w.tx, to: w.to.WithGroup(name)}
}
