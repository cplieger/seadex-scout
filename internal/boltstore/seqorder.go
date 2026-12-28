package boltstore

import (
	"encoding/binary"

	"github.com/cplieger/bolttable"
)

// SeqPos is a row's place in the change sequence order: its seq, then its
// row id.
type SeqPos struct {
	Seq uint64
	ID  uint64
}

// SeqKey is a by_seq index key: the seq, then the row id, big-endian, so
// byte order is (seq, id) order.
func SeqKey(p SeqPos) []byte {
	return binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, p.Seq), p.ID)
}

// SeqRange selects, newest first, the by_seq keys below before whose seq is
// above after.
func SeqRange(before SeqPos, after uint64) bolttable.Range {
	return bolttable.Range{From: binary.BigEndian.AppendUint64(nil, after+1), To: SeqKey(before), Reverse: true}
}
