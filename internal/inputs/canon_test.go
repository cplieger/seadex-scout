package inputs

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"pgregory.net/rapid"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("inputs.catalogue", func(t *testing.T) { storetest.CanonicalProperty[catalogueRow](t, genCatalogueRow) })
	t.Run("inputs.catalogue_meta", func(t *testing.T) { storetest.CanonicalProperty[catalogueMetaRow](t, nil) })
	t.Run("inputs.library", func(t *testing.T) { storetest.CanonicalProperty[libraryRow](t, genLibraryRow) })
	t.Run("inputs.library_meta", func(t *testing.T) { storetest.CanonicalProperty[libraryMetaRow](t, nil) })
	t.Run("inputs.mapping", func(t *testing.T) { storetest.CanonicalProperty[mappingRow](t, genMappingRow) })
	t.Run("inputs.mapping_meta", func(t *testing.T) { storetest.CanonicalProperty[mappingMetaRow](t, nil) })
	t.Run("inputs.anilist_memo", func(t *testing.T) { storetest.CanonicalProperty[memoRow](t, genMemoRow) })
	t.Run("inputs.seadex_tags", func(t *testing.T) { storetest.CanonicalProperty[tagRow](t, nil) })
}

var smallInt = rapid.IntRange(0, 6)

// positioned draws a list and numbers its elements, as a row built from an
// ordered source does.
func positioned[T any](t *rapid.T, label string, gen *rapid.Generator[T], set func(*T, int)) []T {
	xs := rapid.SliceOfN(gen, 0, 4).Draw(t, label)
	for i := range xs {
		set(&xs[i], i)
	}
	return xs
}

var genRevision = rapid.Custom(func(t *rapid.T) release.Revision {
	r := rapid.SampledFrom([]release.Revision{
		{},
		release.ArrRevision(1, false),
		release.ArrRevision(2, false),
		release.ArrRevision(2, true),
		release.ParseTitleRevision("PROPER"),
	}).Draw(t, "marker")
	r.Version = smallInt.Draw(t, "version")
	return r
})

var genCatalogueRow = rapid.Custom(func(t *rapid.T) catalogueRow {
	file := rapid.Custom(func(t *rapid.T) fileRow {
		return fileRow{Name: rapid.String().Draw(t, "name"), Length: rapid.Int64().Draw(t, "length")}
	})
	torrent := rapid.Custom(func(t *rapid.T) torrentRow {
		return torrentRow{
			ReleaseGroup: rapid.String().Draw(t, "group"),
			Tracker:      rapid.String().Draw(t, "tracker"),
			InfoHash:     rapid.String().Draw(t, "hash"),
			URL:          rapid.String().Draw(t, "url"),
			Files:        positioned(t, "files", file, func(f *fileRow, i int) { f.Pos = i }),
			Tags:         rapid.SliceOf(rapid.String()).Draw(t, "tags"),
			IsBest:       rapid.Bool().Draw(t, "best"),
			DualAudio:    rapid.Bool().Draw(t, "dual"),
		}
	})
	return catalogueRow{
		Notes:           rapid.String().Draw(t, "notes"),
		TheoreticalBest: rapid.String().Draw(t, "theoretical_best"),
		Torrents:        positioned(t, "torrents", torrent, func(x *torrentRow, i int) { x.Pos = i }),
		Incomplete:      rapid.Bool().Draw(t, "incomplete"),
	}
})

var genListedRow = rapid.Custom(func(t *rapid.T) listedRow {
	return listedRow{
		Group:    rapid.String().Draw(t, "group"),
		Revision: genRevision.Draw(t, "revision"),
		HasFile:  rapid.Bool().Draw(t, "has_file"),
	}
})

var genLibraryRow = rapid.Custom(func(t *rapid.T) libraryRow {
	strs := rapid.SliceOf(rapid.String())
	revs := rapid.MapOf(rapid.String(), genRevision)
	return libraryRow{
		SeasonGroups:    rapid.MapOf(smallInt, strs).Draw(t, "season_groups"),
		SeasonRevisions: rapid.MapOf(smallInt, revs).Draw(t, "season_revisions"),
		SeasonEpisodes:  rapid.MapOf(smallInt, rapid.MapOf(smallInt, rapid.Make[library.Episode]())).Draw(t, "season_episodes"),
		FileBytes:       rapid.MapOf(smallInt, rapid.Int64()).Draw(t, "file_bytes"),
		Revisions:       revs.Draw(t, "revisions"),
		Specials:        rapid.MapOf(smallInt, genListedRow).Draw(t, "specials"),
		Listed:          rapid.MapOf(smallInt, rapid.MapOf(smallInt, genListedRow)).Draw(t, "listed"),
		EpisodeTVDB:     rapid.MapOf(smallInt, rapid.MapOf(smallInt, smallInt)).Draw(t, "episode_tvdb"),
		Order:           rapid.Make[library.Order]().Draw(t, "order"),
		Arr:             rapid.SampledFrom([]string{library.ArrSonarr, library.ArrRadarr}).Draw(t, "arr"),
		Title:           rapid.String().Draw(t, "title"),
		ArrURL:          rapid.String().Draw(t, "arr_url"),
		AltTitles:       strs.Draw(t, "alt_titles"),
		AniListIDs:      rapid.SliceOf(smallInt).Draw(t, "anilist_ids"),
		Groups:          strs.Draw(t, "groups"),
		Current: release.Release{
			Group:    rapid.String().Draw(t, "current_group"),
			Codec:    rapid.String().Draw(t, "current_codec"),
			Revision: genRevision.Draw(t, "current_revision"),
		},
		TvdbID:              smallInt.Draw(t, "tvdb_id"),
		TmdbID:              smallInt.Draw(t, "tmdb_id"),
		Year:                smallInt.Draw(t, "year"),
		HasFile:             rapid.Bool().Draw(t, "has_file"),
		Failed:              rapid.Bool().Draw(t, "failed"),
		SpecialsFileUnknown: rapid.Bool().Draw(t, "specials_file_unknown"),
		HasOrder:            rapid.Bool().Draw(t, "has_order"),
		AniListIDsKnown:     rapid.Bool().Draw(t, "anilist_ids_known"),
		SeasonEpisodesKnown: rapid.Bool().Draw(t, "season_episodes_known"),
		SpecialsKnown:       rapid.Bool().Draw(t, "specials_known"),
		ListedKnown:         rapid.Bool().Draw(t, "listed_known"),
		EpisodeTVDBKnown:    rapid.Bool().Draw(t, "episode_tvdb_known"),
	}
})

var genMappingRow = rapid.Custom(func(t *rapid.T) mappingRow {
	ids := rapid.SliceOf(smallInt)
	return mappingRow{
		Facts: factsRow{
			Seasons:          rapid.SliceOf(rapid.Make[seasonRangeRow]()).Draw(t, "seasons"),
			Specials:         ids.Draw(t, "specials"),
			Episodes:         ids.Draw(t, "episodes"),
			SeasonsTvdb:      smallInt.Draw(t, "seasons_tvdb"),
			SpecialsTvdb:     smallInt.Draw(t, "specials_tvdb"),
			SpecialsEpisodes: smallInt.Draw(t, "specials_episodes"),
			EpisodesTvdb:     smallInt.Draw(t, "episodes_tvdb"),
			EpisodesSeason:   smallInt.Draw(t, "episodes_season"),
			SpecialEpisode:   smallInt.Draw(t, "special_episode"),
			Placements:       rapid.SliceOf(rapid.Make[placementRow]()).Draw(t, "placements"),
			PlacementsTvdb:   smallInt.Draw(t, "placements_tvdb"),
		},
		Record: recordRow{
			SeasonKind: rapid.SampledFrom([]string{"", "present", "absent"}).Draw(t, "season_kind"),
			TmdbMovies: positioned(t, "tmdb_movies", rapid.Make[idAt](), func(x *idAt, i int) { x.Pos = i }),
			TvdbID:     smallInt.Draw(t, "tvdb_id"),
			AniDBID:    smallInt.Draw(t, "anidb_id"),
			SeasonTvdb: smallInt.Draw(t, "season_tvdb"),
		},
		HasFacts:  rapid.Bool().Draw(t, "has_facts"),
		HasRecord: rapid.Bool().Draw(t, "has_record"),
	}
})

var genMemoRow = rapid.Custom(func(t *rapid.T) memoRow {
	return memoRow{
		Format:   rapid.String().Draw(t, "format"),
		Titles:   positioned(t, "titles", rapid.Make[titleAt](), func(x *titleAt, i int) { x.Pos = i }),
		Expiry:   store.Millis(rapid.Int64().Draw(t, "expiry")),
		Year:     smallInt.Draw(t, "year"),
		NotFound: rapid.Bool().Draw(t, "not_found"),
	}
})
