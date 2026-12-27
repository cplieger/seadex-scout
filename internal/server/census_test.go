package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func TestTagsRead(t *testing.T) {
	f := newReadsFixture(t)
	t1 := readsT0.Add(-48 * time.Hour)
	f.write(t, func(tx *store.Tx) error {
		census := []inputs.TagCount{
			{Tag: "best release", Label: "Best Release", Torrents: 9},
			{Tag: "dub", Label: "Dub", Torrents: 40},
			{Tag: tagfilter.Canonical("Deband\u202erecommended"), Label: "Deband\u202erecommended", Torrents: 9},
			{Tag: "gone", Label: "Gone", Torrents: 3},
		}
		filters := &settings.Filters{ExcludeTags: map[string][]string{"gone": {"feed"}, "typed": {"feed"}, "dub": {"feed"}}}
		if _, err := f.rd.Settings.Apply(tx, filters, 0, readsT0); err != nil {
			return err
		}
		if err := f.rd.Inputs.ApplyCensus(tx, census, filters.NamesTag, t1); err != nil {
			return err
		}
		return f.rd.Inputs.ApplyCensus(tx, census[:3], filters.NamesTag, readsT0)
	})
	var got wire.Tags
	if w := f.get(t, "/api/v1/tags", &got); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tags = %d %s", w.Code, w.Body)
	}
	var order []string
	for _, tg := range got.Tags {
		order = append(order, tg.Tag)
	}
	t.Run("most used first, then by label, every filter-named tag present", func(t *testing.T) {
		want := []string{"dub", "best release", "deband recommended", "gone", "typed"}
		if !slices.Equal(order, want) {
			t.Errorf("order = %v, want %v", order, want)
		}
	})
	byTag := map[string]wire.Tag{}
	for _, tg := range got.Tags {
		byTag[tg.Tag] = tg
	}
	t.Run("a counted tag is in use with its first-seen time", func(t *testing.T) {
		d := byTag["dub"]
		if d.State != wire.TagInUse || d.Count != 40 || d.Label != "Dub" || d.FirstSeen == nil || !d.FirstSeen.Equal(t1) || d.GoneSince != nil {
			t.Errorf("dub = %+v", d)
		}
	})
	t.Run("a tag at count 0 is no longer used since it went", func(t *testing.T) {
		g := byTag["gone"]
		if g.State != wire.TagNoLongerUsed || g.Count != 0 || g.GoneSince == nil || !g.GoneSince.Equal(readsT0) {
			t.Errorf("gone = %+v", g)
		}
	})
	t.Run("a filter-named tag with no row is not seen", func(t *testing.T) {
		ty := byTag["typed"]
		if ty.State != wire.TagNotSeen || ty.Count != 0 || ty.Label != "typed" || ty.FirstSeen != nil {
			t.Errorf("typed = %+v", ty)
		}
	})
	t.Run("a label crosses through textsafe", func(t *testing.T) {
		if l := byTag["deband recommended"].Label; l != "Deband recommended" {
			t.Errorf("label = %q, want the bidi override replaced", l)
		}
	})
	t.Run("no answered tag carries an unsafe rune", func(t *testing.T) {
		for _, tg := range got.Tags {
			if strings.ContainsRune(tg.Tag, '\u202e') {
				t.Errorf("tag %q carries U+202E", tg.Tag)
			}
		}
	})
	t.Run("an answered key saved as an exclusion names its census row", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error {
			cur, err := f.rd.Settings.Filters(tx.Read())
			if err != nil {
				return err
			}
			cur.ExcludeTags[byTag["deband recommended"].Tag] = []string{"feed"}
			_, err = f.rd.Settings.Apply(tx, &cur, 1, readsT0)
			return err
		})
		var again wire.Tags
		if w := f.get(t, "/api/v1/tags", &again); w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/tags = %d %s", w.Code, w.Body)
		}
		for _, tg := range again.Tags {
			if strings.HasPrefix(tg.Tag, "deband") && tg.State != wire.TagInUse {
				t.Errorf("tag %q = %s, want the census row in use", tg.Tag, tg.State)
			}
		}
	})
}

func TestArrTagsRead(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		c := &settings.Connections{
			Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true},
			Radarr: settings.Arr{URL: "http://radarr:7878", Enabled: true},
		}
		if _, err := f.rd.Settings.Apply(tx, c, 0, readsT0); err != nil {
			return err
		}
		for arr, labels := range map[string][]string{"sonarr": {"anime", "Keep"}, "radarr": {"4k", "Anime"}} {
			if err := f.rd.Inputs.ReplaceLibrary(tx, arr, nil); err != nil {
				return err
			}
			if err := f.rd.Inputs.ReplaceArrTags(tx, arr, labels); err != nil {
				return err
			}
		}
		return nil
	})
	read := func(t *testing.T) []wire.ArrTag {
		t.Helper()
		var got wire.ArrTags
		if w := f.get(t, "/api/v1/arr-tags", &got); w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/arr-tags = %d %s", w.Code, w.Body)
		}
		return got.Tags
	}
	t.Run("the union by label, each with its arrs", func(t *testing.T) {
		got := read(t)
		want := []wire.ArrTag{
			{Label: "4k", Arrs: []wire.Arr{wire.ArrRadarr}},
			{Label: "anime", Arrs: []wire.Arr{wire.ArrSonarr, wire.ArrRadarr}},
			{Label: "Keep", Arrs: []wire.Arr{wire.ArrSonarr}},
		}
		if !slices.EqualFunc(got, want, func(a, b wire.ArrTag) bool { return a.Label == b.Label && slices.Equal(a.Arrs, b.Arrs) }) {
			t.Errorf("tags = %+v, want %+v", got, want)
		}
	})
	t.Run("an arr turned off lists none", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error {
			c := &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}
			_, err := f.rd.Settings.Apply(tx, c, 1, readsT0)
			return err
		})
		got := read(t)
		for _, tg := range got {
			if slices.Contains(tg.Arrs, wire.ArrRadarr) {
				t.Errorf("tag %+v names radarr, which is off", tg)
			}
		}
		if len(got) != 2 {
			t.Errorf("tags = %+v, want sonarr's two", got)
		}
	})
}

func TestArrTagsReadSanitizesLabels(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		c := &settings.Connections{
			Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true},
			Radarr: settings.Arr{URL: "http://radarr:7878", Enabled: true},
		}
		if _, err := f.rd.Settings.Apply(tx, c, 0, readsT0); err != nil {
			return err
		}
		for arr, labels := range map[string][]string{"sonarr": {"hdr", "\u202e"}, "radarr": {"hdr\u202e", " \u200f "}} {
			if err := f.rd.Inputs.ReplaceLibrary(tx, arr, nil); err != nil {
				return err
			}
			if err := f.rd.Inputs.ReplaceArrTags(tx, arr, labels); err != nil {
				return err
			}
		}
		return nil
	})
	var got wire.ArrTags
	if w := f.get(t, "/api/v1/arr-tags", &got); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/arr-tags = %d %s", w.Code, w.Body)
	}
	want := []wire.ArrTag{{Label: "hdr", Arrs: []wire.Arr{wire.ArrSonarr, wire.ArrRadarr}}}
	if !slices.EqualFunc(got.Tags, want, func(a, b wire.ArrTag) bool { return a.Label == b.Label && slices.Equal(a.Arrs, b.Arrs) }) {
		t.Errorf("tags = %+v, want one hdr row naming both arrs and no blank row", got.Tags)
	}
}

func TestFeedKeysRead(t *testing.T) {
	f := newReadsFixture(t)
	t1, t2 := readsT0.Add(-2*time.Hour), readsT0.Add(-time.Hour)
	var used, unused, revoked uint64
	f.write(t, func(tx *store.Tx) error {
		var err error
		if used, err = f.rd.FeedKeys.Create(tx, &feedkeys.New{Name: "Sonarr", Prefix: "sx_ab", Suffix: "yz", Hash: []byte{1}}, t1); err != nil {
			return err
		}
		if unused, err = f.rd.FeedKeys.Create(tx, &feedkeys.New{Name: "Radarr", Prefix: "sx_cd", Suffix: "wx", Hash: []byte{2}}, t1); err != nil {
			return err
		}
		if revoked, err = f.rd.FeedKeys.Create(tx, &feedkeys.New{Name: "Old", Prefix: "sx_ef", Suffix: "uv", Hash: []byte{3}}, t1); err != nil {
			return err
		}
		if err := f.rd.FeedKeys.Revoke(tx, revoked, t2); err != nil {
			return err
		}
		reqs := []telemetry.Request{
			{At: t1, Key: telemetry.Key{ID: used}},
			{At: t2, Key: telemetry.Key{ID: used}},
			{At: readsT0, Key: telemetry.Key{Env: true}},
			{At: t1.Add(time.Minute), Key: telemetry.Key{ID: revoked}},
		}
		return f.rd.Telemetry.Append(tx, reqs, 4, readsT0)
	})
	var got wire.FeedKeys
	w := f.get(t, "/api/v1/feed/keys", &got)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/feed/keys = %d %s", w.Code, w.Body)
	}
	if len(got.Keys) != 3 {
		t.Fatalf("keys = %+v, want 3", got.Keys)
	}
	byID := map[uint64]wire.FeedKey{}
	for _, k := range got.Keys {
		byID[uint64(k.ID)] = k
	}
	t.Run("a key's last use is its newest request", func(t *testing.T) {
		k := byID[used]
		if k.Name != "Sonarr" || k.Prefix != "sx_ab" || k.Suffix != "yz" || !k.CreatedAt.Equal(t1) ||
			k.LastUsed == nil || !k.LastUsed.Equal(t2) || k.RevokedAt != nil {
			t.Errorf("used = %+v", k)
		}
	})
	t.Run("a key never presented has no last use", func(t *testing.T) {
		if k := byID[unused]; k.LastUsed != nil {
			t.Errorf("unused = %+v", k)
		}
	})
	t.Run("a revoked key keeps its time and last use", func(t *testing.T) {
		k := byID[revoked]
		if k.RevokedAt == nil || !k.RevokedAt.Equal(t2) || k.LastUsed == nil || !k.LastUsed.Equal(t1.Add(time.Minute)) {
			t.Errorf("revoked = %+v", k)
		}
	})
}
