package indexer

import (
	"encoding/binary"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Tables are the feed's tables and its announcement ledger.
type Tables struct {
	items       *bolttable.Table[[]byte, itemRow]
	byFirstSeen *bolttable.Index[[]byte, itemRow]
	owners      *bolttable.Table[uint64, ownersRow]
	titles      *bolttable.Table[[]byte, titleRow]
	harvest     *bolttable.Table[uint64, harvestRow]
	generations *bolttable.Table[uint64, generationRow]
	offers      *bolttable.Table[[]byte, offerRow]
	ledger      *bolttable.Table[[]byte, ledgerRow]
	// copyNames reports whether a stored copy names a feed item key, set
	// by KeepNamed; nil names none.
	copyNames NamesFunc
}

// Declare defines the feed and ledger.feed tables on s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	var err error
	if t.items, err = store.Define[[]byte, itemRow](s, store.FeedItems, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.byFirstSeen, err = bolttable.DefineIndex(t.items, "items.by_first_seen", bolttable.IndexOptions{Unique: true, Version: 1}, firstSeenEntries); err != nil {
		return nil, err
	}
	if t.owners, err = store.Define[uint64, ownersRow](s, store.FeedOwners, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.titles, err = store.Define[[]byte, titleRow](s, store.FeedTitles, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.harvest, err = store.Define[uint64, harvestRow](s, store.FeedHarvest, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.generations, err = store.Define[uint64, generationRow](s, store.FeedGenerations, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	if t.offers, err = store.Define[[]byte, offerRow](s, store.FeedOffers, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	if t.ledger, err = store.Define[[]byte, ledgerRow](s, store.LedgerFeed, bolttable.BytesKey{}, 1); err != nil {
		return nil, err
	}
	return t, nil
}

// firstSeenKey is an item's by_first_seen key: its first-seen time
// big-endian, then its item key. The item key makes the index unique, so
// two items first seen in one instant sort apart and a page cursor names
// exactly one row.
func firstSeenKey(key []byte, first store.Millis) []byte {
	return append(binary.BigEndian.AppendUint64(nil, uint64(first)), key...) //nolint:gosec // a stored time is after the epoch
}

func firstSeenEntries(key []byte, v *itemRow) []bolttable.Entry {
	return []bolttable.Entry{{Key: firstSeenKey(key, v.FirstSeen)}}
}
