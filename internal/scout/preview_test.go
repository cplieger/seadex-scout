package scout

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// frierenOn is a draft routing Frieren's entry to season on TVDB series tvdb.
func frierenOn(tvdb, season int) *mapping.Record {
	return &mapping.Record{AniListID: frierenCopy.AniListID, TvdbID: tvdb, SeasonKind: mapping.SeasonPresent, SeasonTvdb: season}
}

func (f *verifyFixture) preview(t *testing.T, draft *mapping.Record) Preview {
	t.Helper()
	p, err := f.scout.PreviewOverride(t.Context(), f.st, draft)
	if err != nil {
		t.Fatalf("PreviewOverride: %v", err)
	}
	return p
}

func TestPreviewOverride(t *testing.T) {
	t.Run("the stored overrides judge the copy as the full check stored it", func(t *testing.T) {
		f := newVerifyFixture(t)
		stored, _ := f.copy(t)
		before, ok := f.preview(t, frierenOn(123, 2)).Before[frierenCopy]
		if !ok {
			t.Fatal("the preview's before holds no Frieren copy")
		}
		if before.Judged.Scope.Season != 1 || before.Judged.Action != stored.Judged.Action || before.Judged.Verdict != stored.Judged.Verdict {
			t.Errorf("before = scope %+v %s %s, want the stored season 1 %s %s",
				before.Judged.Scope, before.Judged.Verdict, before.Judged.Action, stored.Judged.Verdict, stored.Judged.Action)
		}
	})

	t.Run("a draft naming animap's own route changes nothing", func(t *testing.T) {
		f := newVerifyFixture(t)
		p := f.preview(t, frierenOn(123, 1))
		b, a := p.Before[frierenCopy], p.After[frierenCopy]
		if b.Judged.Scope.Season != a.Judged.Scope.Season || b.Judged.Verdict != a.Judged.Verdict || b.Judged.Action != a.Judged.Action || b.Item != a.Item {
			t.Errorf("after = %+v %s %s item %d, want before's %+v %s %s item %d",
				a.Judged.Scope, a.Judged.Verdict, a.Judged.Action, a.Item, b.Judged.Scope, b.Judged.Verdict, b.Judged.Action, b.Item)
		}
	})

	t.Run("a draft on a season the series holds no file in judges that season", func(t *testing.T) {
		f := newVerifyFixture(t)
		after, ok := f.preview(t, frierenOn(123, 2)).After[frierenCopy]
		if !ok {
			t.Fatal("the preview's after holds no Frieren copy")
		}
		if after.Item != 7 || after.Judged.Scope.Season != 2 || after.Judged.Verdict != string(wire.VerdictNoFile) {
			t.Errorf("after = item %d scope %+v verdict %s, want series 7 season 2 no_file", after.Item, after.Judged.Scope, after.Judged.Verdict)
		}
	})

	t.Run("a draft on a series Sonarr does not hold takes the copy away", func(t *testing.T) {
		f := newVerifyFixture(t)
		p := f.preview(t, frierenOn(999, 1))
		if _, ok := p.Before[frierenCopy]; !ok {
			t.Error("the preview's before holds no Frieren copy")
		}
		if a, ok := p.After[frierenCopy]; ok {
			t.Errorf("after = %+v, want no Frieren copy", a)
		}
	})

	t.Run("a stored override is the before, and the draft replaces it", func(t *testing.T) {
		f := newVerifyFixture(t)
		body, err := json.Marshal(map[string]any{"anilist_id": frierenCopy.AniListID, "tvdb_id": 123, "season_kind": "present", "season_tvdb": 2})
		if err != nil {
			t.Fatal(err)
		}
		f.st.t.Overrides.Bind(overrides.Hooks{Rejudge: func(*store.Tx) (overrides.Rejudged, error) { return overrides.Rejudged{}, nil }})
		err = f.st.db.Write(t.Context(), overrides.OpSave, func(tx *store.Tx) error {
			_, err := f.st.t.Overrides.Apply(tx, &overrides.Save{Now: time.Now(), Body: body, AniListID: frierenCopy.AniListID, Against: store.Against{Tag: store.Unsaved}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		p := f.preview(t, frierenOn(123, 1))
		if b := p.Before[frierenCopy]; b.Judged.Scope.Season != 2 {
			t.Errorf("before scope = %+v, want the stored override's season 2", b.Judged.Scope)
		}
		if a := p.After[frierenCopy]; a.Judged.Scope.Season != 1 {
			t.Errorf("after scope = %+v, want the draft's season 1", a.Judged.Scope)
		}
	})

	t.Run("an unlisted entry previews no copy of a series a listed entry covers", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{sibling: true})
		f.sd.entries = f.sd.entries[:1]
		if f.scout.Run(t.Context(), passes.Request{Kind: passes.KindFull}).Failed {
			t.Fatal("the full check failed")
		}
		if c, found := f.copyOf(t, frierenS2Copy); found {
			t.Fatalf("season 2's stored copy = %+v, want none once SeaDex lists Frieren alone", c)
		}
		draft := &mapping.Record{AniListID: frierenS2Copy.AniListID, TvdbID: 123, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 2}
		p := f.preview(t, draft)
		for side, copies := range map[string]map[view.Key]view.Copy{"before": p.Before, "after": p.After} {
			if c, ok := copies[frierenS2Copy]; ok {
				t.Errorf("%s = %s %s, want no season 2 copy, as the full check stored none", side, c.Shape, c.Judged.Verdict)
			}
		}
	})

	t.Run("a preview writes nothing", func(t *testing.T) {
		f := newVerifyFixture(t)
		rev, head := storetest.Rev(t, f.st.db), f.head(t)
		stored, _ := f.copy(t)
		f.preview(t, frierenOn(999, 1))
		if got := storetest.Rev(t, f.st.db); got != rev {
			t.Errorf("the preview changed the store: rev %d, want %d", got, rev)
		}
		if got := f.head(t); got != head {
			t.Errorf("seq head = %d, want %d", got, head)
		}
		if c, found := f.copy(t); !found || c.Version != stored.Version {
			t.Errorf("stored copy = %+v (found %v), want it unchanged at version %d", c, found, stored.Version)
		}
	})

	t.Run("a copy whose files are unread previews as kept on both sides", func(t *testing.T) {
		f := newVerifyFixture(t)
		storetest.Write(t, f.st.db, func(tx *store.Tx) error {
			it, _, err := f.st.t.Inputs.LibraryItem(tx.Read(), library.ArrSonarr, 7)
			if err != nil {
				return err
			}
			it.Failed = true
			_, err = f.st.t.Inputs.PutLibraryItem(tx, &it)
			return err
		})
		p := f.preview(t, frierenOn(123, 2))
		for side, c := range map[string]view.Copy{"before": p.Before[frierenCopy], "after": p.After[frierenCopy]} {
			if c.Shape != view.ShapeKept {
				t.Errorf("%s shape = %q, want kept", side, c.Shape)
			}
		}
	})

	t.Run("a draft leaving the entry to a title lookup the memo cannot answer keeps both arrs", func(t *testing.T) {
		f := newVerifyFixture(t)
		storetest.Write(t, f.st.db, func(tx *store.Tx) error {
			return f.st.t.Inputs.ReplaceMemo(tx, &match.Memo{})
		})
		p := f.preview(t, &mapping.Record{AniListID: frierenCopy.AniListID, SeasonKind: mapping.SeasonAbsent})
		if b := p.Before[frierenCopy]; b.Shape != view.ShapeJudged {
			t.Errorf("before shape = %q, want judged", b.Shape)
		}
		for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
			if a := p.After[view.Key{Arr: arr, AniListID: frierenCopy.AniListID}]; a.Shape != view.ShapeKept {
				t.Errorf("after %s shape = %q, want kept", arr, a.Shape)
			}
		}
	})

	t.Run("only the draft's entry is judged", func(t *testing.T) {
		f := newVerifyFixtureWith(t, verifyOptions{sibling: true, otherSeries: true})
		p := f.preview(t, frierenOn(123, 2))
		for _, side := range []map[view.Key]view.Copy{p.Before, p.After} {
			for k := range side {
				if k.AniListID != frierenCopy.AniListID {
					t.Errorf("the preview judged %v", k)
				}
			}
		}
	})
}
