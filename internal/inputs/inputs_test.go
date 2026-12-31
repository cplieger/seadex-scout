package inputs_test

import (
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

type fixture struct {
	st *store.Store
	in *inputs.Tables
}

func openStore(t *testing.T) *fixture {
	t.Helper()
	return &fixture{st: storetest.Open(t), in: &inputs.Tables{}}
}

func (f *fixture) write(t *testing.T, fn func(*store.Tx) error) {
	t.Helper()
	storetest.Write(t, f.st, fn)
}

func (f *fixture) read(t *testing.T, fn func(*store.ReadTx) error) {
	t.Helper()
	storetest.Read(t, f.st, fn)
}

func ms(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func frierenEntry() seadex.Entry {
	return seadex.Entry{
		AniListID:       154587,
		Notes:           "The BD release fixes the TV broadcast's crushed blacks.",
		TheoreticalBest: "A future remux with the Japanese BD's lossless audio.",
		Torrents: []seadex.Torrent{
			{
				ReleaseGroup: "Zeta", Tracker: "Nyaa", InfoHash: "b2", URL: "https://nyaa.si/view/2",
				Files: []seadex.File{{Name: "Frieren - 02.mkv", Length: 900}, {Name: "Frieren - 01.mkv", Length: 800}},
				Tags:  []string{"Best", "Dual Audio"}, IsBest: true, DualAudio: true,
			},
			{ReleaseGroup: "Alpha", Tracker: "AB", URL: "https://animebytes.tv/torrent/1"},
		},
	}
}

func TestCatalogue(t *testing.T) {
	f := openStore(t)
	frieren := frierenEntry()
	other := seadex.Entry{AniListID: 21, Incomplete: true}
	t1 := ms("2026-11-01T10:00:00.123Z")
	f.write(t, func(tx *store.Tx) error { return f.in.ReplaceCatalogue(tx, []seadex.Entry{frieren, other}, t1) })

	read := func(t *testing.T) (got []seadex.Entry, fetchedAt time.Time) {
		t.Helper()
		f.read(t, func(r *store.ReadTx) (err error) {
			if got, err = f.in.Catalogue(r); err != nil {
				return err
			}
			fetchedAt, err = f.in.CatalogueFetchedAt(r)
			return err
		})
		return got, fetchedAt
	}

	t.Run("entries read back ascending and whole", func(t *testing.T) {
		got, fetchedAt := read(t)
		if want := []seadex.Entry{other, frieren}; !reflect.DeepEqual(got, want) {
			t.Errorf("Catalogue = %+v, want %+v", got, want)
		}
		if !fetchedAt.Equal(t1) {
			t.Errorf("CatalogueFetchedAt = %v, want %v", fetchedAt, t1)
		}
	})

	t.Run("the same catalogue fetched later writes nothing", func(t *testing.T) {
		before := storetest.Rev(t, f.st)
		f.write(t, func(tx *store.Tx) error {
			return f.in.ReplaceCatalogue(tx, []seadex.Entry{frieren, other}, t1.Add(time.Hour))
		})
		if after := storetest.Rev(t, f.st); after != before {
			t.Errorf("an unchanged catalogue moved rev %d -> %d", before, after)
		}
		if _, fetchedAt := read(t); !fetchedAt.Equal(t1) {
			t.Errorf("CatalogueFetchedAt = %v, want the last change's %v", fetchedAt, t1)
		}
	})

	t.Run("a window adds and deletes nothing else", func(t *testing.T) {
		added := seadex.Entry{AniListID: 99, Notes: "new"}
		f.write(t, func(tx *store.Tx) error { _, err := f.in.PutEntries(tx, []seadex.Entry{added}); return err })
		got, _ := read(t)
		if want := []seadex.Entry{other, added, frieren}; !reflect.DeepEqual(got, want) {
			t.Errorf("Catalogue = %+v, want %+v", got, want)
		}
	})

	t.Run("a complete catalogue deletes what it no longer lists", func(t *testing.T) {
		t2 := ms("2026-11-02T10:00:00Z")
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceCatalogue(tx, []seadex.Entry{frieren}, t2) })
		got, fetchedAt := read(t)
		if want := []seadex.Entry{frieren}; !reflect.DeepEqual(got, want) {
			t.Errorf("Catalogue = %+v, want %+v", got, want)
		}
		if !fetchedAt.Equal(t2) {
			t.Errorf("CatalogueFetchedAt = %v, want %v", fetchedAt, t2)
		}
	})
}

func sonarrItem() library.Item {
	return library.Item{
		Arr: library.ArrSonarr, ArrID: 7, Title: "Frieren", TvdbID: 424536, Year: 2023, HasFile: true,
		ArrURL:          "https://sonarr.example/series/frieren",
		AltTitles:       []string{"Sousou no Frieren"},
		AniListIDs:      []int{},
		Groups:          []string{"zeta"},
		SeasonGroups:    map[int][]string{1: {"zeta"}},
		SeasonRevisions: map[int]map[string]release.Revision{1: {"zeta": release.ArrRevision(2, false)}},
		SeasonEpisodes:  map[int]map[int]library.Episode{1: {1: {File: 11, Absolute: 1}}},
		FileBytes:       map[int]int64{11: 1 << 30},
		Specials:        map[int]library.ListedEpisode{},
		Listed:          map[int]map[int]library.ListedEpisode{1: {1: {Group: "zeta", HasFile: true}, 2: {}}},
		EpisodeTVDB:     map[int]map[int]int{1: {1: 9350138, 2: 0}},
		Order:           &library.Order{Type: "dvd", Name: "DVD"},
		Current:         release.Release{Group: "zeta", Resolution: "1080p"},
	}
}

func radarrItem() library.Item {
	return library.Item{
		Arr: library.ArrRadarr, ArrID: 3, Title: "Suzume", TmdbID: 916224, HasFile: true,
		FileBytes: map[int]int64{5: 4 << 30},
		Revisions: map[string]release.Revision{"alpha": release.ArrRevision(1, false)},
	}
}

func TestLibrary(t *testing.T) {
	f := openStore(t)
	unknown := library.Item{Arr: library.ArrSonarr, ArrID: 2, Title: "Unread", Failed: true, SpecialsFileUnknown: true}
	f.write(t, func(tx *store.Tx) error {
		if _, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{sonarrItem(), unknown}); err != nil {
			return err
		}
		_, err := f.in.ReplaceLibrary(tx, library.ArrRadarr, []library.Item{radarrItem()})
		return err
	})

	libraryOf := func(t *testing.T, arr string) []library.Item {
		var got []library.Item
		f.read(t, func(r *store.ReadTx) (err error) { got, err = f.in.Library(r, arr); return err })
		return got
	}

	t.Run("each arr's items read back whole, unknowns kept apart from empty answers", func(t *testing.T) {
		if got, want := libraryOf(t, library.ArrSonarr), []library.Item{unknown, sonarrItem()}; !reflect.DeepEqual(got, want) {
			t.Errorf("Library(sonarr) = %+v\nwant %+v", got, want)
		}
		if got, want := libraryOf(t, library.ArrRadarr), []library.Item{radarrItem()}; !reflect.DeepEqual(got, want) {
			t.Errorf("Library(radarr) = %+v\nwant %+v", got, want)
		}
	})

	t.Run("a new list replaces that arr's items and keeps the other arr's", func(t *testing.T) {
		f.write(t, func(tx *store.Tx) error {
			_, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{sonarrItem()})
			return err
		})
		if got, want := libraryOf(t, library.ArrSonarr), []library.Item{sonarrItem()}; !reflect.DeepEqual(got, want) {
			t.Errorf("Library(sonarr) = %+v, want %+v", got, want)
		}
		if got, want := libraryOf(t, library.ArrRadarr), []library.Item{radarrItem()}; !reflect.DeepEqual(got, want) {
			t.Errorf("Library(radarr) = %+v, want %+v", got, want)
		}
	})

	t.Run("an unchanged list writes nothing", func(t *testing.T) {
		before := storetest.Rev(t, f.st)
		f.write(t, func(tx *store.Tx) error {
			_, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{sonarrItem()})
			return err
		})
		if after := storetest.Rev(t, f.st); after != before {
			t.Errorf("an unchanged library moved rev %d -> %d", before, after)
		}
	})

	t.Run("an answer that is empty reads back empty, not unread", func(t *testing.T) {
		unread := library.Item{Arr: library.ArrSonarr, ArrID: 9, Title: "Listed"}
		item := unread
		item.AniListIDs = []int{}
		item.SeasonEpisodes = map[int]map[int]library.Episode{}
		item.Specials = map[int]library.ListedEpisode{}
		item.Listed = map[int]map[int]library.ListedEpisode{}
		item.EpisodeTVDB = map[int]map[int]int{}
		f.write(t, func(tx *store.Tx) error {
			_, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{item})
			return err
		})
		if got, want := libraryOf(t, library.ArrSonarr), []library.Item{item}; !reflect.DeepEqual(got, want) {
			t.Errorf("Library(sonarr) = %#v\nwant %#v", got, want)
		}
		if inputs.SameItem(&item, &unread) {
			t.Error("SameItem holds an empty answer and an unread one for the same")
		}
	})
}

func mappingFixture() mapping.Cache {
	return mapping.Cache{
		Tag:           "v2026.11.01",
		RefusedTag:    "v2026.10.30",
		RefusedReason: "refresh checksum mismatch",
		RefusedBy: mapping.Reader{
			Build:   "v3.0.0-dev.40",
			Version: 2,
			Limits:  mapread.Limits{MaxDocumentBytes: 32 << 20, MaxRows: 131072, MaxRowBytes: 262144, MaxEpisodes: 2097152},
		},
		Records: []mapping.Record{
			{AniListID: 154587, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1, AniDBID: 17617},
			{AniListID: 21, TmdbMovies: []int{40, 12}, SeasonKind: mapping.SeasonAbsent},
			{AniListID: 154587, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 2},
		},
		Mappings: map[int]mapping.Mapping{
			17617: {
				Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 28}}, SeasonsTvdb: 424536,
				Placements:     []mapping.Placement{{Season: 0, Episode: 2, TVDBID: 9002}, {Season: 1, Episode: 1}, {Season: 1, Episode: 2, TVDBID: 9102}},
				PlacementsTvdb: 424536,
			},
			900: {Specials: []int{1, 2}, SpecialsTvdb: 5, SpecialsEpisodes: 2},
		},
		AniListMappings: map[int]mapping.Mapping{
			21: {Episodes: []int{3, 4}, EpisodesTvdb: 81797, EpisodesSeason: 1},
		},
	}
}

func TestMappingCache(t *testing.T) {
	f := openStore(t)
	c := mappingFixture()
	f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMappingCache(tx, &c) })

	read := func(t *testing.T) mapping.Cache {
		var got mapping.Cache
		f.read(t, func(r *store.ReadTx) (err error) { got, err = f.in.MappingCache(r); return err })
		return got
	}

	t.Run("the effective records and both fact maps read back", func(t *testing.T) {
		want := mapping.Cache{
			Tag: c.Tag, RefusedTag: c.RefusedTag, RefusedReason: c.RefusedReason, RefusedBy: c.RefusedBy,
			Records: []mapping.Record{
				{AniListID: 21, TmdbMovies: []int{40, 12}, SeasonKind: mapping.SeasonAbsent},
				{AniListID: 154587, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 2},
			},
			Mappings:        c.Mappings,
			AniListMappings: c.AniListMappings,
		}
		if got := read(t); !reflect.DeepEqual(got, want) {
			t.Errorf("MappingCache = %+v\nwant %+v", got, want)
		}
	})

	t.Run("a stored release is not written again, a new refusal is", func(t *testing.T) {
		again := mappingFixture()
		again.Records = again.Records[:1]
		before := storetest.Rev(t, f.st)
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMappingCache(tx, &again) })
		if after := storetest.Rev(t, f.st); after != before {
			t.Errorf("the stored release moved rev %d -> %d", before, after)
		}
		again.RefusedTag = "v2026.11.02"
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMappingCache(tx, &again) })
		if got := read(t); len(got.Records) != 2 || got.RefusedTag != again.RefusedTag {
			t.Errorf("MappingCache = %+v, want the stored records and refused tag %s", got, again.RefusedTag)
		}
	})

	t.Run("a smaller cache deletes the records and facts it dropped", func(t *testing.T) {
		smaller := mapping.Cache{
			Tag:      "v2026.11.02",
			Records:  []mapping.Record{{AniListID: 21, TmdbMovies: []int{40}}},
			Mappings: map[int]mapping.Mapping{900: c.Mappings[900]},
		}
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMappingCache(tx, &smaller) })
		if got := read(t); !reflect.DeepEqual(got, smaller) {
			t.Errorf("MappingCache = %+v\nwant %+v", got, smaller)
		}
	})

	t.Run("the check time is not stored", func(t *testing.T) {
		checked := mappingFixture()
		checked.FetchedAt = ms("2026-11-03T00:00:00Z")
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMappingCache(tx, &checked) })
		if got := read(t); !got.FetchedAt.IsZero() {
			t.Errorf("MappingCache.FetchedAt = %v, want zero", got.FetchedAt)
		}
	})
}

func TestMappingFactsJoinAsTheIndexJoins(t *testing.T) {
	f := openStore(t)
	t.Run("no stored map has no tag", func(t *testing.T) {
		var tag string
		f.read(t, func(r *store.ReadTx) (err error) { tag, err = f.in.MappingTag(r); return err })
		if tag != "" {
			t.Errorf("MappingTag = %q, want empty", tag)
		}
	})
	c := mappingFixture()
	f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMappingCache(tx, &c) })
	idx := c.Index(nil)
	cases := []struct {
		name string
		rec  mapping.Record
	}{
		{"a record joined on its AniDB id", mapping.Record{AniListID: 154587, AniDBID: 17617, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}},
		{"a record joined on its AniList id", mapping.Record{AniListID: 21, TvdbID: 81797, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}},
		{"a record naming another series loses the facts", mapping.Record{AniListID: 154587, AniDBID: 17617, TvdbID: 1, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1}},
		{"a record naming another season loses the season episodes", mapping.Record{AniListID: 21, TvdbID: 81797, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 2}},
		{"an AniDB id with no facts", mapping.Record{AniListID: 7, AniDBID: 8, TvdbID: 5}},
		{"an id animap has no facts for", mapping.Record{AniListID: 999}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, _ := idx.MappingFor(&tc.rec)
			var got mapping.Mapping
			f.read(t, func(r *store.ReadTx) (err error) { got, err = f.in.MappingFacts(r, &tc.rec); return err })
			if !reflect.DeepEqual(got, want) {
				t.Errorf("MappingFacts = %+v\nwant %+v", got, want)
			}
		})
	}
	t.Run("the tag is the stored map's release", func(t *testing.T) {
		var tag string
		f.read(t, func(r *store.ReadTx) (err error) { tag, err = f.in.MappingTag(r); return err })
		if tag != c.Tag {
			t.Errorf("MappingTag = %q, want %q", tag, c.Tag)
		}
	})
}

func TestMemo(t *testing.T) {
	f := openStore(t)
	memo := match.Memo{Entries: map[int]match.MemoEntry{
		154587: {Titles: []string{"Sousou no Frieren", "Frieren: Beyond Journey's End"}, Format: "TV", Year: 2023, Expiry: ms("2026-12-01T00:00:00.250Z")},
		5:      {NotFound: true, Expiry: ms("2026-11-20T00:00:00Z")},
	}}
	f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMemo(tx, &memo) })

	read := func(t *testing.T) match.Memo {
		var got match.Memo
		f.read(t, func(r *store.ReadTx) (err error) { got, err = f.in.Memo(r); return err })
		return got
	}
	t.Run("entries read back with their title order", func(t *testing.T) {
		if got := read(t); !reflect.DeepEqual(got.Entries, memo.Entries) {
			t.Errorf("Memo = %+v, want %+v", got.Entries, memo.Entries)
		}
	})
	t.Run("a pruned entry is deleted", func(t *testing.T) {
		pruned := match.Memo{Entries: map[int]match.MemoEntry{5: memo.Entries[5]}}
		f.write(t, func(tx *store.Tx) error { return f.in.ReplaceMemo(tx, &pruned) })
		if got := read(t); !reflect.DeepEqual(got.Entries, pruned.Entries) {
			t.Errorf("Memo = %+v, want %+v", got.Entries, pruned.Entries)
		}
	})
}

// TestReadTimes: a title's read time moves when its read is stored, not when
// its row is written, and a row's write leaves it alone. A title its arr has
// listed and no read has had whole counts as read before every import.
func TestReadTimes(t *testing.T) {
	f := openStore(t)
	first, second := time.UnixMilli(1000).UTC(), time.UnixMilli(2000).UTC()
	put := func(at time.Time, ids ...int) {
		t.Helper()
		f.write(t, func(tx *store.Tx) error {
			if _, err := f.in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{sonarrItem(), {Arr: library.ArrSonarr, ArrID: 2, Title: at.String(), Failed: true}}); err != nil {
				return err
			}
			if err := f.in.MarkListed(tx, library.ArrSonarr); err != nil {
				return err
			}
			return f.in.MarkRead(tx, library.ArrSonarr, ids, at)
		})
	}
	times := func() (out map[int]time.Time) {
		f.read(t, func(r *store.ReadTx) (err error) {
			out, err = f.in.ReadTimes(r, library.ArrSonarr, []int{sonarrItem().ArrID, 2, 99})
			return err
		})
		return out
	}
	put(first, sonarrItem().ArrID)
	if got, want := times(), map[int]time.Time{sonarrItem().ArrID: first, 2: time.UnixMilli(0).UTC()}; !maps.Equal(got, want) {
		t.Errorf("read times %v, want %v", got, want)
	}
	put(second, 2)
	if got, want := times(), map[int]time.Time{sonarrItem().ArrID: first, 2: second}; !maps.Equal(got, want) {
		t.Errorf("read times %v, want %v", got, want)
	}
	f.write(t, func(tx *store.Tx) error { return f.in.ForgetReads(tx, library.ArrSonarr) })
	f.write(t, func(tx *store.Tx) error { return f.in.MarkRead(tx, library.ArrSonarr, []int{2}, second) })
	if got := times(); len(got) != 0 {
		t.Errorf("read times %v after the arr moved and before it listed a title, want none", got)
	}
}
