// Package library is the app's snapshot MODEL of the Sonarr/Radarr anime
// library: one Item per series or movie (its external IDs, current release
// groups, per-season group attribution and a representative release
// fingerprint) and the Snapshot one walk produces.
//
// It is a pure leaf over internal/release, keyenc, and the stdlib.
package library

import (
	"strconv"
	"time"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/release"
)

// Arr names label an item's source instance.
const (
	ArrSonarr = "sonarr"
	ArrRadarr = "radarr"
)

// Item is one library entry (series or movie) in a snapshot. Fields are ordered
// for govet fieldalignment.
type Item struct {
	SeasonGroups map[int][]string `json:"season_groups,omitempty"`
	// SeasonRevisions is, per season and per normalized group, the NEWEST
	// revision that group's files in the season carry (release.NewestRevision,
	// so unknown when any of those files' revision is unknown). Keys mirror
	// SeasonGroups; a missing key reads as the unknown zero value.
	SeasonRevisions map[int]map[string]release.Revision `json:"season_revisions,omitempty"`
	// SeasonEpisodes maps a season to its episodes that have a file, by episode
	// number. It is nil when the walk could not read the series' episode list,
	// or the list holds a file it does not tie to an episode, which leaves
	// every size built on it unknown.
	SeasonEpisodes map[int]map[int]Episode `json:"season_episodes,omitzero"`
	// FileBytes maps each of the item's file ids to the size the arr reported.
	// A size of 0 or less is unknown: the arrs decode an absent size as 0.
	FileBytes map[int]int64 `json:"file_bytes,omitempty"`
	// Revisions is the same fold over all of the item's files per group; it is
	// the movie scope's source.
	Revisions map[string]release.Revision `json:"revisions,omitempty"`
	// Specials is, per Sonarr season-0 episode number, the file on it. It is
	// read only for a series holding a season-0 file, so nil means unknown,
	// never "no specials".
	Specials map[int]ListedEpisode `json:"specials,omitzero"`
	// Listed is, per positive season and episode number, every episode Sonarr
	// lists and the file on it. A season missing from it, or a nil Listed, is
	// unknown: the episode list was not read, or it holds a file it sent no
	// payload for.
	Listed map[int]map[int]ListedEpisode `json:"listed,omitzero"`
	// EpisodeTVDB is, per season and episode number in the series' order,
	// every episode Sonarr lists with its TVDB episode id, 0 when Sonarr has
	// none: order translation's input. Nil when the episode list was not read.
	EpisodeTVDB map[int]map[int]int `json:"episode_tvdb,omitzero"`
	// Order is the series' episode order when Sonarr numbers it in another
	// order than TheTVDB's aired one, and nil otherwise.
	Order *Order `json:"order,omitempty"`
	// Monitored are the arr's monitored switches, nil in an item stored before
	// they were read.
	Monitored *Monitored `json:"monitored,omitempty"`
	Arr       string     `json:"arr"`
	Title     string     `json:"title"`
	// ArrURL is the arr web-UI deep link with no configured-URL credential
	// (reverse-proxy Basic Auth, a query token): arrwalk builds it through
	// SafeLogURL (TestWalkStripsBaseURLCredentialsFromItemArrURL).
	ArrURL    string   `json:"arr_url,omitempty"`
	AltTitles []string `json:"alt_titles,omitempty"`
	// AniListIDs are the AniList entries Sonarr links the series to: empty
	// when it links none, nil on Sonarr 4, which cannot say.
	AniListIDs []int           `json:"anilist_ids,omitzero"`
	Groups     []string        `json:"groups,omitempty"`
	Current    release.Release `json:"current"`
	ArrID      int             `json:"arr_id"`
	TvdbID     int             `json:"tvdb_id,omitempty"`
	TmdbID     int             `json:"tmdb_id,omitempty"`
	Year       int             `json:"year,omitempty"`
	HasFile    bool            `json:"has_file"`
	// Failed marks an item whose file data this walk could not establish: a
	// series whose episode fetch failed, or a movie Radarr reports a file for
	// while sending no file payload.
	Failed bool `json:"failed,omitempty"`
	// SpecialsFileUnknown marks a series whose episode list names a season-0
	// file the walk could not tie to its file list, which SeasonGroups cannot
	// show when that file is the series' first special.
	SpecialsFileUnknown bool `json:"specials_file_unknown,omitempty"`
}

// Order is a Sonarr episode order: the server's type code and the order's
// name, "" when Sonarr lists no order of that type.
type Order struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
}

// Monitored is what an arr watches of a title: the title itself, and the
// seasons and episodes of a series switched on, ascending. Episodes is nil when
// the episode list was not read.
type Monitored struct {
	Episodes map[int][]int `json:"episodes,omitzero"`
	Seasons  []int         `json:"seasons,omitempty"`
	Title    bool          `json:"title"`
}

// ListedEpisode is one episode Sonarr lists for a series: whether a file sits
// on it, and that file's normalized group and revision. Absolute is its absolute number, 0
// when Sonarr gives none and in Item.Specials.
type ListedEpisode struct {
	Group    string           `json:"group,omitempty"`
	Revision release.Revision `json:"revision,omitzero"`
	Absolute int              `json:"absolute,omitempty"`
	HasFile  bool             `json:"has_file,omitempty"`
}

// Episode is one episode of a series that has a file: the file's id and the
// episode's absolute number, 0 when the arr gives none.
type Episode struct {
	File     int `json:"file"`
	Absolute int `json:"absolute,omitempty"`
}

// Key identifies the item by its arr source and arr ID ("arr:id") - the
// item's semantic identity across snapshots and packages.
func (it *Item) Key() string {
	// Assembled through keyenc rather than concatenated: `:` is keyenc's own
	// separator, and Join makes the split unforgeable by construction instead of
	// by the accident that the decimal ArrID sits last.
	return keyenc.Join(it.Arr, strconv.Itoa(it.ArrID))
}

// ReadWhole reports whether the walk that built it read all it reads of the
// item: its files, and a series' episode list too.
func (it *Item) ReadWhole() bool {
	return !it.Failed && (it.Arr != ArrSonarr || it.EpisodeTVDB != nil)
}

// Comparable reports whether the item's file state may be compared against a
// recommendation.
func (it *Item) Comparable() bool { return !it.Failed }

// SpecialsUnknown reports whether the series' season-0 files are not known:
// it holds a season-0 file whose episode is not known (the episode list read
// failed or tied no season-0 episode to it, or the snapshot predates the
// field), or SpecialsFileUnknown is set. Otherwise its season-0 files are
// known: Specials maps them, or it holds none.
func (it *Item) SpecialsUnknown() bool {
	return it.SpecialsFileUnknown || it.Specials == nil && len(it.SeasonGroups[0]) > 0
}

// AbsoluteEpisode is the season-relative number of the one episode whose absolute number is
// n, with a file or without. ok is false when none or several carry n, when the one that does
// sits outside season, and when season lists another episode n, since a file's number can then
// mean either.
func (it *Item) AbsoluteEpisode(season, n int) (episode int, ok bool) {
	carry := map[[2]int]bool{}
	note := func(s, e, absolute int) {
		if absolute == n {
			carry[[2]int{s, e}] = true
		}
	}
	for s, eps := range it.SeasonEpisodes {
		for e, ep := range eps {
			note(s, e, ep.Absolute)
		}
	}
	for s, eps := range it.Listed {
		for e, ep := range eps {
			note(s, e, ep.Absolute)
		}
	}
	_, own := it.Listed[season][n]
	for one := range carry {
		if len(carry) > 1 || one[0] != season || own && one[1] != n {
			return 0, false
		}
		return one[1], true
	}
	return 0, false
}

// Snapshot is one library walk.
type Snapshot struct {
	// ArrTags are each walked arr's tag labels, sorted; an arr whose tag
	// read failed is absent. A stored snapshot holds none.
	ArrTags map[string][]string `json:"-"`
	TakenAt time.Time           `json:"taken_at"`
	Items   []Item              `json:"items,omitempty"`
	// FetchFailures are the titles whose files could not be read in the walk
	// that took this snapshot, in walk order; a stored snapshot holds none.
	FetchFailures []FetchFailure `json:"-"`
	// Partial reports that the walk could not read part of the library, so
	// FetchFailures names a title.
	Partial bool `json:"partial,omitempty"`
}

// FetchFailure is one title whose files could not be read: its arr, its arr
// item id and why.
type FetchFailure struct {
	Err   error
	Arr   string
	ArrID int
}
