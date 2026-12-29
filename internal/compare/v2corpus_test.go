package compare

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"

	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

type v2Corpus struct {
	BaseSHA string   `json:"base_sha"`
	Seeds   string   `json:"seeds"`
	Cases   []v2Case `json:"cases"`
}

type v2Case struct {
	Config   v2Config    `json:"config"`
	Copies   []v2Copy    `json:"copies,omitempty"`
	Findings []v2Finding `json:"findings,omitempty"`
}

type v2Config struct {
	ExcludeTags      []string `json:"exclude_tags,omitempty"`
	ExcludeRemux     bool     `json:"exclude_remux,omitempty"`
	RequireDualAudio bool     `json:"require_dual_audio,omitempty"`
	AnimeBytes       bool     `json:"animebytes,omitempty"`
}

type v2Copy struct {
	Item            *v2Item     `json:"item"`
	Arr             string      `json:"arr,omitempty"`
	TheoreticalBest string      `json:"theoretical_best,omitempty"`
	Notes           string      `json:"notes,omitempty"`
	SeasonKind      string      `json:"season_kind,omitempty"`
	Torrents        []v2Torrent `json:"torrents,omitempty"`
	TmdbMovies      []int       `json:"tmdb_movies,omitempty"`
	SiblingSeasons  []int       `json:"sibling_seasons,omitempty"`
	Seasons         [][3]int    `json:"seasons,omitempty"`
	Specials        []int       `json:"specials"`
	Episodes        []int       `json:"episodes,omitempty"`
	AniListID       int         `json:"anilist_id,omitempty"`
	TvdbID          int         `json:"tvdb_id,omitempty"`
	SeasonTvdb      int         `json:"season_tvdb,omitempty"`
	Incomplete      bool        `json:"incomplete,omitempty"`
}

type v2Torrent struct {
	Group     string   `json:"group,omitempty"`
	Tracker   string   `json:"tracker,omitempty"`
	URL       string   `json:"url,omitempty"`
	InfoHash  string   `json:"info_hash,omitempty"`
	Files     []v2File `json:"files,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Best      bool     `json:"best,omitempty"`
	DualAudio bool     `json:"dual_audio,omitempty"`
}

type v2File struct {
	Name  string `json:"name,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
}

// v2Listed is one listed episode; Revision is a title ParseTitleRevision reads.
type v2Listed struct {
	Group    string `json:"group,omitempty"`
	Revision string `json:"revision,omitempty"`
	HasFile  bool   `json:"has_file,omitempty"`
}

type v2Episode struct {
	File     int `json:"file,omitempty"`
	Absolute int `json:"absolute,omitempty"`
}

type v2Item struct {
	SeasonGroups        map[int][]string          `json:"season_groups"`
	SeasonRevisions     map[int]map[string]string `json:"season_revisions"`
	SeasonEpisodes      map[int]map[int]v2Episode `json:"season_episodes"`
	FileBytes           map[int]int64             `json:"file_bytes"`
	Revisions           map[string]string         `json:"revisions"`
	Specials            map[int]v2Listed          `json:"specials"`
	Listed              map[int]map[int]v2Listed  `json:"listed"`
	Title               string                    `json:"title,omitempty"`
	AniListIDs          []int                     `json:"anilist_ids"`
	Groups              []string                  `json:"groups,omitempty"`
	ArrID               int                       `json:"arr_id,omitempty"`
	TvdbID              int                       `json:"tvdb_id,omitempty"`
	TmdbID              int                       `json:"tmdb_id,omitempty"`
	HasFile             bool                      `json:"has_file,omitempty"`
	Failed              bool                      `json:"failed,omitempty"`
	SpecialsFileUnknown bool                      `json:"specials_file_unknown,omitempty"`
}

// v2Link is the part of a v2 link v3 still keeps: its page URL. v2's tracker,
// AnimeBytes grade and headline mark fed only its alert lines.
type v2Link struct {
	URL string `json:"url,omitempty"`
}

// sourceURLSet reduces v2's recorded links to v3's form: distinct page URLs,
// sorted.
func sourceURLSet(links []v2Link) []v2Link {
	slices.SortFunc(links, func(a, b v2Link) int { return strings.Compare(a.URL, b.URL) })
	return slices.Compact(links)
}

type v2Finding struct {
	Status              string   `json:"status,omitempty"`
	Tier                string   `json:"tier,omitempty"`
	Arr                 string   `json:"arr,omitempty"`
	Scope               string   `json:"scope,omitempty"`
	Kind                string   `json:"kind,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	Title               string   `json:"title,omitempty"`
	CurrentGroup        string   `json:"current_group,omitempty"`
	RecommendedGroup    string   `json:"recommended_group,omitempty"`
	Tracker             string   `json:"tracker,omitempty"`
	Resolution          string   `json:"resolution,omitempty"`
	Codec               string   `json:"codec,omitempty"`
	ReleaseURL          string   `json:"release_url,omitempty"`
	InfoHash            string   `json:"info_hash,omitempty"`
	RecommendedRevision string   `json:"recommended_revision,omitempty"`
	CurrentGroups       []string `json:"current_groups,omitempty"`
	RecommendedGroups   []string `json:"recommended_groups,omitempty"`
	AltGroups           []string `json:"alt_groups,omitempty"`
	Episodes            []int    `json:"episodes,omitempty"`
	Links               []v2Link `json:"links,omitempty"`
	AniListID           int      `json:"anilist_id,omitempty"`
	Season              int      `json:"season,omitempty"`
	ReleaseBytes        int64    `json:"release_bytes,omitempty"`
	CurrentBytes        int64    `json:"current_bytes,omitempty"`
	DualAudio           bool     `json:"dual_audio,omitempty"`
	Approx              bool     `json:"approx,omitempty"`
}

func (c *v2Config) comparer() *Comparer {
	surfaces := make(map[string][]tagfilter.Surface, len(c.ExcludeTags))
	for _, tag := range c.ExcludeTags {
		surfaces[tag] = []tagfilter.Surface{tagfilter.SurfaceFindings}
	}
	return New(Config{
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		TagFilter:  tagfilter.New(surfaces),
		Filter:     filter.Options{ExcludeRemux: c.ExcludeRemux, RequireDualAudio: c.RequireDualAudio},
		AnimeBytes: c.AnimeBytes,
	})
}

func revisionsOf(m map[string]string) map[string]release.Revision {
	if m == nil {
		return nil
	}
	out := make(map[string]release.Revision, len(m))
	for g, r := range m {
		out[g] = release.ParseTitleRevision(r, false)
	}
	return out
}

func listedOf(l v2Listed) library.ListedEpisode {
	return library.ListedEpisode{Group: l.Group, Revision: release.ParseTitleRevision(l.Revision, false), HasFile: l.HasFile}
}

func (it *v2Item) item(arr string) *library.Item {
	out := &library.Item{
		Arr: arr, Title: it.Title, ArrID: it.ArrID, TvdbID: it.TvdbID, TmdbID: it.TmdbID,
		HasFile: it.HasFile, Failed: it.Failed, SpecialsFileUnknown: it.SpecialsFileUnknown,
		AniListIDs: it.AniListIDs, Groups: it.Groups, SeasonGroups: it.SeasonGroups,
		FileBytes: it.FileBytes, Revisions: revisionsOf(it.Revisions),
	}
	if it.SeasonRevisions != nil {
		out.SeasonRevisions = make(map[int]map[string]release.Revision, len(it.SeasonRevisions))
		for s, m := range it.SeasonRevisions {
			out.SeasonRevisions[s] = revisionsOf(m)
		}
	}
	if it.SeasonEpisodes != nil {
		out.SeasonEpisodes = make(map[int]map[int]library.Episode, len(it.SeasonEpisodes))
		for s, eps := range it.SeasonEpisodes {
			out.SeasonEpisodes[s] = make(map[int]library.Episode, len(eps))
			for e, ep := range eps {
				out.SeasonEpisodes[s][e] = library.Episode{File: ep.File, Absolute: ep.Absolute}
			}
		}
	}
	if it.Specials != nil {
		out.Specials = make(map[int]library.ListedEpisode, len(it.Specials))
		for e, l := range it.Specials {
			out.Specials[e] = listedOf(l)
		}
	}
	if it.Listed != nil {
		out.Listed = make(map[int]map[int]library.ListedEpisode, len(it.Listed))
		for s, eps := range it.Listed {
			out.Listed[s] = make(map[int]library.ListedEpisode, len(eps))
			for e, l := range eps {
				out.Listed[s][e] = listedOf(l)
			}
		}
	}
	return out
}

func (c *v2Copy) match() match.Match {
	entry := seadex.Entry{AniListID: c.AniListID, Incomplete: c.Incomplete, TheoreticalBest: c.TheoreticalBest, Notes: c.Notes}
	for _, t := range c.Torrents {
		st := seadex.Torrent{ReleaseGroup: t.Group, Tracker: t.Tracker, URL: t.URL, InfoHash: t.InfoHash, Tags: t.Tags, IsBest: t.Best, DualAudio: t.DualAudio}
		for _, f := range t.Files {
			st.Files = append(st.Files, seadex.File{Name: f.Name, Length: f.Bytes})
		}
		entry.Torrents = append(entry.Torrents, st)
	}
	m := match.Match{
		Arr: c.Arr, Source: match.SourceID, Entry: entry,
		Record: mapping.Record{
			AniListID: c.AniListID, TvdbID: c.TvdbID, SeasonTvdb: c.SeasonTvdb,
			SeasonKind: mapping.SeasonKind(c.SeasonKind), TmdbMovies: c.TmdbMovies,
		},
		SiblingSeasons: c.SiblingSeasons, Specials: c.Specials, Episodes: c.Episodes,
	}
	for _, r := range c.Seasons {
		m.Seasons = append(m.Seasons, mapping.SeasonRange{Season: r[0], First: r[1], Last: r[2]})
	}
	if c.Item != nil {
		m.Item = c.Item.item(c.Arr)
	}
	return m
}

func (c *v2Case) matches() []match.Match {
	out := make([]match.Match, 0, len(c.Copies))
	for i := range c.Copies {
		out = append(out, c.Copies[i].match())
	}
	return out
}

func recordFinding(f *Finding) v2Finding {
	out := v2Finding{
		Status: string(f.Status), Tier: string(f.Tier), Arr: f.Arr, Scope: f.Scope, Kind: f.Kind, Reason: f.Reason,
		Title: f.Title, CurrentGroup: f.CurrentGroup, RecommendedGroup: f.RecommendedGroup, Tracker: f.Tracker,
		Resolution: f.Resolution, Codec: f.Codec, ReleaseURL: f.ReleaseURL, InfoHash: f.InfoHash,
		RecommendedRevision: fmt.Sprint(f.HeadlineRevision),
		CurrentGroups:       slices.Clone(f.CurrentGroups), RecommendedGroups: slices.Clone(f.RecommendedGroups),
		AltGroups: slices.Clone(f.AltGroups), Episodes: slices.Clone(f.Episodes),
		AniListID: f.AniListID, Season: f.Season, ReleaseBytes: f.ReleaseBytes, CurrentBytes: f.CurrentBytes,
		DualAudio: f.DualAudio, Approx: f.Approx,
	}
	for _, u := range f.Links {
		out.Links = append(out.Links, v2Link{URL: u})
	}
	return out
}
