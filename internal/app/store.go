// Package app is the running program: what it keeps, what it can be asked,
// and the work it does by itself.
package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/bolttable/v2/settings"
	"github.com/cplieger/go/parts/jobtable"
	"github.com/cplieger/go/parts/messages"
	"github.com/cplieger/go/process/problem"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// The store has two groups. What a person decided or was told is kept in
// every update and every copy. What a full check reads again may be emptied.
var (
	schema  = bolttable.Must(bolttable.NewSchema(appName))
	kept    = bolttable.Must(schema.Namespace("kept", bolttable.NamespaceOptions{ID: "scout.kept"}))
	fetched = bolttable.Must(schema.Namespace("fetched", bolttable.NamespaceOptions{ID: "scout.fetched", Clearable: true}))

	jobRecords  = bolttable.Must(jobtable.Define(kept, "scout.jobs"))
	allSettings = bolttable.Must(settings.New(kept, "scout.settings"))
	feedMemory  = bolttable.Must(indexer.Define(kept, fetched))
	feedKeys    = bolttable.Must(bolttable.DefineTable(kept, "feed_keys", bolttable.StringKey{}, bolttable.JSON[feedKey](), bolttable.TableOptions{ID: "scout.feed_keys"}))

	corrections = bolttable.Must(bolttable.DefineTable(kept, "corrections", bolttable.Int64Key{}, bolttable.JSON[savedFix](), bolttable.TableOptions{ID: "scout.corrections"}))

	doneMarks = bolttable.Must(bolttable.DefineTable(kept, "done", bolttable.StringKey{}, bolttable.JSON[doneMark](), bolttable.TableOptions{ID: "scout.done"}))

	newPicks = bolttable.Must(bolttable.DefineTable(kept, "new_picks", bolttable.StringKey{}, bolttable.JSON[newPick](), bolttable.TableOptions{ID: "scout.new_picks"}))
	sendings = bolttable.Must(bolttable.DefineTable(kept, "sendings", bolttable.StringKey{}, bolttable.JSON[sending](), bolttable.TableOptions{ID: "scout.sendings"}))

	said = bolttable.Must(messages.Define(schema, "scout.messages"))

	titles       = fetchedTable[string, Title]("titles", bolttable.StringKey{})
	openProblems = fetchedTable[string, []problem.Problem]("open_problems", bolttable.StringKey{})
	readings     = fetchedTable[string, Reading]("readings", bolttable.StringKey{})
	items        = fetchedTable[string, library.Item]("items", bolttable.StringKey{})
	entries      = fetchedTable[int64, seadex.Entry]("entries", bolttable.Int64Key{})
	names        = fetchedTable[int64, match.MemoEntry]("names", bolttable.Int64Key{})
	idMaps       = fetchedTable[string, mapping.Cache]("id_maps", bolttable.StringKey{})
)

func fetchedTable[K, V any](name string, key bolttable.KeyCodec[K]) *bolttable.Table[K, V] {
	return bolttable.Must(bolttable.DefineTable(fetched, name, key, bolttable.JSON[V](), bolttable.TableOptions{ID: "scout." + name}))
}

// The sources that are no connection of the user's, as readings name them.
const (
	sourceSeaDex  = "seadex"
	sourceIDMap   = "id_map"
	sourceAniList = "anilist"
	// comparison is no source: its time is that of the library list, and
	// without it there is no list yet.
	comparison = "comparison"
)

// Reading is what is known about one source: a connection, by its id, SeaDex
// or the ID map.
type Reading struct {
	// When it was last read whole; what stands in the lists is from then.
	At time.Time `json:"at,omitzero"`
	// How many entries it had.
	Count int `json:"count"`
	// SeaDex alone: up to when its changes are known, by quick checks.
	Since time.Time `json:"since,omitzero"`
	// Why the last try did not count, "" when it did.
	Missed string `json:"missed,omitempty"`
	// The settings a comparison went by.
	Settings string `json:"settings,omitempty"`
	// How often in a row the list was too small to be believed.
	Shrunk int `json:"shrunk,omitempty"`
	// The TVDB ids of the series Sonarr numbers in an order of its own.
	OwnOrder []int `json:"own_order,omitempty"`
}

// world is everything a full check knows and keeps.
type world struct {
	readings map[string]Reading
	items    map[string][]library.Item // by connection
	entries  []seadex.Entry            // nil is as stored: loaded only when SeaDex is away
	names    match.Memo
	idMap    mapping.Cache
	fresh    bool // entries are new and not yet stored
	// newLines are the lines the save found new.
	newLines []Title
}

// itemKey is where a connection's item stands.
func itemKey(connection string, item int) string { return fmt.Sprintf("%s:%08d", connection, item) }

// loadWorld reads what the last full check left, of the library only what
// belongs to connections.
func loadWorld(ctx context.Context, db *bolttable.DB, connections []string) (world, error) {
	w := world{readings: map[string]Reading{}, items: map[string][]library.Item{}, names: match.Memo{Entries: map[int]match.MemoEntry{}}}
	err := db.View(ctx, func(r *bolttable.ReadTx) error {
		if err := each(r, readings, func(k string, v *Reading) { w.readings[k] = *v }); err != nil {
			return err
		}
		if err := each(r, items, func(k string, v *library.Item) {
			if c, _, _ := strings.Cut(k, ":"); slices.Contains(connections, c) {
				w.items[c] = append(w.items[c], *v)
			}
		}); err != nil {
			return err
		}
		if err := each(r, names, func(k int64, v *match.MemoEntry) { w.names.Entries[int(k)] = *v }); err != nil {
			return err
		}
		m, _, err := idMaps.Get(r, sourceIDMap)
		w.idMap = m
		return err
	})
	return w, err
}

// lastEntries reads the SeaDex list of the last check. It is the largest part
// of the store, so nobody loads it for nothing.
func lastEntries(ctx context.Context, db *bolttable.DB) (list []seadex.Entry, err error) {
	err = db.View(ctx, func(r *bolttable.ReadTx) error {
		return each(r, entries, func(_ int64, v *seadex.Entry) { list = append(list, *v) })
	})
	return list, err
}

func each[K, V any](r *bolttable.ReadTx, t *bolttable.Table[K, V], fn func(K, *V)) error {
	return t.Scan(r, bolttable.Range{}, func(k K, v *V) (bool, error) {
		fn(k, v)
		return true, nil
	})
}

// save puts what was read in place of the last reading, and with it rows, the
// comparison. Without one, rows nil, the last list stays.
func (w *world) save(tx *bolttable.Tx, rows map[string]Title) error {
	byKey := map[string]library.Item{}
	for connection, list := range w.items {
		for i := range list {
			byKey[itemKey(connection, list[i].ArrID)] = list[i]
		}
	}
	byName := make(map[int64]match.MemoEntry, len(w.names.Entries))
	for id, e := range w.names.Entries {
		byName[int64(id)] = e
	}
	if w.fresh {
		if err := w.saveEntries(tx, rows); err != nil {
			return err
		}
	}
	if rows != nil {
		if err := cmp.Or(replace(tx, titles, rows), w.reopen(tx), tx.Filled(fetched)); err != nil {
			return err
		}
	}
	return cmp.Or(
		replace(tx, readings, w.readings),
		replace(tx, items, byKey),
		replace(tx, names, byName),
		replace(tx, idMaps, map[string]mapping.Cache{sourceIDMap: w.idMap}),
	)
}

// saveEntries puts the list of SeaDex just read in place of the stored one.
func (w *world) saveEntries(tx *bolttable.Tx, rows map[string]Title) error {
	if err := w.notePicks(tx, rows); err != nil {
		return err
	}
	byEntry := make(map[int64]seadex.Entry, len(w.entries))
	for i := range w.entries {
		byEntry[int64(w.entries[i].AniListID)] = w.entries[i]
	}
	return replace(tx, entries, byEntry)
}

// replace makes rows the whole content of t.
func replace[K cmp.Ordered, V any](tx *bolttable.Tx, t *bolttable.Table[K, V], rows map[K]V) error {
	var gone []K
	err := t.Scan(tx.Read(), bolttable.Range{}, func(k K, _ *V) (bool, error) {
		if _, stays := rows[k]; !stays {
			gone = append(gone, k)
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, k := range gone {
		if _, err := t.Delete(tx, k); err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(rows)) {
		v := rows[k]
		if err := t.Put(tx, k, &v); err != nil {
			return err
		}
	}
	return nil
}

// Files are where the program keeps everything, all below one folder.
type Files struct{ Data string }

func (f Files) store() string    { return filepath.Join(f.Data, "app.db") }
func (f Files) accounts() string { return filepath.Join(f.Data, "accounts.db") }
func (f Files) key() string      { return filepath.Join(f.Data, "keys", "app.key") }
func (f Files) copies() string   { return filepath.Join(f.Data, "copies") }
func (f Files) socket() string   { return filepath.Join(f.Data, "run", "app.sock") }

// writable refuses a data folder the program cannot use, with the command
// that repairs it. Docker makes a missing folder as root, and then every first
// start fails with a path nobody typed.
func (f Files) writable() error {
	probe, err := os.CreateTemp(f.Data, ".writable-*")
	if err == nil {
		return errors.Join(probe.Close(), os.Remove(probe.Name()))
	}
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("the data folder belongs to somebody else: this program runs as user %d. On the machine, give it the folder that is mounted at %s: chown -R %d:%d <folder>",
			os.Getuid(), f.Data, os.Getuid(), os.Getgid())
	}
	return fmt.Errorf("the data folder cannot be used: %w", err)
}
