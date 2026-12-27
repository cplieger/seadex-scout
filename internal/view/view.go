// Package view owns the store's view namespace: one row per (AniList id,
// arr) copy with its state against SeaDex, and the view_meta row. Put and
// Delete are the only writers of a copy row and the only code that sets its
// state fields. A copy row names the feed item key of each release it lists,
// and every read renders a release's offering from feed.offers.
package view

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Shape is which of the three copy-row shapes a row holds.
type Shape string

// The copy-row shapes.
const (
	ShapeJudged Shape = "judged"
	ShapeHidden Shape = "hidden"
	ShapeKept   Shape = "kept"
)

// LastChange is the kind of change that began a copy's current state.
type LastChange string

// The kinds of change.
const (
	ChangeAdded    LastChange = "added"
	ChangeFound    LastChange = "found"
	ChangeResolved LastChange = "resolved"
	ChangeCleared  LastChange = "cleared"
	ChangeVerdict  LastChange = "verdict"
	ChangeHidden   LastChange = "hidden"
	ChangeKept     LastChange = "kept"
)

// Key names one copy.
type Key struct {
	Arr       string
	AniListID int
}

// Episode is one Sonarr (season, episode) pair.
type Episode struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

// Scope is the scope a judgement used: a season with its number, or a set
// of episodes. Of and Placed say "Placed of Of episodes" when unplaced.
type Scope struct {
	Kind     string    `json:"kind,omitempty"`
	Episodes []Episode `json:"episodes,omitempty"`
	Season   int       `json:"season,omitempty"`
	Of       int       `json:"of,omitempty"`
	Placed   int       `json:"placed,omitempty"`
}

// Holds is what the copy holds in the scope it was judged for. Each size or
// count is read only when its Known flag is set: unset is unknown, or not
// part of that scope.
type Holds struct {
	Revision      string   `json:"revision,omitempty"`
	Groups        []string `json:"groups,omitempty"`
	Bytes         int64    `json:"bytes,omitempty"`
	Episodes      int      `json:"episodes,omitempty"`
	Specials      int      `json:"specials,omitempty"`
	BytesKnown    bool     `json:"bytes_known,omitempty"`
	EpisodesKnown bool     `json:"episodes_known,omitempty"`
	SpecialsKnown bool     `json:"specials_known,omitempty"`
}

// Offer is one best or alt SeaDex lists for the copy's entry. URL is its
// tracker link when the link passed the display rule. Pos keeps SeaDex's
// order.
type Offer struct {
	Group        string `json:"group,omitempty"`
	Tracker      string `json:"tracker,omitempty"`
	URL          string `json:"url,omitempty"`
	Bytes        int64  `json:"bytes,omitempty"`
	CurrentBytes int64  `json:"current_bytes,omitempty"`
	Pos          int    `json:"pos"`
	Best         bool   `json:"best,omitempty"`
}

// FeedOffering is one release's place in the feed as a read renders it:
// offered with its category and title, or withheld with the code of the gate
// that refused it. Item is the release's feed item key, empty for a release
// the feed can journal no row for.
type FeedOffering struct {
	Release  string
	Title    string
	Withheld string
	Item     string
	Category int
}

// FeedRelease is one release a judged copy's entry lists, as the judgement
// records it. Item is its feed item key (index copies.by_feed_item), empty
// for a release the feed can journal no row for, and a read renders its
// offering from that key's feed.offers row for the copy's arr, else none.
// Best marks a release SeaDex recommends.
type FeedRelease struct {
	Release string `json:"release"`
	Item    string `json:"item,omitempty"`
	Best    bool   `json:"best,omitempty"`
}

// Headline is the one torrent a copy's finding recommends, as its judgement
// chose it, and every label describing the recommended release reads it:
// Release is its release identity, in Releases' form; URL its URL as SeaDex
// lists it, which tells apart two torrents of one info hash; Link its
// published link on Tracker; Group its group; Revision its own revision, set
// for a same-group revision gap only.
type Headline struct {
	Release  string `json:"release,omitempty"`
	URL      string `json:"url,omitempty"`
	Link     string `json:"link,omitempty"`
	Tracker  string `json:"tracker,omitempty"`
	Group    string `json:"group,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// Judged is the body of a judged copy, and the body a kept copy keeps.
type Judged struct {
	Verdict      string        `json:"verdict"`
	Qualifier    string        `json:"qualifier,omitempty"`
	Withheld     string        `json:"withheld,omitempty"`
	PlaceCause   string        `json:"place_cause,omitempty"`
	OrderType    string        `json:"order_type,omitempty"`
	OrderName    string        `json:"order_name,omitempty"`
	Numbering    string        `json:"numbering,omitempty"`
	ReleaseKey   string        `json:"release_key,omitempty"`
	Action       string        `json:"action"`
	Tier         string        `json:"tier,omitempty"`
	ActionReason string        `json:"action_reason,omitempty"`
	Filter       string        `json:"filter,omitempty"`
	Finding      string        `json:"finding,omitempty"`
	MatchedBy    string        `json:"matched_by,omitempty"`
	Headline     Headline      `json:"headline,omitzero"`
	Aired        []Episode     `json:"aired,omitempty"`
	Offers       []Offer       `json:"offers,omitempty"`
	Releases     []FeedRelease `json:"releases,omitempty"`
	// Feed is what a read renders from Releases; Put ignores it.
	Feed        []FeedOffering `json:"-"`
	Scope       Scope          `json:"scope,omitzero"`
	Holds       Holds          `json:"holds,omitzero"`
	StaleInputs store.Millis   `json:"stale_inputs,omitempty"`
	Monitored   bool           `json:"monitored,omitempty"`
}

// Copy is one copy as the view holds it. Put sets StateSince, StateSeq,
// LastChange, Baseline and Version and ignores the caller's values.
type Copy struct {
	StateSince   time.Time
	KeptFrom     time.Time
	Shape        Shape
	LastChange   LastChange
	Title        string
	HiddenReason string
	KeptReason   string
	Judged       Judged
	StateSeq     uint64
	Version      uint64
	Item         int
	Year         int
	Baseline     bool
}

// ReleaseKey is the copy's release_key: a hidden copy has none.
func (c *Copy) ReleaseKey() string { return releaseKeyOf(c.Shape, &c.Judged) }

// PutOptions is the writer's context: Now is its transaction's time, and
// Baseline marks a publish into an empty view.
type PutOptions struct {
	Now      time.Time
	Baseline bool
}

// Change is what Put or Delete did to one copy.
type Change struct {
	Wrote        bool
	StateChanged bool
}

// Meta is the view_meta row: the judgement build and the version of each
// settings part and of the overrides set the last publish read.
type Meta struct {
	Parts     map[string]uint64
	Build     string
	Overrides uint64
}

// Tables are the view namespace's tables, defined by Declare.
type Tables struct {
	copies     *bolttable.Table[Key, copyRow]
	byItem     *bolttable.Index[Key, copyRow]
	byFeedItem *bolttable.Index[Key, copyRow]
	meta       *bolttable.Table[uint64, metaRow]
	feed       *indexer.Tables
}

// Declare defines the view tables on s. A read renders each offering from
// feed's rows; with feed nil, none.
func Declare(s *store.Schema, feed *indexer.Tables) (*Tables, error) {
	t := &Tables{feed: feed}
	var err error
	if t.copies, err = store.Define[Key, copyRow](s, store.Copies, KeyCodec{}, 2); err != nil {
		return nil, err
	}
	if t.byItem, err = bolttable.DefineIndex(t.copies, "copies.by_item", bolttable.IndexOptions{Version: 1}, itemEntries); err != nil {
		return nil, err
	}
	if t.byFeedItem, err = bolttable.DefineIndex(t.copies, "copies.by_feed_item", bolttable.IndexOptions{Version: 2}, feedItemEntries); err != nil {
		return nil, err
	}
	if t.meta, err = store.Define[uint64, metaRow](s, store.ViewMeta, bolttable.Uint64Key{}, 1); err != nil {
		return nil, err
	}
	return t, nil
}

// itemEntries indexes a copy by its arr item; a row naming no item has none.
func itemEntries(k Key, v *copyRow) []bolttable.Entry {
	if v.Item == 0 {
		return nil
	}
	return []bolttable.Entry{{Key: itemKey(k.Arr, v.Item)}}
}

func feedItemEntries(_ Key, v *copyRow) []bolttable.Entry {
	var out []bolttable.Entry
	seen := map[string]bool{}
	for i := range v.Judged.Releases {
		if item := v.Judged.Releases[i].Item; item != "" && !seen[item] {
			seen[item] = true
			out = append(out, bolttable.Entry{Key: []byte(item)})
		}
	}
	return out
}

func itemKey(arr string, item uint64) []byte {
	b := append([]byte{byte(len(arr))}, arr...) //nolint:gosec // Put refuses an arr over 255 bytes
	return binary.BigEndian.AppendUint64(b, item)
}

var copyCodec = store.Canon[copyRow](0)

func validKey(k Key) error {
	if k.AniListID < 1 {
		return fmt.Errorf("view: copy key has AniList id %d, not a positive id", k.AniListID)
	}
	if k.Arr == "" || len(k.Arr) > 255 {
		return fmt.Errorf("view: copy key has an arr of %d bytes, not 1 to 255", len(k.Arr))
	}
	return nil
}

// Put writes next as k's row and sets its state fields by the stored row:
// a byte-equal row writes nothing, and a kept row stays as it was written.
func (t *Tables) Put(tx *store.Tx, k Key, next *Copy, o PutOptions) (Change, error) {
	if err := validKey(k); err != nil {
		return Change{}, err
	}
	row, err := rowOf(next)
	if err != nil {
		return Change{}, err
	}
	old, found, err := t.copies.Get(tx.Read(), k)
	if err != nil {
		return Change{}, err
	}
	var ch Change
	if found && old.Shape == ShapeKept && row.Shape == ShapeKept {
		row = old
	}
	if ch.StateChanged, err = stamp(tx, &row, &old, found, o); err != nil {
		return Change{}, err
	}
	if found {
		row.Version = old.Version
		same, err := sameBytes(&old, &row)
		if err != nil || same {
			return ch, err
		}
	}
	row.Version++
	if err := t.copies.Put(tx.Tx, k, &row); err != nil {
		return Change{}, err
	}
	ch.Wrote = true
	if ch.StateChanged && !o.Baseline {
		stateLine(tx, k, &row)
	}
	return ch, nil
}

// stateLine queues the line for a copy whose state began. A baseline
// publish logs one count line instead, so a first start's added copies do
// not each log.
func stateLine(tx *store.Tx, k Key, r *copyRow) {
	level := slog.LevelInfo
	switch r.LastChange {
	case ChangeAdded, ChangeHidden, ChangeKept:
		level = slog.LevelDebug
	case ChangeFound, ChangeResolved, ChangeCleared, ChangeVerdict:
	}
	j := &r.Judged
	args := []any{"change", string(r.LastChange), "al_id", k.AniListID, "arr", logattr.Text(k.Arr)}
	if j.Scope.Season != 0 {
		args = append(args, "season", j.Scope.Season)
	}
	args = append(args, "title", logattr.Text(r.Title), "action", j.Action,
		"recommended_group", logattr.Text(j.RecommendedGroup()), "held_group", logattr.Texts(slices.Sorted(slices.Values(j.Holds.Groups))))
	tx.Line(level, "copy state changed", args...)
}

// stamp sets row's state fields: begun now when its state differs from
// old's, else old's. It reports whether the state began.
func stamp(tx *store.Tx, row, old *copyRow, found bool, o PutOptions) (bool, error) {
	if found && stateOf(old) == stateOf(row) {
		row.StateSince, row.StateSeq, row.Baseline, row.LastChange = old.StateSince, old.StateSeq, old.Baseline, old.LastChange
		return false, nil
	}
	seq, err := tx.Seq()
	if err != nil {
		return false, err
	}
	row.StateSince, row.StateSeq, row.Baseline = millisOf(o.Now), seq, o.Baseline
	row.LastChange = lastChange(old, found, row)
	return true, nil
}

func sameBytes(a, b *copyRow) (bool, error) {
	ab, err := copyCodec.Append(nil, a)
	if err != nil {
		return false, err
	}
	bb, err := copyCodec.Append(nil, b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ab, bb), nil
}

// state is what decides state_since.
type state struct {
	shape      Shape
	verdict    string
	qualifier  string
	placeCause string
	action     string
	tier       string
	finding    string
	orderKey   string
}

func stateOf(r *copyRow) state {
	j := &r.Judged
	s := state{
		shape: r.Shape, verdict: j.Verdict, qualifier: j.Qualifier, placeCause: j.PlaceCause,
		action: j.Action, tier: j.Tier, finding: j.Finding,
	}
	if orderCause(j.PlaceCause) {
		s.orderKey = j.ReleaseKey
	}
	return s
}

func orderCause(c string) bool {
	switch wire.PlaceCause(c) {
	case wire.PlaceOrderNoMappingID, wire.PlaceOrderNoSonarrID, wire.PlaceOrderNotInOrder:
		return true
	case wire.PlaceNotPlaced:
	}
	return false
}

func lastChange(old *copyRow, found bool, next *copyRow) LastChange {
	switch {
	case !found:
		return ChangeAdded
	case next.Shape == ShapeHidden:
		return ChangeHidden
	case next.Shape == ShapeKept:
		return ChangeKept
	}
	was, now := stateOf(old), stateOf(next)
	switch {
	case now.finding != "" && now.finding != was.finding:
		return ChangeFound
	case now.orderKey != "" && now.orderKey != was.orderKey:
		return ChangeFound
	case was.finding != "" && now.finding == "" && now.action == string(wire.ActionNoneAtBest):
		return ChangeResolved
	case was.finding != "" && now.finding == "":
		return ChangeCleared
	}
	return ChangeVerdict
}

// Delete deletes k's row.
func (t *Tables) Delete(tx *store.Tx, k Key) (Change, error) {
	old, found, err := t.copies.Get(tx.Read(), k)
	if err != nil || !found {
		return Change{}, err
	}
	if _, err := t.copies.Delete(tx.Tx, k); err != nil {
		return Change{}, err
	}
	tx.Line(slog.LevelInfo, "copy removed", "al_id", k.AniListID, "arr", logattr.Text(k.Arr), "title", logattr.Text(old.Title))
	return Change{Wrote: true}, nil
}

// Get reads k's row.
func (t *Tables) Get(r *bolttable.ReadTx, k Key) (c Copy, found bool, err error) {
	row, found, err := t.copies.Get(r, k)
	if err != nil || !found {
		return Copy{}, false, err
	}
	c, err = t.read(r, k, &row)
	return c, err == nil, err
}

// Each calls fn for every copy in key order until fn returns false.
func (t *Tables) Each(r *bolttable.ReadTx, fn func(Key, *Copy) bool) error {
	return t.copies.Scan(r, bolttable.Range{}, func(k Key, row *copyRow) (bool, error) {
		c, err := t.read(r, k, row)
		return err == nil && fn(k, &c), err
	})
}

// Entry returns the copies of one AniList id.
func (t *Tables) Entry(r *bolttable.ReadTx, aniListID int) (map[Key]Copy, error) {
	out := map[Key]Copy{}
	if aniListID < 1 {
		return out, nil
	}
	err := t.copies.Scan(r, entryRange(uint64(aniListID)), func(k Key, row *copyRow) (bool, error) {
		c, err := t.read(r, k, row)
		out[k] = c
		return err == nil, err
	})
	return out, err
}

// read is row as k's Copy, its offerings rendered in r.
func (t *Tables) read(r *bolttable.ReadTx, k Key, row *copyRow) (Copy, error) {
	c := copyOf(row)
	for _, rel := range row.Judged.Releases {
		o, ok, err := t.offering(r, &rel, k.Arr)
		if err != nil {
			return Copy{}, err
		}
		if ok {
			c.Judged.Feed = append(c.Judged.Feed, o)
		}
	}
	return c, nil
}

func (t *Tables) offering(r *bolttable.ReadTx, rel *FeedRelease, arr string) (FeedOffering, bool, error) {
	if rel.Item == "" || t.feed == nil {
		return FeedOffering{}, false, nil
	}
	served, found, err := t.feed.Offering(r, rel.Item, arr)
	if err != nil || !found {
		return FeedOffering{}, false, err
	}
	return FeedOffering{
		Release: rel.Release, Item: rel.Item, Title: served.Title, Withheld: string(served.Withheld), Category: served.Category,
	}, true, nil
}

func entryRange(aniListID uint64) bolttable.Range {
	return bolttable.Range{Prefix: binary.BigEndian.AppendUint64(nil, aniListID)}
}

// Empty reports whether the view holds no copy.
func (t *Tables) Empty(r *bolttable.ReadTx) (bool, error) {
	empty := true
	err := t.copies.Scan(r, bolttable.Range{}, func(Key, *copyRow) (bool, error) {
		empty = false
		return false, nil
	})
	return empty, err
}

const metaKey uint64 = 0

// Meta reads the view_meta row.
func (t *Tables) Meta(r *bolttable.ReadTx) (Meta, error) {
	row, _, err := t.meta.Get(r, metaKey)
	if err != nil {
		return Meta{}, err
	}
	return Meta{Parts: maps.Clone(row.Parts), Build: row.Build, Overrides: row.Overrides}, nil
}

// PutMeta writes the view_meta row when it changed.
func (t *Tables) PutMeta(tx *store.Tx, m *Meta) error {
	next := metaRow{Parts: maps.Clone(m.Parts), Build: m.Build, Overrides: m.Overrides}
	old, found, err := t.meta.Get(tx.Read(), metaKey)
	if err != nil {
		return err
	}
	if found {
		codec := store.Canon[metaRow](0)
		ob, err := codec.Append(nil, &old)
		if err != nil {
			return err
		}
		nb, err := codec.Append(nil, &next)
		if err != nil {
			return err
		}
		if bytes.Equal(ob, nb) {
			return nil
		}
	}
	return t.meta.Put(tx.Tx, metaKey, &next)
}

// ItemKeys is the key of each copy whose row names that arr item, in key
// order (index copies.by_item).
func (t *Tables) ItemKeys(r *bolttable.ReadTx, arr string, item uint64) ([]Key, error) {
	if arr == "" || len(arr) > 255 {
		return nil, nil
	}
	var out []Key
	err := t.byItem.Scan(r, bolttable.Exact(itemKey(arr, item)), func(_ []byte, k Key, _ []byte) (bool, error) {
		out = append(out, k)
		return true, nil
	})
	return out, err
}

// NamesFeedItem reports whether a stored copy has a release naming the feed
// item key (index copies.by_feed_item).
func (t *Tables) NamesFeedItem(r *bolttable.ReadTx, key []byte) (bool, error) {
	if len(key) == 0 {
		return false, nil
	}
	named := false
	err := t.byFeedItem.Scan(r, bolttable.Exact(key), func([]byte, Key, []byte) (bool, error) {
		named = true
		return false, nil
	})
	return named, err
}

// KeyCodec encodes a copy key: the AniList id big-endian, then the arr
// length-prefixed. A table keyed per copy uses it, so a touched subject of
// either table parses with ParseKey.
type KeyCodec struct{}

// Version is the codec's format version.
func (KeyCodec) Version() uint32 { return 1 }

// AppendKey appends k's bytes to dst.
func (KeyCodec) AppendKey(dst []byte, k Key) []byte {
	dst = binary.BigEndian.AppendUint64(dst, uint64(k.AniListID)) //nolint:gosec // Put refuses an id below 1
	dst = append(dst, byte(len(k.Arr)))                           //nolint:gosec // Put refuses an arr over 255 bytes
	return append(dst, k.Arr...)
}

// ParseKey parses the bytes AppendKey wrote.
func (KeyCodec) ParseKey(b []byte) (Key, error) {
	if len(b) < 9 || len(b) != 9+int(b[8]) {
		return Key{}, fmt.Errorf("copies key is %d bytes, not an id and a length-prefixed arr", len(b))
	}
	return Key{AniListID: int(binary.BigEndian.Uint64(b)), Arr: string(b[9:])}, nil //nolint:gosec // the bits AppendKey wrote
}

// RecommendedGroup is the group of the finding's headline release, else of
// the first best offer in SeaDex's order, "" when SeaDex lists no best.
func (j *Judged) RecommendedGroup() string {
	if j.Headline.Release != "" {
		return j.Headline.Group
	}
	var first *Offer
	for i := range j.Offers {
		if o := &j.Offers[i]; o.Best && (first == nil || o.Pos < first.Pos) {
			first = o
		}
	}
	if first == nil {
		return ""
	}
	return first.Group
}
