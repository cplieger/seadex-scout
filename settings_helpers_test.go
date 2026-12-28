package main

import (
	"fmt"
	"maps"
	"slices"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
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
// stored version, as the owner once one exists.
func (p *passHarness) trySaveSettings(t harnessT, part settings.Part) (settings.Saved, error) {
	t.Helper()
	var by saveBy
	if p.ownerUser != nil {
		by.actor = p.ownerActor(t)
	}
	return p.trySaveAs(t, part, by)
}

// trySaveAs saves part loaded at its stored version, made by by.
func (p *passHarness) trySaveAs(t harnessT, part settings.Part, by saveBy) (settings.Saved, error) {
	t.Helper()
	return p.c.saveSettings(t.Context(), part, settings.SecretEdit{}, p.settingsMeta(t, part.PartName()).Version, &by)
}

// ownerActor is a request of the owner's, as the settings save routes name
// it.
func (p *passHarness) ownerActor(t harnessT) account.Actor {
	t.Helper()
	return account.As(access.Principal{User: p.owner(t), Method: access.MethodPassword})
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
	o, _ := p.storedOverride(t, id)
	return p.c.SaveOverride(t.Context(), &overrides.Save{AniListID: id, Body: []byte(body), Loaded: o.Version, Now: p.clock.now()})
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
func (p *passHarness) removeOverride(t harnessT, id int) overrides.Rejudged {
	t.Helper()
	o, found := p.storedOverride(t, id)
	if !found {
		t.Fatalf("%d has no override to remove", id)
	}
	rj, err := p.c.RemoveOverride(t.Context(), id, o.Version)
	if err != nil {
		t.Fatalf("removing %d's override: %v", id, err)
	}
	return rj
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
