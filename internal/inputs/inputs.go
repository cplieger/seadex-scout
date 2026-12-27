// Package inputs owns the store's inputs namespace: what the last passes
// fetched from SeaDex, the arrs, animap and AniList, kept so a pass, a
// re-evaluate and the UI judge from it without fetching again.
package inputs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// metaKey is the one key of catalogue_meta and mapping_meta.
const metaKey uint64 = 0

// Tables are the inputs namespace's tables, defined by Declare.
type Tables struct {
	catalogue     *bolttable.Table[uint64, catalogueRow]
	catalogueMeta *bolttable.Table[uint64, catalogueMetaRow]
	library       *bolttable.Table[itemKey, libraryRow]
	libraryMeta   *bolttable.Table[[]byte, libraryMetaRow]
	mapping       *bolttable.Table[mappingKey, mappingRow]
	mappingMeta   *bolttable.Table[uint64, mappingMetaRow]
	memo          *bolttable.Table[uint64, memoRow]
	tags          *bolttable.Table[[]byte, tagRow]
}

// Declare defines the inputs tables on s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	var err error
	if t.catalogue, err = store.Define[uint64, catalogueRow](s, store.Catalogue, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.catalogueMeta, err = store.Define[uint64, catalogueMetaRow](s, store.CatalogueMeta, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.library, err = store.Define[itemKey, libraryRow](s, store.Library, itemKeyCodec{}, 1); err != nil {
		return nil, err
	}
	if t.libraryMeta, err = store.Define[[]byte, libraryMetaRow](s, store.LibraryMeta, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.mapping, err = store.Define[mappingKey, mappingRow](s, store.Mapping, mappingKeyCodec{}, 1); err != nil {
		return nil, err
	}
	if t.mappingMeta, err = store.Define[uint64, mappingMetaRow](s, store.MappingMeta, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.memo, err = store.Define[uint64, memoRow](s, store.AniListMemo, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.tags, err = store.Define[[]byte, tagRow](s, store.SeadexTags, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	return t, nil
}

// put stores v under k and reports whether the stored bytes changed.
func put[K, V any, P store.Canonical[V]](tx *store.Tx, t *bolttable.Table[K, V], k K, v *V) (bool, error) {
	old, found, err := t.Get(tx.Read(), k)
	if err != nil {
		return false, err
	}
	if found {
		codec := store.Canon[V, P](0)
		ob, err := codec.Append(nil, &old)
		if err != nil {
			return false, err
		}
		nb, err := codec.Append(nil, v)
		if err != nil {
			return false, err
		}
		if bytes.Equal(ob, nb) {
			return false, nil
		}
	}
	return true, t.Put(tx.Tx, k, v)
}

// deleteAbsent deletes every row of t in rg whose key keep refuses, and
// reports whether it deleted any.
func deleteAbsent[K, V any](tx *store.Tx, t *bolttable.Table[K, V], rg *bolttable.Range, keep func(K) bool) (bool, error) {
	var gone []K
	err := t.Scan(tx.Read(), *rg, func(k K, _ *V) (bool, error) {
		if !keep(k) {
			gone = append(gone, k)
		}
		return true, nil
	})
	if err != nil {
		return false, err
	}
	for _, k := range gone {
		if _, err := t.Delete(tx.Tx, k); err != nil {
			return false, err
		}
	}
	return len(gone) > 0, nil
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

type itemKeyCodec struct{}

func (itemKeyCodec) Version() uint32 { return 1 }

func (itemKeyCodec) AppendKey(dst []byte, k itemKey) []byte {
	dst = append(arrPrefix(dst, k.Arr), k.Arr...)
	return binary.BigEndian.AppendUint64(dst, k.ID)
}

func (itemKeyCodec) ParseKey(b []byte) (itemKey, error) {
	if len(b) == 0 || len(b) != 1+int(b[0])+8 {
		return itemKey{}, fmt.Errorf("library key is %d bytes, not a length-prefixed arr and an id", len(b))
	}
	n := 1 + int(b[0])
	return itemKey{Arr: string(b[1:n]), ID: binary.BigEndian.Uint64(b[n:])}, nil
}

// arrPrefix appends the length byte of arr's key prefix; validArr bounds
// the length.
func arrPrefix(dst []byte, arr string) []byte {
	return append(dst, byte(len(arr))) //nolint:gosec // validArr bounds len(arr) at 255
}

// keyOf and idOf convert an id the app holds as an int to its table key and
// back. Every writer refuses an id below 1, and the conversion preserves the
// bits either way.
func keyOf(id int) uint64 { return uint64(id) } //nolint:gosec // see keyOf

func idOf(k uint64) int { return int(k) } //nolint:gosec // see keyOf

type mappingKeyCodec struct{}

func (mappingKeyCodec) Version() uint32 { return 1 }

func (mappingKeyCodec) AppendKey(dst []byte, k mappingKey) []byte {
	return binary.BigEndian.AppendUint64(append(dst, k.Space), k.ID)
}

func (mappingKeyCodec) ParseKey(b []byte) (mappingKey, error) {
	if len(b) != 9 || (b[0] != spaceRecord && b[0] != spaceFacts) {
		return mappingKey{}, fmt.Errorf("mapping key %x is not a key space and an id", b)
	}
	return mappingKey{Space: b[0], ID: binary.BigEndian.Uint64(b[1:])}, nil
}

var (
	_ bolttable.KeyCodec[itemKey]    = itemKeyCodec{}
	_ bolttable.KeyCodec[mappingKey] = mappingKeyCodec{}
)
