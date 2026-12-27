package inputs

import (
	"fmt"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// MaxTags is the most rows the stored tag census holds.
const MaxTags = 512

// TagCount is one tag of a catalogue census.
type TagCount struct {
	Tag      string
	Label    string
	Torrents int
}

// Tag is one stored tag of the census.
type Tag struct {
	FirstSeen time.Time
	// GoneSince is set while no stored torrent carries the tag.
	GoneSince time.Time
	Tag       string
	Label     string
	Torrents  int
}

// Tags reads the stored census, ascending by tag.
func (t *Tables) Tags(r *bolttable.ReadTx) ([]Tag, error) {
	var out []Tag
	err := t.tags.Scan(r, bolttable.Range{}, func(k []byte, row *tagRow) (bool, error) {
		out = append(out, Tag{
			Tag: string(k), Label: row.Label, Torrents: row.Torrents,
			FirstSeen: timeOf(row.FirstSeen), GoneSince: timeOf(row.GoneSince),
		})
		return true, nil
	})
	return out, err
}

// ApplyCensus stores census, the tag census of the catalogue as it stands
// after a write at now, most used first as tagfilter.Census orders it. A
// tag first stored is first seen at now. A stored tag census does not count
// stays at count 0, gone since now unless it already was, while named holds
// it, and is deleted otherwise. Past MaxTags rows the least-used tags named
// does not hold are left out, and the catalogue meta row, once a complete
// catalogue wrote one, records how many.
func (t *Tables) ApplyCensus(tx *store.Tx, census []TagCount, named func(tag string) bool, now time.Time) error {
	stored, err := t.storedTags(tx.Read())
	if err != nil {
		return err
	}
	kept, dropped := capCensus(census, stored, named)
	counted, err := t.putCounted(tx, kept, stored, now)
	if err != nil {
		return err
	}
	if err := t.settleUncounted(tx, stored, counted, named, now); err != nil {
		return err
	}
	return t.setTagsDropped(tx, dropped)
}

// putCounted stores each kept census row, keeping a stored tag's first-seen
// time, and returns the tags it stored.
func (t *Tables) putCounted(tx *store.Tx, kept []TagCount, stored map[string]tagRow, now time.Time) (map[string]bool, error) {
	counted := make(map[string]bool, len(kept))
	for _, c := range kept {
		if c.Tag == "" {
			return nil, fmt.Errorf("inputs: census tag with no name (label %q)", c.Label)
		}
		counted[c.Tag] = true
		row := tagRow{Label: c.Label, Torrents: c.Torrents, FirstSeen: millisOf(now)}
		if old, ok := stored[c.Tag]; ok {
			row.FirstSeen = old.FirstSeen
		}
		if _, err := put(tx, t.tags, []byte(c.Tag), &row); err != nil {
			return nil, err
		}
	}
	return counted, nil
}

// settleUncounted keeps each stored tag counted lacks at count 0 while named
// holds it, gone since now unless it already was, and deletes the others.
func (t *Tables) settleUncounted(tx *store.Tx, stored map[string]tagRow, counted map[string]bool, named func(string) bool, now time.Time) error {
	for tag, old := range stored {
		if counted[tag] {
			continue
		}
		if !named(tag) {
			if _, err := t.tags.Delete(tx.Tx, []byte(tag)); err != nil {
				return err
			}
			continue
		}
		row := tagRow{Label: old.Label, FirstSeen: old.FirstSeen, GoneSince: old.GoneSince}
		if row.GoneSince == 0 {
			row.GoneSince = millisOf(now)
		}
		if _, err := put(tx, t.tags, []byte(tag), &row); err != nil {
			return err
		}
	}
	return nil
}

// capCensus is the rows of census the stored census keeps, and how many it
// leaves out: every tag named holds, then the most used of the others while
// the rows, with the stored tags named holds that census no longer counts,
// fit in MaxTags. A named tag is never dropped, so past MaxTags named tags
// the census stores more than MaxTags rows and drops every other tag.
func capCensus(census []TagCount, stored map[string]tagRow, named func(string) bool) (kept []TagCount, dropped int) {
	counted := make(map[string]bool, len(census))
	room := MaxTags
	for _, c := range census {
		counted[c.Tag] = true
		if named(c.Tag) {
			room--
		}
	}
	for tag := range stored {
		if !counted[tag] && named(tag) {
			room--
		}
	}
	kept = make([]TagCount, 0, min(len(census), MaxTags))
	for _, c := range census {
		switch {
		case named(c.Tag):
		case room > 0:
			room--
		default:
			dropped++
			continue
		}
		kept = append(kept, c)
	}
	return kept, dropped
}

// PruneTags deletes each stored tag no torrent carries that named does not
// hold: a Filters save runs it in its own transaction, so the row of a gone
// tag goes with the last filter naming it.
func (t *Tables) PruneTags(tx *store.Tx, named func(tag string) bool) error {
	stored, err := t.storedTags(tx.Read())
	if err != nil {
		return err
	}
	for tag, row := range stored {
		if row.Torrents == 0 && !named(tag) {
			if _, err := t.tags.Delete(tx.Tx, []byte(tag)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *Tables) storedTags(r *bolttable.ReadTx) (map[string]tagRow, error) {
	out := map[string]tagRow{}
	err := t.tags.Scan(r, bolttable.Range{}, func(k []byte, row *tagRow) (bool, error) {
		out[string(k)] = *row
		return true, nil
	})
	return out, err
}

func (t *Tables) setTagsDropped(tx *store.Tx, n int) error {
	meta, found, err := t.catalogueMeta.Get(tx.Read(), metaKey)
	if err != nil || !found {
		return err
	}
	meta.TagsDropped = n
	_, err = put(tx, t.catalogueMeta, metaKey, &meta)
	return err
}
