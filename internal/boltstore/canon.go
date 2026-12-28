package boltstore

import (
	"encoding/json"
	"time"

	"github.com/cplieger/bolttable"
)

// Canonical is a pointer to a row type whose Canonicalize puts the row in
// the one form of its meaning: every empty slice or map nil, every slice
// sorted by the key the row type states. Canon encodes that form, so two
// rows with one meaning encode to the same bytes and a Put of an unchanged
// row writes nothing. Canonicalize runs on a shallow copy of the caller's
// row, so it must sort a clone, never a slice it was given.
type Canonical[V any] interface {
	*V
	Canonicalize()
}

// Canon is the codec of every app table: encoding/json over the row's
// Canonical value. Row types follow the rules TestRowTypesCanonical checks:
// omitempty on every slice and map field, no pointer, no float, no
// time.Time (use Millis).
func Canon[V any, P Canonical[V]](version uint32) bolttable.Codec[V] {
	return canon[V, P]{version: version}
}

type canon[V any, P Canonical[V]] struct{ version uint32 }

func (c canon[V, P]) Version() uint32 { return c.version }

func (canon[V, P]) Append(dst []byte, v *V) ([]byte, error) {
	c := *v
	P(&c).Canonicalize()
	b, err := json.Marshal(c)
	if err != nil {
		return dst, err
	}
	return append(dst, b...), nil
}

func (canon[V, P]) Decode(b []byte, v *V) error {
	var zero V
	*v = zero
	return json.Unmarshal(b, v)
}

// Millis is a stored time: milliseconds since the Unix epoch, UTC, so no
// monotonic reading, location or sub-millisecond part reaches the bytes.
type Millis int64

// MillisOf converts t, truncating below the millisecond.
func MillisOf(t time.Time) Millis { return Millis(t.UnixMilli()) }

// Time returns m in UTC.
func (m Millis) Time() time.Time { return time.UnixMilli(int64(m)).UTC() }
