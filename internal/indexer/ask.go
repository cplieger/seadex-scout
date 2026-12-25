package indexer

import (
	"cmp"
	"context"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// Every title in the feed is written here, from a release's own file names.
// About one release in five states no resolution or no source there. Only for
// those the full pass asks the tracker, before it writes any title, and takes
// from the tracker's title those facts alone, never its words: a stranger's
// spelling decides no season, no episode and no series.
const (
	// askTries is how many passes ask for one release before it stays as its
	// files describe it.
	askTries = 3
	// askQueries and askBudget bound one pass's queries and their time. A pass
	// has a handful of new releases, so only a long outage reaches them; the
	// rest waits for the next pass, the least asked first.
	askQueries = 30
	askBudget  = 3 * time.Minute
	// askFailures is how many shows a tracker may fail on in one pass.
	askFailures = 3
	// askGap is the pause between two queries, the requestDelay of Prowlarr's
	// own nyaasi definition.
	askGap = 2 * time.Second
)

// askWait waits between queries; the test suite replaces it.
var askWait = httpclient.SleepCtx

// trackerAnswer is what asking for one release gave: the quality its tracker
// title states (qualityText), "" for none, and how often it was asked for,
// askTries once the tracker listed it.
type trackerAnswer struct {
	Quality string `json:"quality,omitempty"`
	Asked   int    `json:"asked"`
}

// question is one release whose file names leave its quality open.
type question struct {
	key, hash, scope string
	alID             int
}

// askStats counts one pass's queries and the releases still open after them.
type askStats struct{ queries, open int }

// asker asks the trackers, through Prowlarr.
type asker struct {
	log       *slog.Logger
	upstreams []*upstream
}

// questions are the releases to ask for: journaled or not yet published, of
// a tracker in use, whose file names are silent (classify.Quality.Silent) and
// which were not asked for often enough, the least asked first.
func (w *FeedWriter) questions(entries []seadex.Entry, prev *feedState, infoFor EntryInfoFunc) []question {
	due := make(map[string]bool)
	for _, feed := range [][]journalItem{prev.nyaaFeed, prev.abFeed} {
		for i := range feed {
			due[feed[i].Key] = true
		}
	}
	published := func(id string) bool { return prev.published[id] }
	var out []question
	seen := make(map[string]bool)
	for i := range entries {
		alID := entries[i].AniListID
		if strings.TrimSpace(infoFor(alID).Title) == "" {
			continue // no name to search for
		}
		for j := range entries[i].Torrents {
			t := &entries[i].Torrents[j]
			q := question{key: journalKey(t), hash: validInfoHash(t.InfoHash), scope: trackerScope(t.Tracker), alID: alID}
			listed := q.key != "" && !seen[q.key] && w.enablement.enabled(q.scope) &&
				(due[q.key] || !slices.ContainsFunc(publicationSignals(q.scope, t), published))
			if listed && prev.answers[q.key].Asked < askTries && classify.FileQuality(t.Files).Silent() {
				seen[q.key] = true
				out = append(out, q)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b question) int {
		return cmp.Or(cmp.Compare(prev.answers[a.key].Asked, prev.answers[b.key].Asked),
			cmp.Compare(a.scope, b.scope), cmp.Compare(a.alID, b.alID))
	})
	return out
}

// byShow groups qs by tracker and show, each group where its first question
// stood.
func byShow(qs []question) [][]question {
	type show struct {
		scope string
		alID  int
	}
	at := make(map[show]int)
	var groups [][]question
	for _, q := range qs {
		k := show{q.scope, q.alID}
		i, ok := at[k]
		if !ok {
			i = len(groups)
			at[k], groups = i, append(groups, nil)
		}
		groups[i] = append(groups[i], q)
	}
	return groups
}

// ask puts qs to their trackers, one show at a time, and records what it
// learns in answers. A tracker that is out of reach is asked nothing more in
// this pass, nor is one that failed on askFailures shows.
func (a *asker) ask(parent context.Context, qs []question, answers map[string]trackerAnswer, infoFor EntryInfoFunc) askStats {
	ctx, cancel := context.WithTimeout(parent, askBudget)
	defer cancel()
	stats := askStats{open: len(qs)}
	failures := map[string]int{}
	for _, group := range byShow(qs) {
		if ctx.Err() != nil || stats.queries >= askQueries {
			break
		}
		scope, alID := group[0].scope, group[0].alID
		u := upstreamForScope(a.upstreams, scope)
		if u == nil || failures[scope] >= askFailures {
			continue
		}
		titles, tried, err := a.search(ctx, u, group, infoFor.ref(alID), &stats)
		switch {
		case err == nil || parent.Err() != nil:
		case ctx.Err() != nil:
			tried = true // this show used up the pass's time
		default:
			// What the tracker refuses or garbles may be this show's fault, and
			// counts as a try, so it cannot stand first in line for good.
			reason := a.failed(u, alID, err)
			tried = reason == failureMalformed || reason == failureRequest
			failures[scope]++
			if !tried {
				failures[scope] = askFailures
			}
		}
		stats.open -= record(answers, group, titles, tried)
	}
	return stats
}

// record writes what one search gave for group into answers and returns how
// many releases were found: a found one is settled, whatever its titles
// state, and any other counts a try when tried.
func record(answers map[string]trackerAnswer, group []question, titles map[string][]string, tried bool) (found int) {
	for _, q := range group {
		switch {
		case len(titles[q.key]) > 0:
			answers[q.key] = trackerAnswer{Quality: qualityText(classify.TitleQuality(titles[q.key])), Asked: askTries}
			found++
		case tried:
			answers[q.key] = trackerAnswer{Asked: answers[q.key].Asked + 1}
		}
	}
	return found
}

// search looks group's show up under each of its names (searchNames) until
// every release of group is found, and returns the titles each is listed
// under, by key. finished is false when a query failed or the pass's queries
// ran out.
func (a *asker) search(ctx context.Context, u *upstream, group []question, info *EntryInfo, stats *askStats) (titles map[string][]string, finished bool, err error) {
	titles = make(map[string][]string, len(group))
	for _, name := range searchNames(info.Title) {
		if stats.queries >= askQueries {
			return titles, false, nil
		}
		if stats.queries > 0 {
			if err := askWait(ctx, askGap); err != nil {
				return titles, false, err
			}
		}
		stats.queries++
		// fetch, not search: a result needs no download link to name a quality.
		results, _, err := u.fetch(ctx, askParams(info, u.name, name))
		if err != nil {
			return titles, false, err
		}
		collect(titles, group, results)
		if len(titles) == len(group) {
			break
		}
	}
	return titles, true, nil
}

// collect adds to titles, by key, the title of each result that is a release
// of group.
func collect(titles map[string][]string, group []question, results []item) {
	for i := range results {
		for _, q := range group {
			if q.names(&results[i]) {
				titles[q.key] = append(titles[q.key], results[i].Title)
			}
		}
	}
}

// failed logs a failed query and returns its class.
func (a *asker) failed(u *upstream, alID int, err error) string {
	reason := failureClass(err)
	level, msg := slog.LevelWarn, "indexer could not ask a tracker for a release's quality; the feed goes on without it"
	if reason == failureCredentials {
		// Only the operator can clear it, and it fails every search as well.
		level, msg = slog.LevelError, "indexer credentials rejected; check indexer.prowlarr_api_key and the per-tracker Torznab URL"
	}
	a.log.Log(context.Background(), level, msg, "upstream", u.name, "al_id", alID, "reason", reason)
	return reason
}

// names reports whether a search result is q's release: by its page on the
// tracker, else by its info hash. A result whose own signals contradict each
// other is no one's.
func (q *question) names(it *item) bool {
	page, guid := trackerKeyFromURL(it.InfoURL), trackerKeyFromURL(it.GUID)
	switch key := cmp.Or(page, guid); {
	case page != "" && guid != "" && page != guid, q.hash != "" && it.InfoHash != "" && it.InfoHash != q.hash:
		return false
	case key != "":
		return key == q.key
	}
	return q.hash != "" && it.InfoHash == q.hash
}

// askParams is one query for a show under one of its names.
func askParams(info *EntryInfo, scope, name string) url.Values {
	q := url.Values{"t": {"search"}, "q": {name}}
	if scope == upstreamNyaa && info.Kind != KindMovie && info.SeasonKnown && info.Season > 0 {
		q.Set("t", "tvsearch")
		q.Set("season", strconv.Itoa(info.Season))
	}
	return q
}

// searchNames is title, then title without its closing brackets, one pair at
// a time: "A (B) (2024)", "A (B)", "A".
func searchNames(title string) []string {
	var names []string
	for name := strings.TrimSpace(title); name != ""; {
		names = append(names, name)
		at := openingBracket(name)
		if at < 0 {
			break
		}
		name = strings.TrimSpace(name[:at])
	}
	return names
}

// openingBracket is where the bracket pair that ends s starts, -1 for none.
func openingBracket(s string) int {
	if !strings.HasSuffix(s, ")") {
		return -1
	}
	depth := 0
	for i, c := range slices.Backward([]byte(s)) {
		switch c {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// qualityText spells q in the words the title reader reads back, "" for
// names that state two sources, which describe no one release.
func qualityText(q classify.Quality) string {
	if q.Split {
		return ""
	}
	words := []string{q.Resolution, sonarrSourceTokens[q.Source]}
	if q.Remux {
		words = append(words, "Remux")
	}
	return strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == "" }), " ")
}

// withAnswers is entries with each release's answer on its torrents
// (seadex.Torrent.TrackerQuality). entries itself is not changed.
func withAnswers(entries []seadex.Entry, answers map[string]trackerAnswer) []seadex.Entry {
	out := slices.Clone(entries)
	for i := range out {
		copied := false
		for j := range out[i].Torrents {
			quality := answers[journalKey(&out[i].Torrents[j])].Quality
			if quality == "" {
				continue
			}
			if !copied {
				out[i].Torrents, copied = slices.Clone(out[i].Torrents), true
			}
			out[i].Torrents[j].TrackerQuality = quality
		}
	}
	return out
}

// keepAnswers is answers for the releases SeaDex still lists.
func keepAnswers(answers map[string]trackerAnswer, ev *passEvidence) map[string]trackerAnswer {
	kept := make(map[string]trackerAnswer, len(answers))
	for key, a := range answers {
		if len(ev.cur[key]) > 0 {
			kept[key] = a
		}
	}
	return kept
}

// validAnswers is a stored answer map without what no pass writes. Each
// quality is spelled anew, so nothing but the reader's own words passes.
func validAnswers(stored map[string]trackerAnswer) map[string]trackerAnswer {
	kept := make(map[string]trackerAnswer, len(stored))
	for key, a := range stored {
		if len(key) > maxPersistedFieldBytes || len(a.Quality) > maxPersistedFieldBytes || a.Asked < 1 {
			continue
		}
		kept[key] = trackerAnswer{Quality: qualityText(classify.TitleQuality([]string{a.Quality})), Asked: min(a.Asked, askTries)}
	}
	return kept
}

// titleQuality is the quality t's title states: what its file names state,
// completed by its tracker's title where they are silent.
func titleQuality(t *seadex.Torrent) classify.Quality {
	q := classify.FileQuality(t.Files)
	if t.TrackerQuality == "" {
		return q
	}
	return q.With(classify.TitleQuality([]string{t.TrackerQuality}))
}
