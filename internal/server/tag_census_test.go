package server

import (
	"maps"
	"net/http"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestTagsFollowTheStoredCatalogue: the tags answered are those of the whole
// catalogue as the last check left it, so a quick check's window counts beside
// the entries it left, and a tag that went stays only while a filter names it.
func TestTagsFollowTheStoredCatalogue(t *testing.T) {
	f := newReadsFixture(t)
	entry := func(alID int, torrents ...[]string) seadex.Entry {
		e := seadex.Entry{AniListID: alID}
		for _, tags := range torrents {
			e.Torrents = append(e.Torrents, seadex.Torrent{Tags: tags})
		}
		return e
	}
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Settings.Apply(tx, &settings.Filters{ExcludeTags: map[string][]string{"hdr": {"feed"}, "dub": {"feed"}}}, 0, readsT0)
		return err
	})
	for _, step := range []struct {
		name  string
		write func(tx *store.Tx) error
		want  map[string]int
	}{
		{
			name: "a full check counts a tag once per torrent in any spelling, and none of only unsafe runes",
			write: func(tx *store.Tx) error {
				return f.rd.Inputs.ReplaceCatalogue(tx, []seadex.Entry{
					entry(1, []string{"Dual Audio", "dual audio"}, []string{"Dual Audio", "\u202e"}), entry(2, []string{" HDR "}),
				}, readsT0)
			},
			want: map[string]int{"dual audio": 2, "hdr": 1, "dub": 0},
		},
		{
			name: "a quick check's window counts beside the entries it left",
			write: func(tx *store.Tx) error {
				_, err := f.rd.Inputs.PutEntries(tx, []seadex.Entry{entry(2, []string{"HDR"}, []string{"Remux"}), entry(3, []string{"Remux"})})
				return err
			},
			want: map[string]int{"dual audio": 2, "hdr": 1, "remux": 2, "dub": 0},
		},
		{
			name: "a tag that went stays only while a filter names it",
			write: func(tx *store.Tx) error {
				return f.rd.Inputs.ReplaceCatalogue(tx, []seadex.Entry{entry(1, nil)}, readsT0)
			},
			want: map[string]int{"hdr": 0, "dub": 0},
		},
		{
			name: "one that is gone leaves with its last exclusion, and its neighbour stays",
			write: func(tx *store.Tx) error {
				_, err := f.rd.Settings.Apply(tx, &settings.Filters{ExcludeTags: map[string][]string{"dub": {"feed"}}}, 1, readsT0)
				return err
			},
			want: map[string]int{"dub": 0},
		},
	} {
		f.write(t, step.write)
		var answer wire.Tags
		if w := f.get(t, "/api/tags/all", &answer); w.Code != http.StatusOK {
			t.Fatalf("GET /api/tags = %d %s", w.Code, w.Body)
		}
		got := map[string]int{}
		for _, tag := range answer.Tags {
			got[tag.Tag] = int(tag.Count)
		}
		if !maps.Equal(got, step.want) {
			t.Errorf("%s: tags = %v, want %v", step.name, got, step.want)
		}
	}
}
