package alerting

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/classify"
	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/logattr"
	parse "github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/tracker"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Sources are the tables Gate reads its copies' state and labels from.
type Sources struct {
	View   *view.Tables
	Inputs *inputs.Tables
	// PublicURL answers the app's public address, which a finding's link to
	// its entry starts with; nil and "" give no such link.
	PublicURL func() string
}

// Scope is one Gate call: the copies its write put or deleted, at the
// transaction's time Now. Ignore is the ignore set of the Filters part the
// copies were judged under. FullCheck marks
// the publish of a completed full check, which alone prunes, after its
// MarkGone.
type Scope struct {
	Now       time.Time
	Ignore    map[int]struct{}
	Copies    []view.Key
	FullCheck bool
}

// Gate applies the firing set of s's copies to the ledger inside tx, after
// the caller's view writes: each copy is read back as tx holds it, so the
// ledger never disagrees with the copies. A copy fires while its action is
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
	publicURL := ""
	if t.src.PublicURL != nil {
		publicURL = t.src.PublicURL()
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
			Release: releaseOf(k, &c, arrURL, publicURL),
			Ignored: ignored, Baseline: c.Baseline || c.Known, NoFile: wire.Verdict(c.Judged.Verdict) == wire.VerdictNoFile,
			details: func(rel *Release) error { return t.details(r, k, &c.Judged, rel) },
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
// order cause. An unplaced copy's are of what the filters keep alone, and its links
// of the headline and its mirrors.
func releaseOf(k view.Key, c *view.Copy, arrURL, publicURL string) Release {
	jd := &c.Judged
	r := Release{
		AniListID: k.AniListID, Arr: k.Arr, Title: c.Title, Season: jd.Scope.Season,
		SeadexURL: seadex.EntryURL(k.AniListID), ArrURL: arrURL,
		Action: jd.Action, HeldGroups: jd.Holds.Groups,
		Cause: jd.PlaceCause, Order: cmp.Or(jd.OrderName, jd.OrderType, "another order"), RecommendedGroup: jd.RecommendedGroup(),
	}
	if publicURL != "" {
		r.EntryURL = strings.TrimRight(publicURL, "/") + "/entry/" + strconv.Itoa(k.AniListID) + "#" + k.Arr
	}
	for _, rel := range jd.Releases {
		if rel.Best {
			r.Releases = append(r.Releases, rel.Release)
		}
	}
	offers := jd.Offers
	if jd.Finding != "" {
		r.ReleaseKey = recommended(jd)
	}
	if len(jd.Unplaced) > 0 {
		offers, r.Releases = nil, nil
		for _, h := range jd.Unplaced {
			r.Releases = append(r.Releases, h.Release)
			if h.Release == jd.Headline.Release {
				offers = append(offers, view.Offer{Tracker: h.Tracker, URL: h.Link, Best: true})
			}
		}
		r.ReleaseKey = finding.ReleaseKey(r.Releases)
	}
	setLinks(&r, &jd.Headline, offers)
	r.Match = matchOf(jd)
	return r
}

func matchOf(jd *view.Judged) Match {
	h, eps := &jd.Headline, jd.Scope.Episodes
	m := Match{
		Scope: jd.Scope.Kind, Episodes: logattr.Text(view.EpisodeLabel(len(eps), func(i int) view.Episode { return eps[i] })), EpisodesCount: len(eps),
		MatchedBy: jd.MatchedBy, Approx: jd.Approx, Tier: jd.Tier, Revision: jd.Holds.Revision, RecommendedRevision: h.Revision,
		Tracker: h.Tracker, URL: h.Link, Resolution: h.Resolution, Kind: h.Kind, Bytes: h.Bytes, CurrentBytes: h.CurrentBytes,
	}
	add := func(to *[]string, s string) {
		if s != "" && !slices.Contains(*to, s) {
			*to = append(*to, s)
		}
	}
	for i := range jd.Offers {
		if o := &jd.Offers[i]; o.Best {
			add(&m.Groups, o.Group)
			add(&m.URLs, o.URL)
		} else {
			add(&m.AltGroups, o.Group)
		}
	}
	return m
}

// recommended digests the releases that jd's finding recommends: its headline, and each best
// that can be had.
func recommended(jd *view.Judged) string {
	parts := []string{jd.Headline.Release}
	for i := range jd.Offers {
		if o := &jd.Offers[i]; o.Best && o.URL != "" {
			parts = append(parts, o.Release)
		}
	}
	return finding.ReleaseKey(parts)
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
func setLinks(r *Release, h *view.Headline, offers []view.Offer) {
	nyaa, public, ab := firstBestLinks(offers)
	if h.Link != "" {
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

// details puts into to what jd's finding on the copy k recommends: the info hash of
// its catalogue torrent, and as tags the headline's revision for a newer
// revision, then the kind, resolution and dual audio of that torrent. With no
// headline, or that torrent gone from the catalogue, there are none.
func (t *Tables) details(r *store.ReadTx, k view.Key, jd *view.Judged, to *Release) error {
	h := &jd.Headline
	if h.Release == "" {
		return nil
	}
	e, found, err := t.src.Inputs.CatalogueEntry(r, k.AniListID)
	if err != nil || !found {
		return err
	}
	i := slices.IndexFunc(e.Torrents, func(tr seadex.Torrent) bool {
		return tr.URL == h.URL && finding.ReleaseIdentity(tr.InfoHash, tr.URL) == h.Release
	})
	if i < 0 {
		return nil
	}
	to.InfoHash = e.Torrents[i].InfoHash
	var tags []string
	if wire.Action(jd.Action) == wire.ActionNewerRevision && h.Revision != "" {
		tags = append(tags, h.Revision)
	}
	rel := classify.Torrent(&e, &e.Torrents[i], k.Arr == library.ArrRadarr)
	if rel.Kind != "" && rel.Kind != parse.KindUnknown {
		tags = append(tags, string(rel.Kind))
	}
	if rel.Resolution != "" {
		tags = append(tags, rel.Resolution)
	}
	if rel.DualAudio {
		tags = append(tags, "dual-audio")
	}
	to.Tags, to.Match.Codec, to.Match.Reason = tags, rel.Codec, rel.Reason
	return nil
}

// statusWord is the first word of the seadex_tags label.
func statusWord(action string) string {
	switch wire.Action(action) {
	case wire.ActionBetterRelease:
		return "best"
	case wire.ActionNewerRevision:
		return "newer-revision"
	case wire.ActionMixedGroupManual:
		return "mixed-group"
	case wire.ActionNoneNotJudged:
		return "unverifiable"
	case wire.ActionUnverifiable, wire.ActionIncomplete, wire.ActionTheoreticalBest, wire.ActionNoneAtBest, wire.ActionNoneFiltered, wire.ActionNoneUnobtainable:
	}
	return ""
}
