package alerting

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/inputs"
	parse "github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tracker"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Sources are the tables Gate reads its copies' state and labels from.
type Sources struct {
	View     *view.Tables
	Settings *settings.Tables
	Inputs   *inputs.Tables
}

// Scope is one Gate call: the copies its write put or deleted, at the
// transaction's time Now. Ignore is the ignore set of the Filters part the
// copies were judged under, which the caller owns, since a pass beside a
// corrupt Filters row judges under the copy it last decoded. FullCheck marks
// the publish of a completed full check, which alone prunes, after its
// MarkGone.
type Scope struct {
	Now       time.Time
	Ignore    map[int]struct{}
	Copies    []view.Key
	FullCheck bool
}

// Gate applies the firing set of s's copies to ledger.alerts inside tx, after
// the caller's view writes: each copy is read back as tx holds it, so the
// ledger never disagrees with view.copies. A copy fires while its action is
// alerted and its entry is not ignored; a dismissal changes neither.
func (t *Tables) Gate(tx *store.Tx, s Scope) error {
	j, err := t.judge(tx.Read(), s)
	if err != nil {
		return err
	}
	return t.apply(tx, j)
}

func (t *Tables) judge(r *store.ReadTx, s Scope) (judgement, error) {
	j := judgement{Now: s.Now, FullCheck: s.FullCheck, Copies: make([]judged, 0, len(s.Copies))}
	if len(s.Copies) == 0 {
		return j, nil
	}
	sec, err := t.src.Settings.Security(r)
	if err != nil {
		return j, err
	}
	for _, k := range s.Copies {
		// A deleted copy reads as the zero copy: no action, so it fires nothing.
		c, _, err := t.src.View.Get(r, k)
		if err != nil {
			return j, err
		}
		arrURL, err := t.arrURL(r, k, c.Item)
		if err != nil {
			return j, err
		}
		_, ignored := s.Ignore[k.AniListID]
		j.Copies = append(j.Copies, judged{
			Release: releaseOf(k, &c, arrURL, sec.PublicURL),
			Action:  c.Judged.Action, Ignored: ignored, Baseline: c.Baseline,
			tags: func() (string, error) { return t.tagLine(r, k.AniListID, &c.Judged) },
		})
	}
	return j, nil
}

// arrURL is the stored arr link of copy k's item, "" for none.
func (t *Tables) arrURL(r *store.ReadTx, k view.Key, item int) (string, error) {
	if item < 1 {
		return "", nil
	}
	it, ok, err := t.src.Inputs.LibraryItem(r, k.Arr, item)
	if err != nil || !ok {
		return "", err
	}
	return it.ArrURL, nil
}

// releaseOf is the finding facts of copy c of k: its recommended group, the
// tracker links of its headline and best offers, its scope's season, and its
// order cause.
func releaseOf(k view.Key, c *view.Copy, arrURL, publicURL string) Release {
	jd := &c.Judged
	r := Release{
		AniListID: k.AniListID, Arr: k.Arr, Title: c.Title, Season: jd.Scope.Season,
		SeadexURL: seadex.EntryURL(k.AniListID), ArrURL: arrURL,
		FindingIdentity: jd.Finding, ReleaseKey: jd.ReleaseKey,
		Cause: jd.PlaceCause, Order: jd.OrderName, RecommendedGroup: jd.RecommendedGroup(),
	}
	if publicURL != "" {
		r.EntryURL = strings.TrimRight(publicURL, "/") + "/entry/" + strconv.Itoa(k.AniListID) + "#" + k.Arr
	}
	for _, rel := range jd.Releases {
		if rel.Best {
			r.Releases = append(r.Releases, rel.Release)
		}
	}
	setLinks(&r, jd)
	return r
}

// linkSlot is the tracker link label a link lands in.
type linkSlot int

const (
	slotNone linkSlot = iota
	slotNyaa
	slotPublic
	slotAB
)

func slotOf(trackerLabel string) linkSlot {
	switch t, known := tracker.Lookup(trackerLabel); {
	case !known:
		return slotNone
	case t.Name == tracker.NameAnimeBytes:
		return slotAB
	case t.Name == tracker.NameNyaa:
		return slotNyaa
	case t.Type == tracker.Public:
		return slotPublic
	}
	return slotNone
}

// setLinks fills r's tracker links. The headline's link takes its own
// tracker's slot; every other slot holds the first best offer on its
// tracker. There is one public slot: the headline's when it is on a public
// tracker, else a Nyaa link before another public tracker's, and only a
// Nyaa link lands in nyaa_url.
func setLinks(r *Release, jd *view.Judged) {
	nyaa, public, ab := firstBestLinks(jd.Offers)
	if h := &jd.Headline; h.Link != "" {
		head := &view.Offer{Tracker: h.Tracker, URL: h.Link}
		switch slotOf(h.Tracker) {
		case slotNone:
		case slotAB:
			ab = head
		case slotNyaa:
			nyaa = head
		case slotPublic:
			nyaa, public = nil, head
		}
	}
	switch {
	case nyaa != nil:
		r.NyaaURL = nyaa.URL
	case public != nil:
		r.PublicURL, r.PublicTracker = public.URL, public.Tracker
	}
	if ab != nil {
		r.ABURL, r.ABTracker = ab.URL, ab.Tracker
	}
}

// firstBestLinks is the first best offer with a link on Nyaa, on another
// public tracker and on AnimeBytes.
func firstBestLinks(offers []view.Offer) (nyaa, public, ab *view.Offer) {
	for i := range offers {
		o := &offers[i]
		if !o.Best || o.URL == "" {
			continue
		}
		switch slotOf(o.Tracker) {
		case slotNone:
		case slotAB:
			ab = cmpOr(ab, o)
		case slotNyaa:
			nyaa = cmpOr(nyaa, o)
		case slotPublic:
			public = cmpOr(public, o)
		}
	}
	return nyaa, public, ab
}

// cmpOr keeps the first offer a slot saw.
func cmpOr(have, o *view.Offer) *view.Offer {
	if have != nil {
		return have
	}
	return o
}

// tagLine is the compact tag line of jd's finding, joined by " · ": its
// status word, the headline's revision for a newer revision, then the
// kind, resolution and dual audio of the headline's catalogue torrent. With
// no headline, or that torrent gone from the catalogue, the line is the
// status word alone.
func (t *Tables) tagLine(r *store.ReadTx, aniListID int, jd *view.Judged) (string, error) {
	status := statusWord(jd.Action)
	h := &jd.Headline
	if h.Release == "" {
		return status, nil
	}
	e, found, err := t.src.Inputs.CatalogueEntry(r, aniListID)
	if err != nil || !found {
		return status, err
	}
	i := slices.IndexFunc(e.Torrents, func(tr seadex.Torrent) bool {
		return tr.URL == h.URL && finding.ReleaseIdentity(tr.InfoHash, tr.URL) == h.Release
	})
	if i < 0 {
		return status, nil
	}
	tags := []string{status}
	if wire.Action(jd.Action) == wire.ActionNewerRevision && h.Revision != "" {
		tags = append(tags, h.Revision)
	}
	rel := classify.Torrent(&e, &e.Torrents[i])
	if rel.Kind != "" && rel.Kind != parse.KindUnknown {
		tags = append(tags, string(rel.Kind))
	}
	if rel.Resolution != "" {
		tags = append(tags, rel.Resolution)
	}
	if rel.DualAudio {
		tags = append(tags, "dual-audio")
	}
	return strings.Join(tags, " · "), nil
}

// statusWord is the first word of an alerted action's tag line.
func statusWord(action string) string {
	switch wire.Action(action) {
	case wire.ActionBetterRelease:
		return "best"
	case wire.ActionNewerRevision:
		return "newer-revision"
	case wire.ActionMixedGroupManual:
		return "mixed-group"
	case wire.ActionUnverifiable:
		return "unverifiable"
	case wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable, wire.ActionNoneNotJudged:
	}
	return ""
}
