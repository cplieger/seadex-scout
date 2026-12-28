package grablog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The partial indexes of arr.grab_open, by the names OpenSets keys.
const (
	SetCopyOpen     = "by_copy_open"
	SetItemOpen     = "by_item_open"
	SetGUIDLive     = "by_guid_live"
	SetDownloadLive = "by_download_live"
)

// OpenSets returns the record ids each partial index holds, sorted.
func (t *Tables) OpenSets(r *bolttable.ReadTx) (map[string][]uint64, error) {
	out := map[string][]uint64{}
	for name, ix := range map[string]*bolttable.Index[uint64, openRow]{
		SetCopyOpen: t.byCopyOpen, SetItemOpen: t.byItemOpen, SetGUIDLive: t.byGUIDLive, SetDownloadLive: t.byDownloadLive,
	} {
		ids, err := entries(r, ix, bolttable.Range{})
		if err != nil {
			return nil, err
		}
		slices.Sort(ids)
		out[name] = ids
	}
	return out, nil
}

// LiveDownloads returns the record ids of by_download_live per (arr,
// download id), rendered "arr/id".
func (t *Tables) LiveDownloads(r *bolttable.ReadTx) (map[string][]uint64, error) {
	out := map[string][]uint64{}
	err := t.open.Scan(r, bolttable.Range{}, func(id uint64, o *openRow) (bool, error) {
		if o.DownloadID != "" {
			k := o.Arr + "/" + o.DownloadID
			out[k] = append(out[k], id)
		}
		return true, nil
	})
	return out, err
}

// OpenDrift lists every way arr.grab_open differs from the rows syncOpen
// encodes from grabs.log: a row whose bytes differ, a row with no open
// record, an open record with no row.
func (t *Tables) OpenDrift(r *bolttable.ReadTx) ([]string, error) {
	var drift []string
	rows := map[uint64]openRow{}
	err := t.open.Scan(r, bolttable.Range{}, func(id uint64, o *openRow) (bool, error) {
		rows[id] = *o
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	err = t.log.Scan(r, bolttable.Range{}, func(id uint64, rec *recordRow) (bool, error) {
		got, ok := rows[id]
		delete(rows, id)
		switch {
		case rec.End != "" && ok:
			drift = append(drift, fmt.Sprintf("record %d ended %s but keeps a row", id, rec.End))
		case rec.End == "" && !ok:
			drift = append(drift, fmt.Sprintf("open record %d has no row", id))
		case ok:
			want := openOf(rec)
			gb, _ := json.Marshal(got)
			wb, _ := json.Marshal(want)
			if !bytes.Equal(gb, wb) {
				drift = append(drift, fmt.Sprintf("record %d: row %s, want %s", id, gb, wb))
			}
		}
		return true, nil
	})
	for id := range rows {
		drift = append(drift, fmt.Sprintf("row %d has no record", id))
	}
	slices.Sort(drift)
	return drift, err
}

// CorruptOpen writes record id's grab_open row with state s, or a row for a
// record that ended or is gone, as an older release's mapping could leave it.
func (t *Tables) CorruptOpen(tx *store.Tx, id uint64, s State) error {
	row, _, err := t.log.Get(tx.Read(), id)
	if err != nil {
		return err
	}
	o := openOf(&row)
	o.State = string(s)
	return t.open.Put(tx.Tx, id, &o)
}
