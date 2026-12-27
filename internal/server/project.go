package server

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/go/urlform"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/displaylink"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The store keeps upstream text raw because matching reads it; every string
// an upstream wrote crosses the wire through text, lines or link.

// convertAll is xs with each value converted to T.
func convertAll[T, F ~int | ~int64](xs []F) []T {
	out := make([]T, len(xs))
	for i, x := range xs {
		out[i] = T(x)
	}
	return out
}

// convertPtr is a copy of *p converted to T, nil for nil.
func convertPtr[T, F ~int | ~int64](p *F) *T {
	if p == nil {
		return nil
	}
	v := T(*p)
	return &v
}

func text(s string) string { return textsafe.SanitizeSingleLine(s) }

func lines(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = text(s)
	}
	return out
}

// link is s when a browser may follow it as written, else "".
func link(s string) string {
	if s == "" {
		return ""
	}
	f := urlform.Classify(s)
	if !displaylink.VouchForm(&f) || f.Host == "" {
		return ""
	}
	return f.Trimmed
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func copyID(k view.Key) string { return strconv.Itoa(k.AniListID) + ":" + k.Arr }

// offers is which arr actions a copy offers. Interim: none, until the grab
// and search commands exist; then it is their one rule.
func offers(*view.Copy) wire.CopyOffers { return wire.CopyOffers{} }

// projectCopy is c as the wire carries it, with its arr item's alternative
// titles and its current grab record.
func projectCopy(k view.Key, c *view.Copy, alt []string, grab *wire.GrabRecord) wire.Copy {
	j := &c.Judged
	out := wire.Copy{
		ID: copyID(k), Arr: wire.Arr(k.Arr), ALID: wire.ALID(k.AniListID), Item: wire.SafeInt(c.Item), Year: wire.SafeInt(c.Year),
		Title: text(c.Title), Shape: wire.CopyShape(c.Shape), LastChange: wire.LastChange(c.LastChange),
		StateSince: c.StateSince, StateSeq: wire.FromStore[wire.StoreSeq](c.StateSeq), Version: wire.FromStore[wire.RowVersion](c.Version), Baseline: c.Baseline,
		KeptFrom: timePtr(c.KeptFrom), HiddenReason: wire.HiddenReason(c.HiddenReason), KeptReason: c.KeptReason,
		Verdict: wire.Verdict(j.Verdict), Action: wire.Action(j.Action), ActionReason: j.ActionReason,
		Tier: j.Tier, Filter: j.Filter, Withheld: j.Withheld, PlaceCause: wire.PlaceCause(j.PlaceCause),
		Numbering: wire.Numbering(j.Numbering), OrderName: text(j.OrderName), MatchedBy: wire.MatchedBy(j.MatchedBy),
		ReleaseKey: c.ReleaseKey(), Monitored: j.Monitored, AltTitles: lines(alt),
		Scope: projectScope(&j.Scope), Holds: projectHolds(&j.Holds),
		SeaDex: projectOffers(j.Offers), Releases: projectReleases(j.Feed),
		Offers: offers(c), Grab: grab,
	}
	if j.StaleInputs != 0 {
		out.StaleInputs = timePtr(j.StaleInputs.Time())
	}
	return out
}

func projectScope(s *view.Scope) wire.CopyScope {
	out := wire.CopyScope{Kind: wire.Scope(s.Kind), Season: wire.SafeInt(s.Season), Of: wire.Count(s.Of), Placed: wire.Count(s.Placed)}
	for _, e := range s.Episodes {
		out.Episodes = append(out.Episodes, wire.EpisodeRef{Season: wire.SafeInt(e.Season), Episode: wire.SafeInt(e.Episode)})
	}
	return out
}

func projectHolds(h *view.Holds) wire.Holds {
	out := wire.Holds{Revision: h.Revision, Groups: lines(h.Groups)}
	if h.BytesKnown {
		bytes := wire.ByteSize(h.Bytes)
		out.Bytes = &bytes
	}
	if h.EpisodesKnown {
		out.Episodes = convertPtr[wire.Count](&h.Episodes)
	}
	if h.SpecialsKnown {
		out.Specials = convertPtr[wire.Count](&h.Specials)
	}
	return out
}

func projectOffers(offers []view.Offer) []wire.SeaDexRelease {
	sorted := slices.SortedStableFunc(slices.Values(offers), func(a, b view.Offer) int { return cmp.Compare(a.Pos, b.Pos) })
	out := make([]wire.SeaDexRelease, len(sorted))
	for i, o := range sorted {
		out[i] = wire.SeaDexRelease{
			Group: text(o.Group), Tracker: text(o.Tracker), URL: link(o.URL),
			Bytes: wire.ByteSize(o.Bytes), CurrentBytes: wire.ByteSize(o.CurrentBytes), Best: o.Best,
		}
	}
	return out
}

func projectReleases(feed []view.FeedOffering) []wire.CopyRelease {
	out := make([]wire.CopyRelease, len(feed))
	for i, f := range feed {
		out[i] = wire.CopyRelease{ReleaseKey: f.Release, Title: text(f.Title), Withheld: f.Withheld, Category: wire.SafeInt(f.Category)}
	}
	return out
}

// projectGrab is rec with its derived state and download percentage, the
// arr's own words through red.
func projectGrab(red *arrtext.Redactor, rec *grablog.Record, progress *int) wire.GrabRecord {
	state := grablog.StateOf(rec)
	episodes, imported := grablog.Counts(rec)
	out := wire.GrabRecord{
		ID: wire.FromStore[wire.RowID](rec.ID), Seq: wire.FromStore[wire.StoreSeq](rec.Seq), Arr: wire.Arr(rec.Arr), ALID: wire.ALID(rec.Copy.AniListID), Item: wire.SafeInt(rec.ItemID),
		Source: wire.GrabSource(rec.Source), State: wire.GrabState(state), InProgress: grablog.InProgress(state),
		Step: wire.GrabStep(rec.Step), Title: text(rec.Title), Indexer: text(rec.Indexer), Tier: rec.Tier,
		CreatedAt: rec.CreatedAt, StateAt: rec.StateAt, GrabbedAt: timePtr(rec.GrabbedAt), EndedAt: timePtr(rec.EndedAt),
		EndMessage: red.Text(rec.EndMessage), Baseline: rec.Baseline, Progress: convertPtr[wire.SafeInt](progress),
		EpisodeCount: wire.Count(episodes), ImportedCount: wire.Count(imported),
	}
	for _, m := range rec.StepMessage {
		out.StepMessage = append(out.StepMessage, red.Text(m))
	}
	for _, m := range rec.Attempt.Rejections {
		out.Rejections = append(out.Rejections, red.Text(m))
	}
	if f, ok := wireFailure(red, &rec.Answer.Failure); ok {
		out.Failure = &f
	}
	return out
}

func projectMark(m *triage.Mark) wire.LastSeen {
	return wire.LastSeen{Seq: wire.FromStore[wire.StoreSeq](m.Seq), At: timePtr(m.At)}
}

func projectDismissal(k view.Key, d *triage.Dismissal) wire.Dismissal {
	return wire.Dismissal{
		ID: copyID(k), Arr: wire.Arr(k.Arr), ALID: wire.ALID(k.AniListID), At: d.At,
		ReleaseKey: d.ReleaseKey, Action: wire.Action(d.Action), Groups: lines(d.Groups),
	}
}

func projectSeaDex(e *seadex.Entry) *wire.SeaDexRecord {
	return &wire.SeaDexRecord{
		Notes: textsafe.Sanitize(e.Notes), TheoreticalBest: text(e.TheoreticalBest),
		URL: link(seadex.EntryURL(e.AniListID)), Incomplete: e.Incomplete,
	}
}

func projectMapping(r *mapping.Record) wire.Mapping {
	return wire.Mapping{
		SeasonKind: string(r.SeasonKind), TmdbMovies: convertAll[wire.SafeInt](r.TmdbMovies),
		TvdbID: wire.SafeInt(r.TvdbID), AniDBID: wire.SafeInt(r.AniDBID), SeasonTvdb: wire.SafeInt(r.SeasonTvdb),
	}
}

func projectItem(it *library.Item) wire.ArrItem {
	return wire.ArrItem{
		Arr: wire.Arr(it.Arr), ID: wire.SafeInt(it.ArrID), Title: text(it.Title), URL: link(it.ArrURL),
		AltTitles: lines(it.AltTitles), Groups: lines(it.Groups),
		TvdbID: wire.SafeInt(it.TvdbID), TmdbID: wire.SafeInt(it.TmdbID), Year: wire.SafeInt(it.Year), HasFile: it.HasFile,
	}
}
