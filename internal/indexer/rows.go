package indexer

import (
	"cmp"
	"slices"

	"github.com/cplieger/seadex-scout/internal/store"
)

// itemRow is one served feed item (feed.items), keyed by its journal key. The
// download URL is never stored: the serving snapshot derives it. Pos is the
// item's place in its scope's served order, which ties on FirstSeen do not
// decide.
type itemRow struct {
	Title                string        `json:"title,omitempty"`
	GUID                 string        `json:"guid,omitempty"`
	InfoURL              string        `json:"info_url,omitempty"`
	InfoHash             string        `json:"info_hash,omitempty"`
	DownloadVolumeFactor string        `json:"dvf,omitempty"`
	SonarrTitle          string        `json:"sonarr_title,omitempty"`
	SonarrGUID           string        `json:"sonarr_guid,omitempty"`
	SonarrWithheld       Withheld      `json:"sonarr_withheld,omitempty"`
	Categories           []categoryRow `json:"categories,omitempty"`
	FirstSeen            store.Millis  `json:"first_seen"`
	PubDate              store.Millis  `json:"pub_date"`
	Size                 int64         `json:"size,omitempty"`
	Seeders              int           `json:"seeders,omitempty"`
	Leechers             int           `json:"leechers,omitempty"`
	Pos                  int           `json:"pos"`
	TvdbID               int           `json:"tvdb_id,omitempty"`
	AniListID            int           `json:"anilist_id,omitempty"`
	NonFilm              bool          `json:"non_film,omitempty"`
}

// categoryRow keeps a category's place, because the served attribute order is
// the holders' order.
type categoryRow struct {
	Pos int `json:"pos"`
	ID  int `json:"id"`
}

func (r *itemRow) Canonicalize() {
	r.Categories = byPos(r.Categories, func(c *categoryRow) int { return c.Pos })
}

// ownersRow is one AniList entry's curation contribution (feed.owners), keyed
// by the entry's id, so a pass replaces an entry with one Put.
type ownersRow struct {
	Releases []ownedReleaseRow `json:"releases,omitempty"`
}

type ownedReleaseRow struct {
	Key         string `json:"key,omitempty"`
	Hash        string `json:"hash,omitempty"`
	SonarrTitle string `json:"sonarr_title,omitempty"`
	TwinSeries  string `json:"twin_series,omitempty"`
	URL         string `json:"url,omitempty"`
	Pos         int    `json:"pos"`
	Size        int64  `json:"size,omitempty"`
	TwinFirst   int    `json:"twin_first,omitempty"`
	TwinLast    int    `json:"twin_last,omitempty"`
	TvdbID      int    `json:"tvdb_id,omitempty"`
	IsBest      bool   `json:"best,omitempty"`
	NonFilm     bool   `json:"non_film,omitempty"`
}

func (r *ownersRow) Canonicalize() {
	r.Releases = byPos(r.Releases, func(o *ownedReleaseRow) int { return o.Pos })
}

// titleRow is one harvested title (feed.titles), keyed by journal key.
type titleRow struct {
	Title string `json:"title"`
}

func (*titleRow) Canonicalize() {}

// harvestRow is the title harvest's rotation cursor (feed.harvest).
type harvestRow struct {
	Cursor string `json:"cursor,omitempty"`
}

func (*harvestRow) Canonicalize() {}

// generationRow is one built snapshot (feed.generations), keyed by its
// generation. Nyaa and AB count the items each tracker's feed serves at At,
// the count Publication.Counts reports.
type generationRow struct {
	At           store.Millis `json:"at"`
	Nyaa         int          `json:"nyaa"`
	AB           int          `json:"ab"`
	ABNoPasskey  int          `json:"ab_no_passkey,omitempty"`
	Forfeited    int          `json:"forfeited,omitempty"`
	Unresolvable int          `json:"unresolvable,omitempty"`
}

func (*generationRow) Canonicalize() {}

// offerRow is one release's offering to one arr (feed.offers), keyed by
// offerKey: Withheld names the gate that kept it from that arr, else Title
// and Category are what the feed offers it as.
type offerRow struct {
	Title    string   `json:"title,omitempty"`
	Withheld Withheld `json:"withheld,omitempty"`
	Category int      `json:"category,omitempty"`
}

func (*offerRow) Canonicalize() {}

// ledgerRow is one announced release identity (ledger.feed).
type ledgerRow struct {
	Tracker     string       `json:"tracker,omitempty"`
	PublishedAt store.Millis `json:"published_at"`
	Forfeited   bool         `json:"forfeited,omitempty"`
}

func (*ledgerRow) Canonicalize() {}

// byPos returns a copy of xs ordered by each element's position, nil when
// empty; Canonicalize must not reorder the caller's slice.
func byPos[T any](xs []T, pos func(*T) int) []T {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.SortStableFunc(out, func(a, b T) int { return cmp.Compare(pos(&a), pos(&b)) })
	return out
}
