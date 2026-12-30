package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// settingsMeta reads part name's stored version and saved-at time.
func (p *passHarness) settingsMeta(t harnessT, name settings.PartName) settings.Meta {
	t.Helper()
	var m settings.Meta
	err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
		m, err = p.deps.schema.settings.Meta(r, name)
		return err
	})
	if err != nil {
		t.Fatalf("reading %s's version: %v", name, err)
	}
	return m
}

// trySaveSettings saves part through the composed daemon, loaded at its
// stored version.
func (p *passHarness) trySaveSettings(t harnessT, part settings.Part) (settings.Saved, error) {
	t.Helper()
	return p.c.SaveSettings(t.Context(), p.settingsSave(t, part, settings.SecretEdit{}))
}

// settingsSave is a save of part and secrets loaded at the stored version.
func (p *passHarness) settingsSave(t harnessT, part settings.Part, secrets settings.SecretEdit) *settings.Save {
	t.Helper()
	return &settings.Save{Part: part, Secrets: secrets, Against: store.Against{Tag: p.settingsMeta(t, part.PartName()).Stamp.Tag}}
}

func (p *passHarness) saveSettings(t harnessT, part settings.Part) settings.Saved {
	t.Helper()
	saved, err := p.trySaveSettings(t, part)
	if err != nil {
		t.Fatalf("saving %s: %v", part.PartName(), err)
	}
	return saved
}

// storedOverride reads id's override.
func (p *passHarness) storedOverride(t harnessT, id int) (overrides.Override, bool) {
	t.Helper()
	var o overrides.Override
	var found bool
	err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
		o, found, err = p.deps.schema.overrides.Get(r, id)
		return err
	})
	if err != nil {
		t.Fatalf("reading %d's override: %v", id, err)
	}
	return o, found
}

// trySaveOverride saves body as id's override through the composed daemon,
// loaded at its stored version.
func (p *passHarness) trySaveOverride(t harnessT, id int, body string) (overrides.Saved, error) {
	t.Helper()
	return p.c.SaveOverride(t.Context(), &overrides.Save{AniListID: id, Body: []byte(body), Against: store.Against{Tag: p.overrideTag(t, id)}, Now: p.clock.now()})
}

func (p *passHarness) saveOverride(t harnessT, id int, body string) overrides.Saved {
	t.Helper()
	saved, err := p.trySaveOverride(t, id, body)
	if err != nil {
		t.Fatalf("saving %d's override: %v", id, err)
	}
	return saved
}

// removeOverride deletes id's override through the composed daemon.
func (p *passHarness) removeOverride(t harnessT, id int) {
	t.Helper()
	if err := p.c.RemoveOverride(t.Context(), id, p.overrideTag(t, id)); err != nil {
		t.Fatalf("removing %d's override: %v", id, err)
	}
}

// overrideTag is what a save or a removal of id's override names now.
func (p *passHarness) overrideTag(t harnessT, id int) string {
	t.Helper()
	return p.tagOf(t, "/api/overrides/"+strconv.Itoa(id), p.overrideVersion(t, id))
}

func (p *passHarness) overrideVersion(t harnessT, id int) uint64 {
	t.Helper()
	o, _ := p.storedOverride(t, id)
	return o.Version
}

// viewMeta reads the view_meta row.
func (p *passHarness) viewMeta(t harnessT) view.Meta {
	t.Helper()
	var m view.Meta
	err := p.c.db.db.View(t.Context(), func(r *store.ReadTx) (err error) {
		m, err = p.deps.schema.view.Meta(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// movieOverride is the override routing movie entry id to TMDB movie tmdb.
func movieOverride(id, tmdb int) string {
	return fmt.Sprintf(`{"anilist_id":%d,"tmdb_movies":[%d]}`, id, tmdb)
}

// movedTMDB is a TMDB movie no fixture library lists: an override routing
// a movie entry to it takes the entry's copy away.
func movedTMDB(id int) int { return id*10 + 1 }

// wantRejudgeStamped fails t unless the copies a save's re-judge began a
// state for, from before to after, are exactly changed many and each
// carries the save's seq as its state_seq.
func wantRejudgeStamped(t harnessT, what string, before, after map[view.Key]view.Copy, changed int, seq uint64) {
	t.Helper()
	var began []view.Key
	for _, k := range slices.SortedFunc(maps.Keys(after), compareCopyKeys) {
		c := after[k]
		if old, ok := before[k]; ok && old.StateSeq == c.StateSeq {
			continue
		}
		began = append(began, k)
		if c.StateSeq != seq {
			t.Errorf("%s: %v began a state at seq %d, want the save's %d", what, k, c.StateSeq, seq)
		}
	}
	if len(began) != changed {
		t.Errorf("%s: the save answered %d changed copies, but %v began a state", what, changed, began)
	}
}
