package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"

	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// savedSettings is what a save did: how many copies have another state now, and the
// change sequence they carry.
type savedSettings struct {
	copies int
	seq    uint64
}

// saveSettings saves v, a pointer to a section's value or to both arrs' as Connections,
// with secrets by name and text in turn, as the settings' calls do.
func (p *passHarness) saveSettings(t harnessT, v any, secrets ...string) savedSettings {
	t.Helper()
	saved, err := p.trySaveSettings(t.Context(), v, secrets...)
	if err != nil {
		t.Fatalf("saving %T: %v", v, err)
	}
	return saved
}

func (p *passHarness) trySaveSettings(ctx context.Context, v any, secrets ...string) (saved savedSettings, err error) {
	s := p.c.schema.settings
	db, err := p.c.db.db.File()
	if err != nil {
		return saved, err
	}
	err = db.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		switch v := v.(type) {
		case *settings.Connections:
			return errors.Join(
				saveSection(ctx, p, tx, s.Sonarr, v.Sonarr, &saved, arrFollows(settings.SectionSonarr), secretsOf(secrets, settings.SecretSonarrAPIKey)...),
				saveSection(ctx, p, tx, s.Radarr, v.Radarr, &saved, arrFollows(settings.SectionRadarr), secretsOf(secrets, settings.SecretRadarrAPIKey)...),
			)
		case *settings.Indexer:
			return saveSection(ctx, p, tx, s.Indexer, *v, &saved, (*settings.Indexer).Follows, secrets...)
		case *settings.Checks:
			full := *v
			full.QuickIntervalMinutes, full.KeepDays = cmp.Or(v.QuickIntervalMinutes, 15), cmp.Or(v.KeepDays, 90)
			return saveSection(ctx, p, tx, s.Checks, full, &saved, (*settings.Checks).Follows)
		case *settings.Filters:
			return saveSection(ctx, p, tx, s.Filters, wholeFilters(v), &saved, (*settings.Filters).Follows)
		case *settings.Display:
			full := *v
			full.Columns = append([]settings.Column{}, v.Columns...)
			return saveSection(ctx, p, tx, s.Display, full, &saved, func(*settings.Display, []string) settings.Follows { return settings.Follows{} })
		}
		return fmt.Errorf("no section holds a %T", v)
	})
	if err == nil {
		err = p.c.TakeOver(ctx)
	}
	return saved, err
}

func arrFollows(arr string) func(*settings.ArrConnection, []string) settings.Follows {
	return func(a *settings.ArrConnection, changed []string) settings.Follows { return a.Follows(arr, changed) }
}

// secretsOf is name's text among secrets, by the name it has in its section.
func secretsOf(secrets []string, name settings.SecretName) (out []string) {
	for i := 0; i+1 < len(secrets); i += 2 {
		if _, in := name.Place(); secrets[i] == string(name) {
			out = append(out, in, secrets[i+1])
		}
	}
	return out
}

// wholeFilters is v with each list a page sends.
func wholeFilters(v *settings.Filters) settings.Filters {
	f := *v
	f.ExcludeTags = map[settings.Tag][]settings.Surface{}
	maps.Copy(f.ExcludeTags, v.ExcludeTags)
	f.ArrTagsInclude, f.ArrTagsExclude = append([]settings.ArrTag{}, v.ArrTagsInclude...), append([]settings.ArrTag{}, v.ArrTagsExclude...)
	f.Ignore = append(settings.Ignored{}, v.Ignore...)
	return f
}

func saveSection[T any](ctx context.Context, p *passHarness, tx *sqlitestore.Tx, s *libsettings.Section[T], v T, saved *savedSettings, follows func(*T, []string) settings.Follows, secrets ...string) error {
	st, err := storetest.SaveIn(ctx, tx, s, v, secrets...)
	if err != nil {
		return err
	}
	f := follows(&st.Value, st.Changed)
	return p.c.db.db.Join(ctx, tx, store.OpSettings, func(tx *store.Tx) error {
		n, err := p.c.follow(tx, s.Name, st.Changed, &f)
		if err != nil {
			return err
		}
		saved.copies += n
		saved.seq, err = tx.Head()
		return errors.Join(err, savedAt(tx, s.Name, p.deps.clock.Now()))
	})
}

// section is GET /api/settings/{name} as c.
func section[T any](t harnessT, p *passHarness, c credential, name string) settingsapi.View[T] {
	t.Helper()
	return decodeAnswer[settingsapi.View[T]](t, "GET "+name, p.call(t, c, http.MethodGet, "/api/settings/"+name, nil), http.StatusOK)
}

// putSection saves v with secrets, by name and text in turn, over the section at tag.
func (p *passHarness) putSection(t harnessT, c credential, name, tag string, v any, secrets ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := p.request(t, c, http.MethodPut, "/api/settings/"+name, sectionBody(t, v, secrets...))
	r.Header.Set("If-Match", strconv.Quote(tag))
	return p.serveDaemon(t, r)
}

// sectionBody is v as a save or a test sends it.
func sectionBody(t harnessT, v any, secrets ...string) []byte {
	t.Helper()
	body := map[string]any{"value": v}
	typed := map[string]string{}
	for i := 0; i+1 < len(secrets); i += 2 {
		typed[secrets[i]] = secrets[i+1]
	}
	if len(typed) > 0 {
		body["secrets"] = typed
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return b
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
