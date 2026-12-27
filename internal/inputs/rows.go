package inputs

import (
	"cmp"
	"slices"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/store"
)

// A slice whose order is part of its meaning carries each element's
// position, so Canonicalize can sort by it and an unsorted copy of the same
// list still encodes alike.

type catalogueRow struct {
	Notes           string       `json:"notes,omitempty"`
	TheoreticalBest string       `json:"theoretical_best,omitempty"`
	Torrents        []torrentRow `json:"torrents,omitempty"`
	Incomplete      bool         `json:"incomplete,omitempty"`
}

func (r *catalogueRow) Canonicalize() {
	r.Torrents = byPos(r.Torrents, func(t *torrentRow) int { return t.Pos })
	for i := range r.Torrents {
		t := &r.Torrents[i]
		t.Files = byPos(t.Files, func(f *fileRow) int { return f.Pos })
		t.Tags = sorted(t.Tags)
	}
}

type torrentRow struct {
	ReleaseGroup string    `json:"release_group,omitempty"`
	Tracker      string    `json:"tracker,omitempty"`
	InfoHash     string    `json:"info_hash,omitempty"`
	URL          string    `json:"url,omitempty"`
	Files        []fileRow `json:"files,omitempty"`
	Tags         []string  `json:"tags,omitempty"`
	Pos          int       `json:"pos"`
	IsBest       bool      `json:"is_best,omitempty"`
	DualAudio    bool      `json:"dual_audio,omitempty"`
}

type fileRow struct {
	Name   string `json:"name"`
	Length int64  `json:"length"`
	Pos    int    `json:"pos"`
}

type catalogueMetaRow struct {
	FetchedAt   store.Millis `json:"fetched_at"`
	Entries     int          `json:"entries"`
	Pages       int          `json:"pages,omitempty"`
	TagsDropped int          `json:"tags_dropped,omitempty"`
}

func (*catalogueMetaRow) Canonicalize() {}

// libraryRow is a library.Item. A Known flag keeps the nil a field gives
// for "the walk could not say" apart from an empty answer.
type libraryRow struct {
	SeasonGroups        map[int][]string                    `json:"season_groups,omitempty"`
	SeasonRevisions     map[int]map[string]release.Revision `json:"season_revisions,omitempty"`
	SeasonEpisodes      map[int]map[int]library.Episode     `json:"season_episodes,omitempty"`
	FileBytes           map[int]int64                       `json:"file_bytes,omitempty"`
	Revisions           map[string]release.Revision         `json:"revisions,omitempty"`
	Specials            map[int]listedRow                   `json:"specials,omitempty"`
	Listed              map[int]map[int]listedRow           `json:"listed,omitempty"`
	EpisodeTVDB         map[int]map[int]int                 `json:"episode_tvdb,omitempty"`
	Order               library.Order                       `json:"order,omitzero"`
	Arr                 string                              `json:"arr"`
	Title               string                              `json:"title"`
	ArrURL              string                              `json:"arr_url,omitempty"`
	AltTitles           []string                            `json:"alt_titles,omitempty"`
	AniListIDs          []int                               `json:"anilist_ids,omitempty"`
	Groups              []string                            `json:"groups,omitempty"`
	Current             release.Release                     `json:"current,omitzero"`
	TvdbID              int                                 `json:"tvdb_id,omitempty"`
	TmdbID              int                                 `json:"tmdb_id,omitempty"`
	Year                int                                 `json:"year,omitempty"`
	HasFile             bool                                `json:"has_file,omitempty"`
	Failed              bool                                `json:"failed,omitempty"`
	SpecialsFileUnknown bool                                `json:"specials_file_unknown,omitempty"`
	HasOrder            bool                                `json:"has_order,omitempty"`
	AniListIDsKnown     bool                                `json:"anilist_ids_known,omitempty"`
	SeasonEpisodesKnown bool                                `json:"season_episodes_known,omitempty"`
	SpecialsKnown       bool                                `json:"specials_known,omitempty"`
	ListedKnown         bool                                `json:"listed_known,omitempty"`
	EpisodeTVDBKnown    bool                                `json:"episode_tvdb_known,omitempty"`
}

func (r *libraryRow) Canonicalize() {
	r.AltTitles = sorted(r.AltTitles)
	r.AniListIDs = sorted(r.AniListIDs)
	r.Groups = sorted(r.Groups)
}

type listedRow struct {
	Group    string           `json:"group,omitempty"`
	Revision release.Revision `json:"revision,omitzero"`
	HasFile  bool             `json:"has_file,omitempty"`
}

type libraryMetaRow struct {
	Tags  []string `json:"tags,omitempty"`
	Items int      `json:"items"`
}

func (r *libraryMetaRow) Canonicalize() {
	if len(r.Tags) == 0 {
		r.Tags = nil
		return
	}
	slices.Sort(r.Tags)
}

// mappingRow is, under a record key, the effective record of one AniList id
// with that entry's AniList-keyed facts, and under a facts key, the facts of
// one AniDB anime.
type mappingRow struct {
	Record    recordRow `json:"record,omitzero"`
	Facts     factsRow  `json:"facts,omitzero"`
	HasFacts  bool      `json:"has_facts,omitempty"`
	HasRecord bool      `json:"has_record,omitempty"`
}

func (r *mappingRow) Canonicalize() {
	r.Facts.Seasons = slices.Clone(r.Facts.Seasons)
	slices.SortFunc(r.Facts.Seasons, func(a, b seasonRangeRow) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.First, b.First), cmp.Compare(a.Last, b.Last))
	})
	r.Facts.Seasons = nilIfEmpty(r.Facts.Seasons)
	r.Facts.Specials = sorted(r.Facts.Specials)
	r.Facts.Episodes = sorted(r.Facts.Episodes)
	r.Facts.Placements = slices.Clone(r.Facts.Placements)
	slices.SortFunc(r.Facts.Placements, func(a, b placementRow) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode), cmp.Compare(a.TVDBID, b.TVDBID))
	})
	r.Facts.Placements = nilIfEmpty(r.Facts.Placements)
	r.Record.TmdbMovies = byPos(r.Record.TmdbMovies, func(m *idAt) int { return m.Pos })
}

type recordRow struct {
	SeasonKind string `json:"season_kind,omitempty"`
	TmdbMovies []idAt `json:"tmdb_movies,omitempty"`
	TvdbID     int    `json:"tvdb_id,omitempty"`
	AniDBID    int    `json:"anidb_id,omitempty"`
	SeasonTvdb int    `json:"season_tvdb,omitempty"`
}

type idAt struct {
	ID  int `json:"id"`
	Pos int `json:"pos"`
}

type factsRow struct {
	Seasons          []seasonRangeRow `json:"seasons,omitempty"`
	Specials         []int            `json:"specials,omitempty"`
	Episodes         []int            `json:"episodes,omitempty"`
	Placements       []placementRow   `json:"placements,omitempty"`
	SeasonsTvdb      int              `json:"seasons_tvdb,omitempty"`
	SpecialsTvdb     int              `json:"specials_tvdb,omitempty"`
	SpecialsEpisodes int              `json:"specials_episodes,omitempty"`
	EpisodesTvdb     int              `json:"episodes_tvdb,omitempty"`
	EpisodesSeason   int              `json:"episodes_season,omitempty"`
	SpecialEpisode   int              `json:"special_episode,omitempty"`
	PlacementsTvdb   int              `json:"placements_tvdb,omitempty"`
}

type placementRow struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
	TVDBID  int `json:"tvdb_id,omitempty"`
}

type seasonRangeRow struct {
	Season int `json:"season"`
	First  int `json:"first"`
	Last   int `json:"last"`
}

type mappingMetaRow struct {
	Tag           string    `json:"tag,omitempty"`
	RefusedTag    string    `json:"refused_tag,omitempty"`
	RefusedReason string    `json:"refused_reason,omitempty"`
	RefusedBy     readerRow `json:"refused_by,omitzero"`
}

// readerRow is mapping.Reader: the mapread version, decode limits and app
// build a refusal came from. The zero row is no recorded reader.
type readerRow struct {
	Build            string `json:"build,omitempty"`
	MaxDocumentBytes int64  `json:"max_document_bytes"`
	Version          int    `json:"version"`
	MaxRows          int    `json:"max_rows"`
	MaxRowBytes      int    `json:"max_row_bytes"`
	MaxEpisodes      int    `json:"max_episodes"`
}

func (*mappingMetaRow) Canonicalize() {}

type memoRow struct {
	Format   string       `json:"format,omitempty"`
	Titles   []titleAt    `json:"titles,omitempty"`
	Expiry   store.Millis `json:"expiry,omitempty"`
	Year     int          `json:"year,omitempty"`
	NotFound bool         `json:"not_found,omitempty"`
}

func (r *memoRow) Canonicalize() {
	r.Titles = byPos(r.Titles, func(t *titleAt) int { return t.Pos })
}

type titleAt struct {
	Title string `json:"title"`
	Pos   int    `json:"pos"`
}

type tagRow struct {
	Label     string       `json:"label,omitempty"`
	FirstSeen store.Millis `json:"first_seen"`
	GoneSince store.Millis `json:"gone_since,omitempty"`
	Torrents  int          `json:"torrents"`
}

func (*tagRow) Canonicalize() {}

// itemKey is (arr, arr item id): the arr's length byte and name, then the id
// big-endian, so one arr's items are one exact prefix.
type itemKey struct {
	Arr string
	ID  uint64
}

// mappingKey is a key space byte, then the id big-endian.
type mappingKey struct {
	Space byte
	ID    uint64
}

// The mapping table's key spaces.
const (
	spaceRecord byte = 1
	spaceFacts  byte = 2
)

// sorted returns a sorted copy of xs, nil when empty.
func sorted[T cmp.Ordered](xs []T) []T {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.Sort(out)
	return out
}

// byPos returns a copy of xs ordered by each element's position, nil when
// empty.
func byPos[T any](xs []T, pos func(*T) int) []T {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.SortStableFunc(out, func(a, b T) int { return cmp.Compare(pos(&a), pos(&b)) })
	return out
}

func nilIfEmpty[T any](xs []T) []T {
	if len(xs) == 0 {
		return nil
	}
	return xs
}
