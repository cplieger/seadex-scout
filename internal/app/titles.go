package app

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	"github.com/cplieger/seadex-scout/internal/audit"
)

// Verdict says how a title stands against SeaDex.
type Verdict string

// The verdicts.
const (
	haveUnlisted    Verdict = "have_unlisted"
	haveAlternative Verdict = "have_alternative"
	haveOlder       Verdict = "have_older_version"
	verdictUnknown  Verdict = "unknown"
	noFile          Verdict = "no_file"
	haveBest        Verdict = "have_best"
	notOnSeaDex     Verdict = "not_on_seadex"
)

// verdicts lists them, what asks for something first.
var verdicts = []string{
	string(haveUnlisted), string(haveAlternative), string(haveOlder), string(verdictUnknown), string(noFile), string(haveBest), string(notOnSeaDex),
}

// verdictOf is the verdict of a line and, when it cannot be told, why.
func verdictOf(r *audit.Row) (v Verdict, reason string) {
	switch r.Verdict {
	case audit.VerdictUnlisted:
		return haveUnlisted, r.Unplaced
	case audit.VerdictAlt:
		return haveAlternative, r.Unplaced
	case audit.VerdictOlderRevision:
		return haveOlder, r.Unplaced
	case audit.VerdictNoFile:
		return noFile, r.Unplaced
	case audit.VerdictBest:
		return haveBest, r.Unplaced
	case audit.VerdictNotOnSeaDex:
		return notOnSeaDex, ""
	case audit.VerdictWithheld:
		return verdictUnknown, reasonOtherEntry
	case audit.VerdictUnattributed:
		return verdictUnknown, reasonNoEpisode
	}
	switch {
	case r.GroupsUnknown:
		reason = reasonUnread
	case r.Unplaced != "":
		reason = r.Unplaced
	default:
		reason = reasonNoGroup
	}
	return verdictUnknown, reason
}

// Why it cannot be told how a title stands, beside what the episode order of
// its series leaves open.
const (
	reasonUnread     = "files_not_read"
	reasonNoGroup    = "no_release_group"
	reasonNoEpisode  = "no_episode_known"
	reasonOtherEntry = "other_anilist_entry"
)

// The calls and the settings find a word list by its method.
var _ = [...]interface{ Values() []string }{Verdict(""), ServerKind(""), FeedName(""), seasonKind(""), whether(""), sendState("")}

// Values lists the verdicts.
func (Verdict) Values() []string { return verdicts }

// Title is one film, one season or one special of the library, compared with
// one entry of SeaDex.
type Title struct {
	// Names this line for as long as the title and the entry are there.
	ID string `json:"id"`
	// The number of the library server it is in.
	Server     string     `json:"server"`
	ServerKind ServerKind `json:"server_kind"`
	Name       string     `json:"name"`
	// 0 when the entry is no single season.
	Season int `json:"season"`
	// The episodes the entry is, such as S00E09-E10, when it is not a whole
	// season.
	Episodes string `json:"episodes"`
	// Which of them have no file.
	MissingEpisodes string  `json:"missing_episodes"`
	Special         bool    `json:"special"`
	Verdict         Verdict `json:"verdict"`
	// More about the verdict: mixed, theoretical or incomplete.
	Note string `json:"note"`
	// With unknown: files_not_read, no_release_group, no_episode_known (the ID
	// map does not say which special it is), other_anilist_entry (Sonarr says
	// that this season is another entry). For a series in an episode order of
	// its own also map_lacks_episode, sonarr_lacks_episode, not_in_episode_order
	// or not_placed.
	Reason string `json:"reason"`
	// The release groups of the files that are there.
	Have []string `json:"have"`
	// With have_older_version: the version that is there, such as v1, and the
	// newest one SeaDex lists of the same group.
	HaveVersion string `json:"have_version"`
	BestVersion string `json:"best_version"`
	// The files could not be read, so have is not known rather than empty.
	HaveUnknown bool `json:"have_unknown"`
	// The comparison is rough: the files belong to more than this entry.
	Rough bool `json:"rough"`
	// What SeaDex lists.
	Releases []listedRelease `json:"releases"`
	// The entry's number at AniList, 0 when SeaDex has none.
	AniListID int `json:"anilist_id"`
	// Its page at SeaDex.
	SeaDexURL string `json:"seadex_url"`
	// Its page in the library server.
	ServerURL string `json:"server_url"`
	// The order the series is numbered in, when it is not the aired one.
	Order string `json:"episode_order"`
	// Since when SeaDex recommends other releases here than before, null when
	// it is not new, or library.seen marked it as seen.
	New *time.Time `json:"new"`
	// Since when somebody has hidden it, null when nobody has.
	Hidden *time.Time `json:"hidden"`
}

// listedRelease is one release SeaDex lists.
type listedRelease struct {
	Tracker string `json:"tracker"`
	Group   string `json:"group"`
	URL     string `json:"url"`
	Best    bool   `json:"best"`
	// Warnings of SeaDex, such as broken.
	Warnings []string `json:"warnings"`
	// The settings leave it out.
	Skipped bool `json:"skipped"`
	// It cannot be fetched with these settings, or its link is not usable.
	OutOfReach bool `json:"out_of_reach"`
}

func titleOf(connection string, r *audit.Row) Title {
	t := Title{
		ID: fmt.Sprintf("%s:%d:%d", connection, r.ArrID, r.AniListID), Server: connection, ServerKind: ServerKind(r.Arr), Name: r.Title,
		Season: r.Season, Episodes: r.Episodes, MissingEpisodes: r.MissingEpisodes, Special: r.Special,
		Note: string(r.Qualifier), Have: append([]string{}, r.CurrentGroups...), HaveUnknown: r.GroupsUnknown, Rough: r.Approx,
		Releases: []listedRelease{}, AniListID: r.AniListID, SeaDexURL: r.SeaDexURL, ServerURL: r.ArrURL, Order: cmp.Or(r.Order.Name, r.Order.Type),
	}
	if r.Verdict == audit.VerdictOlderRevision {
		t.HaveVersion, t.BestVersion = r.CurrentRevision.String(), r.BestRevision.String()
	}
	t.Verdict, t.Reason = verdictOf(r)
	for i := range r.Releases {
		x := &r.Releases[i]
		t.Releases = append(t.Releases, listedRelease{
			Tracker: x.Tracker, Group: x.Group, URL: x.URL, Best: x.Best, Warnings: append([]string{}, x.Warnings...),
			Skipped: x.Filtered, OutOfReach: x.Unobtainable,
		})
	}
	return t
}

// sortKey orders the list: what asks for something first, then by name.
func (t *Title) sortKey() string {
	return fmt.Sprintf("%02d|%s|%04d|%s", slices.Index(verdicts, string(t.Verdict)), strings.ToLower(t.Name), t.Season, t.ID)
}

type titleQuery struct {
	api.Page
	// Only these verdicts.
	Verdict []Verdict `query:"verdict,optional" max:"7"`
	// Only new lines with yes, only the others with no.
	New []whether `query:"new,optional" max:"2"`
	// Only hidden lines with yes, all with yes and no. By itself the list
	// leaves them out.
	Hidden []whether `query:"hidden,optional" max:"2"`
	// Only titles whose name holds this text.
	Name string `query:"name,optional" max:"200"`
}

type titleRef struct {
	ID string `path:"id" min:"1" max:"100"`
}

// NoTitle refuses a title that is not in the library list.
var NoTitle = api.Code{Name: "no_such_title", Status: http.StatusNotFound, About: "The library list has no such line. It may have gone with the last check."}

func (a *App) titleCalls() []api.Call {
	return []api.Call{
		{
			Name: "library.list", Method: http.MethodGet, Path: "/api/library", Needs: libraryRead, Shows: []string{kindLibrary},
			About:  "Lists the library as the last full check left it, what asks for something first. A season can have several lines, one for each entry of SeaDex; episodes tells them apart. as_of is the age of the oldest part; missing_sources names what could not be read, a library server by its id, and comparison when there is no list yet.",
			Handle: api.Do(a.listTitles),
		},
		{
			Name: "library.get", Method: http.MethodGet, Path: "/api/library/{id}", Needs: libraryRead, Shows: []string{kindLibrary}, Codes: []api.Code{NoTitle},
			About: "Reads one line of the library list.",
			Handle: api.Do(func(ctx context.Context, in titleRef) (t Title, err error) {
				err = a.db.View(ctx, func(r *bolttable.ReadTx) (err error) {
					t, err = lineOf(r, in.ID)
					return err
				})
				return t, err
			}),
		},
	}
}

// tally is what a query finds, before it is cut into pages.
type tally struct {
	titles   []Title
	verdicts map[string]int
	hidden   map[string]int
	fresh    map[string]int
	known    map[string]Reading
}

func (n *tally) add(t *Title, in *titleQuery) {
	is := no
	if t.Hidden != nil {
		is = yes
	}
	n.hidden[string(is)]++
	if len(in.Hidden) == 0 && is == yes || len(in.Hidden) > 0 && !slices.Contains(in.Hidden, is) {
		return
	}
	fresh := no
	if t.New != nil {
		fresh = yes
	}
	n.fresh[string(fresh)]++
	if len(in.New) > 0 && !slices.Contains(in.New, fresh) {
		return
	}
	n.verdicts[string(t.Verdict)]++
	if len(in.Verdict) == 0 || slices.Contains(in.Verdict, t.Verdict) {
		n.titles = append(n.titles, *t)
	}
}

func (a *App) find(ctx context.Context, in *titleQuery) (tally, error) {
	n := tally{verdicts: map[string]int{}, hidden: map[string]int{string(yes): 0, string(no): 0}, fresh: map[string]int{string(yes): 0, string(no): 0}, known: map[string]Reading{}}
	name, hides, picks := strings.ToLower(in.Name), map[string]time.Time{}, map[string]time.Time{}
	err := a.db.View(ctx, func(r *bolttable.ReadTx) error {
		return cmp.Or(
			each(r, readings, func(k string, v *Reading) { n.known[k] = *v }),
			each(r, hidden, func(id string, h *hide) { hides[id] = h.At }),
			each(r, newPicks, func(id string, p *newPick) { picks[id] = p.At }),
			each(r, titles, func(id string, t *Title) {
				if at, there := hides[id]; there {
					t.Hidden = &at
				}
				if at, there := picks[id]; there {
					t.New = &at
				}
				if strings.Contains(strings.ToLower(t.Name), name) {
					n.add(t, in)
				}
			}),
		)
	})
	return n, err
}

func (a *App) listTitles(ctx context.Context, in titleQuery) (api.List[Title], error) {
	n, err := a.find(ctx, &in)
	if err != nil {
		return api.List[Title]{}, err
	}
	all, known := n.titles, n.known
	slices.SortFunc(all, func(a, b Title) int { return strings.Compare(a.sortKey(), b.sortKey()) })
	total := len(all)
	out := api.List[Title]{Items: []Title{}, Total: &total, Counts: map[string]map[string]int{"verdict": n.verdicts, "hidden": n.hidden, "new": n.fresh}, Freshness: freshness(known)}
	if known[comparison].At.IsZero() {
		out.Total, out.Counts = nil, nil // no list yet is not an empty one
	}
	from, there := slices.BinarySearchFunc(all, in.Position, func(t Title, at string) int { return strings.Compare(t.sortKey(), at) })
	if there {
		from++
	}
	if in.Position == "" {
		from = 0
	}
	to := min(from+in.Limit, total)
	out.Items = append(out.Items, all[from:to]...)
	if to < total && to > from {
		at := all[to-1].sortKey()
		out.Next = &at
	}
	return out, nil
}

// freshness is how old the oldest part of the list is, and which sources did
// not answer the last time. Before the first comparison that itself is
// missing.
func freshness(known map[string]Reading) api.Freshness {
	var f api.Freshness
	if known[comparison].At.IsZero() {
		return api.Freshness{Missing: []string{comparison}}
	}
	var oldest time.Time
	for name, r := range known {
		if r.Missed != "" {
			f.Missing = append(f.Missing, name)
		}
		if !r.At.IsZero() && (oldest.IsZero() || r.At.Before(oldest)) {
			oldest = r.At
		}
	}
	slices.Sort(f.Missing)
	if !oldest.IsZero() {
		f.AsOf = &oldest
	}
	return f
}
