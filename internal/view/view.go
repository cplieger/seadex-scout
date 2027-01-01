// Package view owns the store's copies: one row per (AniList id, arr) copy
// with its state against SeaDex, and what they were last judged from. Put and
// Delete are the only writers of a copy row and the only code that sets its
// state fields. A copy row names the feed item key of each release it lists,
// and every read renders a release's offering from the feed's offers.
package view

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Shape is which of the three copy-row shapes a row holds.
type Shape string

// The copy-row shapes.
const (
	ShapeJudged Shape = "judged"
	ShapeHidden Shape = "hidden"
	ShapeKept   Shape = "kept"
)

// LastChange is the kind of change that began a copy's current state.
type LastChange string

// The kinds of change.
const (
	ChangeAdded    LastChange = "added"
	ChangeFound    LastChange = "found"
	ChangeResolved LastChange = "resolved"
	ChangeCleared  LastChange = "cleared"
	ChangeVerdict  LastChange = "verdict"
	ChangeHidden   LastChange = "hidden"
	ChangeKept     LastChange = "kept"
)

// Key names one copy.
type Key struct {
	Arr       string `json:"arr"`
	AniListID int    `json:"al_id"`
}

// Episode is one Sonarr (season, episode) pair.
type Episode struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

// EpisodeLabel is n episodes as S01E01-E13, S02E01: a run for each stretch of one season.
func EpisodeLabel(n int, at func(i int) Episode) string {
	var runs []string
	for i := 0; i < n; {
		first, last := at(i), at(i)
		for i++; i < n && at(i) == (Episode{Season: first.Season, Episode: last.Episode + 1}); i++ {
			last = at(i)
		}
		run := fmt.Sprintf("S%02dE%02d", first.Season, first.Episode)
		if last != first {
			run += fmt.Sprintf("-E%02d", last.Episode)
		}
		runs = append(runs, run)
	}
	return strings.Join(runs, ", ")
}

// Scope is the scope a judgement used: a season with its number, or a set
// of episodes, Missing those without a file. Of and Placed say "Placed of Of episodes"
// when unplaced.
type Scope struct {
	Kind     string    `json:"kind,omitempty"`
	Episodes []Episode `json:"episodes,omitempty"`
	Missing  []Episode `json:"missing,omitempty"`
	Season   int       `json:"season,omitempty"`
	Of       int       `json:"of,omitempty"`
	Placed   int       `json:"placed,omitempty"`
}

// Holds is what the copy holds in the scope it was judged for. Each size or
// count is read only when its Known flag is set: unset is unknown, or not
// part of that scope. NewestRevision is set when SeaDex lists a newer one of a group held.
type Holds struct {
	Revision       string   `json:"revision,omitempty"`
	NewestRevision string   `json:"newest_revision,omitempty"`
	Groups         []string `json:"groups,omitempty"`
	Bytes          int64    `json:"bytes,omitempty"`
	Episodes       int      `json:"episodes,omitempty"`
	Specials       int      `json:"specials,omitempty"`
	BytesKnown     bool     `json:"bytes_known,omitempty"`
	EpisodesKnown  bool     `json:"episodes_known,omitempty"`
	SpecialsKnown  bool     `json:"specials_known,omitempty"`
}

// Offer is one best or alt SeaDex lists for the copy's entry. Release is its identity, in
// FeedRelease's form, and URL its tracker link when the link passed the display rule. Pos keeps SeaDex's
// order.
type Offer struct {
	Notes        []wire.ReleaseNote `json:"notes,omitempty"`
	Release      string             `json:"release,omitempty"`
	Group        string             `json:"group,omitempty"`
	Tracker      string             `json:"tracker,omitempty"`
	URL          string             `json:"url,omitempty"`
	Bytes        int64              `json:"bytes,omitempty"`
	CurrentBytes int64              `json:"current_bytes,omitempty"`
	Pos          int                `json:"pos"`
	Best         bool               `json:"best,omitempty"`
}

// FeedOffering is one release's place in the feed as a read renders it:
// offered with its category and title, or withheld with the code of the gate
// that refused it. Item is the release's feed item key, empty for a release
// the feed can journal no row for.
type FeedOffering struct {
	Release  string
	Title    string
	Withheld string
	Item     string
	Category int
}

// FeedRelease is one release a judged copy's entry lists, as the judgement
// records it. Item is its feed item key, empty for a release the feed can
// journal no row for, and a read renders what the feed offers the copy's app
// under that key, else none.
// Best marks a release SeaDex recommends.
type FeedRelease struct {
	Release string `json:"release"`
	Item    string `json:"item,omitempty"`
	Best    bool   `json:"best,omitempty"`
}

// Headline is the one torrent a copy's finding recommends, or SeaDex for a copy its
// series' order leaves unplaced, as its judgement chose it, and every label describing the recommended release reads it:
// Release is its release identity, in Releases' form; URL its URL as SeaDex
// lists it, which tells apart two torrents of one info hash; Link its
// published link on Tracker; Group its group; Revision its own revision, set
// for a same-group revision gap only. Bytes is the size of the whole download it
// stands for, which can be several torrents, and CurrentBytes that of the files
// that download replaces, each 0 where it is unknown.
type Headline struct {
	Release      string `json:"release,omitempty"`
	URL          string `json:"url,omitempty"`
	Link         string `json:"link,omitempty"`
	Tracker      string `json:"tracker,omitempty"`
	Group        string `json:"group,omitempty"`
	Revision     string `json:"revision,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
	Bytes        int64  `json:"bytes,omitempty"`
	CurrentBytes int64  `json:"current_bytes,omitempty"`
	DualAudio    bool   `json:"dual_audio,omitempty"`
}

// Judged is the body of a judged copy, and the body a kept copy keeps.
type Judged struct {
	// Monitored says whether the arr watches the title and something of what
	// the copy covers, nil when that was not read. No judgement reads it.
	Monitored    *bool    `json:"monitored,omitempty"`
	Verdict      string   `json:"verdict"`
	Qualifier    string   `json:"qualifier,omitempty"`
	Withheld     string   `json:"withheld,omitempty"`
	PlaceCause   string   `json:"place_cause,omitempty"`
	OrderType    string   `json:"order_type,omitempty"`
	OrderName    string   `json:"order_name,omitempty"`
	Numbering    string   `json:"numbering,omitempty"`
	ReleaseKey   string   `json:"release_key,omitempty"`
	Action       string   `json:"action"`
	Tier         string   `json:"tier,omitempty"`
	ActionReason string   `json:"action_reason,omitempty"`
	Filter       string   `json:"filter,omitempty"`
	Finding      string   `json:"finding,omitempty"`
	MatchedBy    string   `json:"matched_by,omitempty"`
	Headline     Headline `json:"headline,omitzero"`
	// Unplaced is each release SeaDex recommends and the filters keep, in headline
	// order, for a copy its series' order leaves unplaced. Put chooses the Headline
	// of such a copy from it, one that is new before one that is not.
	Unplaced []Headline    `json:"unplaced,omitempty"`
	Aired    []Episode     `json:"aired,omitempty"`
	Offers   []Offer       `json:"offers,omitempty"`
	Releases []FeedRelease `json:"releases,omitempty"`
	// Feed is what a read renders from Releases; Put ignores it.
	Feed  []FeedOffering `json:"-"`
	Scope Scope          `json:"scope,omitzero"`
	Holds Holds          `json:"holds,omitzero"`
	// HiddenAnimeBytes counts the bests left out of Offers while AnimeBytes is off.
	HiddenAnimeBytes int `json:"hidden_animebytes,omitempty"`
	// SeriesAniListIDs are Sonarr's ids for the series of a copy they exclude.
	SeriesAniListIDs []int        `json:"series_anilist_ids,omitempty"`
	StaleInputs      store.Millis `json:"stale_inputs,omitempty"`
	// BySize marks a verdict the exact file sizes gave, not the groups' names.
	BySize bool `json:"by_size,omitempty"`
	// Approx marks a verdict over more than one season or group, or over specials nobody
	// can tie to the entry.
	Approx bool `json:"approx,omitempty"`
}

// Copy is one copy as the view holds it. Put sets StateSince, StateSeq,
// LastChange, Baseline, Known and Version and ignores the caller's values.
type Copy struct {
	StateSince   time.Time
	KeptFrom     time.Time
	Shape        Shape
	LastChange   LastChange
	Title        string
	HiddenReason string
	KeptReason   string
	Judged       Judged
	StateSeq     uint64
	Version      uint64
	Item         int
	Year         int
	Baseline     bool
	// Known reports an unplaced copy whose state began with nothing SeaDex had not
	// recommended before.
	Known bool
}

// ReleaseKey is the copy's release_key: a hidden copy has none.
func (c *Copy) ReleaseKey() string { return releaseKeyOf(c.Shape, &c.Judged) }

// PutOptions is the writer's context: Now is its transaction's time, and
// Baseline marks a publish into an empty view.
type PutOptions struct {
	Now      time.Time
	Baseline bool
}

// Change is what Put or Delete did to one copy.
type Change struct {
	Wrote        bool
	StateChanged bool
}

// Meta is the view_meta row: the judgement build, the tag of the filters and the
// version of the overrides set the last publish read.
type Meta struct {
	Filters   string
	Build     string
	Overrides uint64
}

func validKey(k Key) error {
	if k.AniListID < 1 {
		return fmt.Errorf("view: copy key has AniList id %d, not a positive id", k.AniListID)
	}
	if k.Arr == "" || len(k.Arr) > 255 {
		return fmt.Errorf("view: copy key has an arr of %d bytes, not 1 to 255", len(k.Arr))
	}
	return nil
}

// stateLine queues the line for a copy whose state began. A baseline
// publish logs one count line instead, so a first start's added copies do
// not each log.
func stateLine(tx *store.Tx, k Key, r *copyRow) {
	level := slog.LevelInfo
	switch r.LastChange {
	case ChangeAdded, ChangeHidden, ChangeKept:
		level = slog.LevelDebug
	case ChangeFound, ChangeResolved, ChangeCleared, ChangeVerdict:
	}
	j := &r.Judged
	args := []any{"change", string(r.LastChange), "al_id", k.AniListID, "arr", logattr.Text(k.Arr)}
	if j.Scope.Season != 0 {
		args = append(args, "season", j.Scope.Season)
	}
	args = append(args, "title", logattr.Text(r.Title), "action", j.Action,
		"recommended_group", logattr.Text(j.RecommendedGroup()), "held_groups", logattr.Texts(slices.Sorted(slices.Values(j.Holds.Groups))))
	if j.BySize {
		args = append(args, "by_size", true)
	}
	tx.Log().Log(context.Background(), level, "library.copy.changed", args...)
}

// stamp sets row's state fields: begun now when its state differs from
// old's, else old's. It reports whether the state began.
func stamp(tx *store.Tx, row, old *copyRow, found bool, o PutOptions) (bool, error) {
	row.Known = headUnplaced(row, old, found)
	if found && stateOf(old) == stateOf(row) {
		row.StateSince, row.StateSeq, row.Baseline, row.LastChange = old.StateSince, old.StateSeq, old.Baseline, old.LastChange
		return false, nil
	}
	seq, err := tx.Seq()
	if err != nil {
		return false, err
	}
	row.StateSince, row.StateSeq, row.Baseline = store.MillisOrZero(o.Now), seq, o.Baseline
	row.LastChange = lastChange(old, found, row)
	return true, nil
}

// state is what decides state_since.
type state struct {
	shape      Shape
	verdict    string
	qualifier  string
	placeCause string
	action     string
	tier       string
	finding    string
	unplaced   string
}

func stateOf(r *copyRow) state {
	j := &r.Judged
	s := state{
		shape: r.Shape, verdict: j.Verdict, qualifier: j.Qualifier, placeCause: j.PlaceCause,
		action: j.Action, tier: j.Tier, finding: j.Finding,
	}
	ids := make([]string, len(j.Unplaced))
	for i := range j.Unplaced {
		ids[i] = j.Unplaced[i].Release
	}
	slices.Sort(ids)
	s.unplaced = keyenc.Join(slices.Compact(ids)...)
	return s
}

// headUnplaced gives row, a copy its series' order leaves unplaced, its Headline, and
// reports whether nothing in Unplaced is new: another order for the series or another
// filter begins a state too. The same Unplaced keeps what was decided about it, and a
// copy hidden until now has nothing to compare with, so it tells nothing.
func headUnplaced(row, old *copyRow, found bool) (known bool) {
	list := row.Judged.Unplaced
	switch {
	case len(list) == 0:
		return false
	case found && stateOf(old).unplaced == stateOf(row).unplaced:
		row.Judged.Headline = old.Judged.Headline
		return old.Known
	}
	row.Judged.Headline = list[0]
	if !found {
		return false
	}
	i := slices.IndexFunc(list, func(h Headline) bool {
		return !slices.ContainsFunc(old.Judged.Releases, func(r FeedRelease) bool { return r.Best && r.Release == h.Release })
	})
	if i < 0 || old.Shape == ShapeHidden {
		return true
	}
	row.Judged.Headline = list[i]
	return false
}

func lastChange(old *copyRow, found bool, next *copyRow) LastChange {
	switch {
	case !found:
		return ChangeAdded
	case next.Shape == ShapeHidden:
		return ChangeHidden
	case next.Shape == ShapeKept:
		return ChangeKept
	}
	was, now := stateOf(old), stateOf(next)
	switch {
	case now.finding != "" && now.finding != was.finding:
		return ChangeFound
	case now.unplaced != "" && now.unplaced != was.unplaced:
		return ChangeFound
	case was.finding != "" && now.finding == "" && now.action == string(wire.ActionNoneAtBest):
		return ChangeResolved
	case was.finding != "" && now.finding == "":
		return ChangeCleared
	}
	return ChangeVerdict
}

// RecommendedGroup is the group of the finding's headline release, else of
// the first best offer in SeaDex's order, "" when SeaDex lists no best.
func (j *Judged) RecommendedGroup() string {
	if j.Headline.Release != "" {
		return j.Headline.Group
	}
	var first *Offer
	for i := range j.Offers {
		if o := &j.Offers[i]; o.Best && (first == nil || o.Pos < first.Pos) {
			first = o
		}
	}
	if first == nil {
		return ""
	}
	return first.Group
}

// SeqAt is where the change sequence stood at at: the newest one a copy that
// had its state then carries, 0 for none.
func (*Tables) SeqAt(r *store.ReadTx, at time.Time) (uint64, error) {
	return store.Value[uint64](r, "select coalesce(max(json_extract(body, '$.state_seq')), 0) from copies where json_extract(body, '$.state_since') <= ?", store.MillisOf(at))
}
