package wire

import (
	"reflect"
	"time"
)

// Entry is GET /api/entries/{al_id}'s answer: one AniList entry with its
// copies (hidden ones included), dismissals, SeaDex record, mapping record,
// arr items, override, each copy's grabs and the
// address of animap's form for a wrong or missing match. OverrideTag is the If-Match a save or
// removal of the entry's override sends, at version 0 while it has none.
type Entry struct {
	SeaDex      *SeaDexRecord `json:"seadex,omitempty"`
	Mapping     *Mapping      `json:"mapping,omitempty"`
	Override    *Override     `json:"override,omitempty"`
	OverrideTag string        `json:"override_tag"`
	Copies      []Copy        `json:"copies"`
	Dismissals  []Dismissal   `json:"dismissals"`
	Items       []ArrItem     `json:"items"`
	Grabs       []CopyGrabs   `json:"grabs"`
	ReportURL   string        `json:"report_url"`
	Envelope
	ALID ALID `json:"al_id"`
}

// Copy is one (AniList id, arr) copy as the store judged it. ID is
// "<al_id>:<arr>", the key the library collection is held by. A hidden copy
// carries HiddenReason and no judgement; a judged or kept copy carries its
// Verdict and Action. KeptFrom is set on a kept copy, StaleInputs when the
// judgement read a stored SeaDex catalogue older than the pass. Grab is the
// copy's current grab. Upgrade is the release its finding recommends, absent with no
// finding or one that names none. BySize says that the exact sizes of the files told which
// release the copy holds, so its group can be the one SeaDex recommends.
// Monitored says that the arr monitors the title and something of what the copy
// covers, absent when that was not read. HiddenAnimeBytes counts the best releases
// left out of SeaDex because AnimeBytes is off. SeriesAniListIDs are the entries Sonarr
// links the series to, on a copy withheld because this one is not among them.
type Copy struct {
	StateSince       time.Time       `json:"state_since"`
	KeptFrom         *time.Time      `json:"kept_from,omitempty"`
	StaleInputs      *time.Time      `json:"stale_inputs,omitempty"`
	Grab             *GrabRecord     `json:"grab,omitempty"`
	Upgrade          *CopyUpgrade    `json:"upgrade,omitempty"`
	Monitored        *bool           `json:"monitored,omitempty"`
	Withheld         string          `json:"withheld,omitzero"`
	OrderName        string          `json:"order_name,omitzero"`
	Title            string          `json:"title"`
	Shape            CopyShape       `json:"shape"`
	LastChange       LastChange      `json:"last_change"`
	HiddenReason     HiddenReason    `json:"hidden_reason,omitzero"`
	KeptReason       string          `json:"kept_reason,omitzero"`
	Verdict          Verdict         `json:"verdict,omitzero"`
	Action           Action          `json:"action,omitzero"`
	ActionReason     string          `json:"action_reason,omitzero"`
	Tier             string          `json:"tier,omitzero"`
	Filter           string          `json:"filter,omitzero"`
	ID               string          `json:"id"`
	PlaceCause       PlaceCause      `json:"place_cause,omitzero"`
	Numbering        Numbering       `json:"numbering,omitzero"`
	Arr              Arr             `json:"arr"`
	MatchedBy        MatchedBy       `json:"matched_by,omitzero"`
	ReleaseKey       string          `json:"release_key,omitzero"`
	Holds            Holds           `json:"holds"`
	AltTitles        []string        `json:"alt_titles"`
	SeaDex           []SeaDexRelease `json:"seadex"`
	Releases         []CopyRelease   `json:"releases"`
	SeriesAniListIDs []SafeInt       `json:"series_anilist_ids,omitempty"`
	Scope            CopyScope       `json:"scope"`
	StateSeq         StoreSeq        `json:"state_seq"`
	ALID             ALID            `json:"al_id"`
	Version          RowVersion      `json:"version"`
	Item             SafeInt         `json:"item"`
	Year             SafeInt         `json:"year,omitzero"`
	HiddenAnimeBytes Count           `json:"hidden_animebytes,omitzero"`
	Baseline         bool            `json:"baseline"`
	BySize           bool            `json:"by_size"`
	Approx           bool            `json:"approx"`
}

// CopyUpgrade is a release a finding recommends. Bytes is the size of its whole
// download, which can be several torrents, and CurrentBytes the size of the files
// that download replaces, each absent when it is unknown. Revision is set when the
// copy holds an older one of the same group. Kind is remux or encode, absent when
// the names do not tell.
type CopyUpgrade struct {
	Group        string   `json:"group"`
	Tracker      string   `json:"tracker"`
	URL          string   `json:"url,omitzero"`
	Revision     string   `json:"revision,omitzero"`
	Kind         string   `json:"kind,omitzero"`
	Resolution   string   `json:"resolution,omitzero"`
	Bytes        ByteSize `json:"bytes,omitzero"`
	CurrentBytes ByteSize `json:"current_bytes,omitzero"`
	DualAudio    bool     `json:"dual_audio"`
}

// CopyScope is the part of the series a copy was judged for: a season with
// its number, or a set of episodes, Missing those of them without a file. Placed of
// Of episodes were placed when the copy could not be placed whole.
type CopyScope struct {
	Kind     Scope        `json:"kind,omitzero"`
	Episodes []EpisodeRef `json:"episodes,omitempty"`
	Missing  []EpisodeRef `json:"missing,omitempty"`
	Season   SafeInt      `json:"season,omitzero"`
	Of       Count        `json:"of,omitzero"`
	Placed   Count        `json:"placed,omitzero"`
}

// EpisodeRef is one Sonarr (season, episode) pair.
type EpisodeRef struct {
	Season  SafeInt `json:"season"`
	Episode SafeInt `json:"episode"`
}

// Holds is what a copy holds in its scope. A size or count is absent when it
// is unknown. NewestRevision is the newest SeaDex lists of a best group the copy holds
// at the older Revision, absent on any other copy.
type Holds struct {
	Bytes          *ByteSize `json:"bytes,omitempty"`
	Episodes       *Count    `json:"episodes,omitempty"`
	Specials       *Count    `json:"specials,omitempty"`
	Revision       string    `json:"revision,omitzero"`
	NewestRevision string    `json:"newest_revision,omitzero"`
	Groups         []string  `json:"groups"`
}

// SeaDexRelease is one best or alt SeaDex lists for the copy's entry, in
// SeaDex's order. URL is its tracker link, absent when the link failed the
// display rule. Notes are in the enum's order, absent when there is none.
type SeaDexRelease struct {
	Group        string        `json:"group"`
	Tracker      string        `json:"tracker"`
	URL          string        `json:"url,omitzero"`
	Notes        []ReleaseNote `json:"notes,omitempty"`
	Bytes        ByteSize      `json:"bytes,omitzero"`
	CurrentBytes ByteSize      `json:"current_bytes,omitzero"`
	Best         bool          `json:"best"`
}

// CopyRelease is one release the copy's judgement offers, as the feed
// renders it for the copy's arr: offered with its title and category, or
// withheld with the gate's code.
type CopyRelease struct {
	ReleaseKey string  `json:"release_key"`
	Title      string  `json:"title,omitzero"`
	Withheld   string  `json:"withheld,omitzero"`
	Category   SafeInt `json:"category,omitzero"`
}

// Dismissal is one dismissed finding: the copy it hides, the release_key and
// action it was made against, and its groups.
type Dismissal struct {
	At         time.Time `json:"at"`
	ID         string    `json:"id"`
	Arr        Arr       `json:"arr"`
	ReleaseKey string    `json:"release_key"`
	Action     Action    `json:"action,omitzero"`
	Groups     []string  `json:"groups"`
	ALID       ALID      `json:"al_id"`
}

// GrabRecord is one grab as its arr's history and queue show it. At is when it
// got into State, absent for a download older than a week that only the queue
// was asked for. Progress is the downloaded percentage. Message and StepMessage
// are the arr's words: how the download ended, and what its queue says now.
type GrabRecord struct {
	At          *time.Time `json:"at,omitempty"`
	GrabbedAt   *time.Time `json:"grabbed_at,omitempty"`
	Progress    *SafeInt   `json:"progress,omitempty"`
	ID          string     `json:"id"`
	Arr         Arr        `json:"arr"`
	Source      GrabSource `json:"source"`
	State       GrabState  `json:"state"`
	Title       string     `json:"title"`
	Indexer     string     `json:"indexer,omitzero"`
	Tier        string     `json:"tier,omitzero"`
	Message     string     `json:"message,omitzero"`
	StepMessage []string   `json:"step_message,omitempty"`
	ALID        ALID       `json:"al_id,omitzero"`
	Item        SafeInt    `json:"item,omitzero"`
	InProgress  bool       `json:"in_progress"`
}

// CopyGrabs is one copy's grabs of the last week, newest first.
type CopyGrabs struct {
	Arr     Arr          `json:"arr"`
	Records []GrabRecord `json:"records"`
}

// EntryGrabs is GET /api/entries/{al_id}/grabs's answer: the whole history of
// grabs of each of the entry's copies that has one.
type EntryGrabs struct {
	Grabs []CopyHistory `json:"grabs"`
	Envelope
	ALID ALID `json:"al_id"`
}

// CopyHistory is one copy's grabs, newest first: every one its arr's history
// knows. HistoryUnavailable says that the arr did not answer, so the records are
// the last week's as the app last read them.
type CopyHistory struct {
	Arr                Arr          `json:"arr"`
	Records            []GrabRecord `json:"records"`
	HistoryUnavailable bool         `json:"history_unavailable"`
}

// SeaDexRecord is SeaDex's own record of an entry: its notes, its
// theoretical best when set, and its page.
type SeaDexRecord struct {
	Notes           string `json:"notes"`
	TheoreticalBest string `json:"theoretical_best,omitzero"`
	URL             string `json:"url"`
	Incomplete      bool   `json:"incomplete"`
}

// Mapping is an entry's mapping record: where it routes in each arr.
type Mapping struct {
	SeasonKind string    `json:"season_kind,omitzero"`
	TmdbMovies []SafeInt `json:"tmdb_movies,omitempty"`
	TvdbID     SafeInt   `json:"tvdb_id,omitzero"`
	AniDBID    SafeInt   `json:"anidb_id,omitzero"`
	SeasonTvdb SafeInt   `json:"season_tvdb,omitzero"`
}

// Override is the owner's mapping override of an entry, with its version and
// saved-at time.
type Override struct {
	SavedAt time.Time  `json:"saved_at"`
	Mapping Mapping    `json:"mapping"`
	Version RowVersion `json:"version"`
}

// ArrItem is one arr item an entry's copies are of, as the last walk read
// it. URL is the arr's own page for it, absent when it failed the display
// rule.
type ArrItem struct {
	Arr       Arr      `json:"arr"`
	Title     string   `json:"title"`
	URL       string   `json:"url,omitzero"`
	AltTitles []string `json:"alt_titles"`
	Groups    []string `json:"groups"`
	ID        SafeInt  `json:"id"`
	TvdbID    SafeInt  `json:"tvdb_id,omitzero"`
	TmdbID    SafeInt  `json:"tmdb_id,omitzero"`
	Year      SafeInt  `json:"year,omitzero"`
	HasFile   bool     `json:"has_file"`
}

// EntryChecked is POST /api/entries/{al_id}/verify's answer: one answer per
// copy of the entry that names an arr item.
type EntryChecked struct {
	Copies []CopyChecked `json:"copies"`
}

// CopyChecked is one copy's entry open check answer, a union on Answer.
// Item is what the arr returned for an updated copy; Failure is set on every
// error answer.
type CopyChecked struct {
	Item    *ArrItem    `json:"item,omitempty"`
	Failure *ArrFailure `json:"failure,omitempty"`
	Answer  OpenCheck   `json:"answer"`
	Arr     Arr         `json:"arr"`
}

// The members each CopyChecked answer carries besides its answer, the
// required ones bare.
type (
	checkSameCase struct {
		Arr Arr `json:"arr"`
	}
	checkUpdatedCase struct {
		Item *ArrItem `json:"item,omitempty"`
		Arr  Arr      `json:"arr"`
	}
	checkGoneCase struct {
		Arr Arr `json:"arr"`
	}
	checkErrorCase struct {
		Arr     Arr        `json:"arr"`
		Failure ArrFailure `json:"failure"`
	}
)

// Cases names each CopyChecked answer's members, keyed by answer.
func (CopyChecked) Cases() (tag string, cases map[string]reflect.Type) {
	return "answer", map[string]reflect.Type{
		string(CheckSame):    reflect.TypeFor[checkSameCase](),
		string(CheckUpdated): reflect.TypeFor[checkUpdatedCase](),
		string(CheckGone):    reflect.TypeFor[checkGoneCase](),
		string(CheckError):   reflect.TypeFor[checkErrorCase](),
	}
}
