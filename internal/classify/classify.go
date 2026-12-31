// Package classify houses the shared SeaDex-to-release classification glue: the
// single construction of a release.Release from a seadex.Torrent (in the
// context of its entry) that both the compare (findings) and audit (report)
// flows depend on. Keeping it in one place means the two flows classify an
// identical SeaDex release identically and cannot silently diverge if the
// release.Input contract gains a field. It is a seadex-aware adapter so the
// release package can stay a pure, seadex-free leaf.
package classify

import (
	"regexp"
	"slices"
	"strings"

	"github.com/cplieger/seadex-scout/internal/filter"
	"github.com/cplieger/seadex-scout/internal/payload"
	"github.com/cplieger/seadex-scout/internal/release"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tracker"
	"github.com/cplieger/seadex-scout/internal/trackerlink"
)

// --- AB visibility gates (adapters over filter) ---

// PublishURL returns the clickable tracker link for a SeaDex torrent, or "" when
// the publisher refused the raw upstream value (see trackerlink.Publish).
func PublishURL(t *seadex.Torrent) string {
	return trackerlink.Publish(t.Tracker, t.URL)
}

// PublishRefusal is PublishURL plus the publisher's refusal reason, for the
// consumers that DIAGNOSE a drop rather than just render a link: the audit
// report's row marker and the SeaDex client's aggregate catalogue WARN both
// have to name a remedy, and an unknown tracker's remedy (an internal/tracker
// table entry, shipped in a release) is not the SeaDex record's.
func PublishRefusal(t *seadex.Torrent) (string, trackerlink.Refusal) {
	return trackerlink.PublishReason(t.Tracker, t.URL)
}

// Obtainable reports whether a classified SeaDex release is obtainability
// evidence under the operator's AnimeBytes toggle. It owns the argument
// invariant shared by compare and audit (mirroring ABEvidence's adapter
// pattern): the RAW upstream URL (t.URL) feeds the tracker cross-check while
// the published link (PublishURL) is the grabbable one, in that order.
func Obtainable(rel *release.Release, t *seadex.Torrent, animeBytes bool) bool {
	return filter.Obtainable(rel, t.URL, PublishURL(t), animeBytes)
}

// ABEvidence grades the AnimeBytes evidence in a SeaDex torrent. Like
// filter.Obtainable it reads the RAW upstream URL (t.URL), never the published
// link, because publishing trusts the tracker label and would rewrite or erase
// the very host evidence the grading needs; the adapter owns that invariant for
// compare and audit alike.
func ABEvidence(t *seadex.Torrent) tracker.ABEvidence {
	return tracker.ClassifyAB(t.Tracker, t.URL)
}

// --- Torrent classification ---

// Torrent classifies one SeaDex torrent, in the context of its entry (for the
// shared notes), into a normalized release.Release over payload.Names, so
// compare and audit classify the same release identically. film says that
// Radarr holds the copy or that the entry is a film.
func Torrent(entry *seadex.Entry, t *seadex.Torrent, film bool) release.Release {
	return classified(t, notesOn(entry, t), film)
}

// Files is [Torrent] by the torrent's own file names alone: the entry's notes
// routinely describe sibling releases.
func Files(t *seadex.Torrent, film bool) release.Release { return classified(t, "", film) }

// notesOn is the lines of the entry's notes on t's group, and all of them where none
// is on a group the entry lists: beside a line on one group, a line without a name
// tells nothing of another.
func notesOn(entry *seadex.Entry, t *seadex.Torrent) string {
	var own strings.Builder
	others := false
	for line := range strings.Lines(entry.Notes) {
		// "A is a remux+B" is on A, whose subtitles are B's.
		subject := line
		if at := verb.FindStringIndex(line); at != nil {
			subject = line[:at[0]]
		}
		if release.NamesGroup(subject, t.ReleaseGroup) {
			own.WriteString(line)
			continue
		}
		others = others || slices.ContainsFunc(entry.Torrents, func(o seadex.Torrent) bool { return release.NamesGroup(subject, o.ReleaseGroup) })
	}
	if own.Len() == 0 && !others {
		return entry.Notes
	}
	return own.String()
}

// verb ends what a line of notes is on.
var verb = regexp.MustCompile(`\s(?:is|are)\s`)

// classified reads quality and revision from the names of a pack's episodes
// (payload.EpisodeNames), so no bonus beside them votes, however large. A film and any
// other torrent is what its largest files are, in the newest revision of its videos.
func classified(t *seadex.Torrent, notes string, film bool) release.Release {
	reader := release.NewReader(film)
	var names []string
	if !film {
		names = payload.EpisodeNames(t.Files)
	}
	dated := names
	if names == nil {
		names = payload.Names(t.Files)
		for _, f := range payload.Population(t.Files) {
			dated = append(dated, f.Name)
		}
	}
	rel := reader.Classify(&release.Input{
		Names:     names,
		Notes:     notes,
		Group:     t.ReleaseGroup,
		Tracker:   t.Tracker,
		DualAudio: t.DualAudio,
	})
	rel.Revision = newestOf(reader, dated)
	return rel
}

// Labels is [Torrent] without what the file names tell: the group and the
// tracker, for the many places that ask for no more.
func Labels(t *seadex.Torrent) release.Release { return release.Labelled(t.ReleaseGroup, t.Tracker) }

// newestOf is the newest revision among names, unknown when any of them reads
// unknown. Newest, because a group reissuing one fixed episode re-posts the whole
// pack with only that file renamed vN.
func newestOf(reader *release.Reader, names []string) release.Revision {
	revs := make([]release.Revision, len(names))
	for i, name := range names {
		revs[i] = reader.Revision(name)
	}
	return release.NewestRevision(revs...)
}

// NewestRevisions maps each normalized group of rels to the NEWEST revision
// listed for it across them. The caller picks the set: every best of an entry
// for what SeaDex lists, or only the bests that pass its filters.
func NewestRevisions(rels []release.Release) map[string]release.Revision {
	byGroup := make(map[string][]release.Revision)
	for i := range rels {
		group := release.NormalizeGroup(rels[i].Group)
		byGroup[group] = append(byGroup[group], rels[i].Revision)
	}
	out := make(map[string]release.Revision, len(byGroup))
	for group, revs := range byGroup {
		out[group] = release.NewestRevision(revs...)
	}
	return out
}

// FileSizes is the size of every file of torrents, 0 for one SeaDex gives none
// and for a torrent it lists no files of.
func FileSizes(torrents []seadex.Torrent) map[int64]bool {
	sizes := make(map[int64]bool)
	for i := range torrents {
		if len(torrents[i].Files) == 0 {
			sizes[0] = true
		}
		for _, f := range torrents[i].Files {
			sizes[max(f.Length, 0)] = true
		}
	}
	return sizes
}

// EpisodeSpans is the episodes t surely has a good file for: none unless every file
// states its episode once, all in one numbering, and none with a curation warning,
// since it can be the very episode another release was taken for.
func EpisodeSpans(t *seadex.Torrent) []payload.EpisodeSpan {
	episodes := payload.EpisodesOf(t.Files)
	spans, ok := episodes.Spans()
	if !ok || curationWarned(t.Tags) {
		return nil
	}
	counted := 0
	for _, s := range spans {
		if s.Season == payload.AbsoluteSeason {
			counted++
		}
	}
	if counted > 0 && counted < len(spans) {
		return nil
	}
	return spans
}

// curationWarned reports whether SeaDex's curators mark a release broken or
// incomplete.
func curationWarned(tags []string) bool { return tagged(tags, "broken") || tagged(tags, "incomplete") }

func tagged(tags []string, tag string) bool {
	return slices.ContainsFunc(tags, func(t string) bool { return strings.EqualFold(strings.TrimSpace(t), tag) })
}

// Note is what keeps a release from being had, or trusted, as it stands. The words are
// wire.ReleaseNote's.
type Note string

// The notes, in the order a release carries them.
const (
	NoteBroken         Note = "broken"
	NoteIncomplete     Note = "incomplete"
	NoteURLError       Note = "url_error"
	NoteUnknownTracker Note = "unknown_tracker"
	NoteUnobtainable   Note = "unobtainable"
	NoteFiltered       Note = "filtered"
)

// Notes is what the owner is told of t, in the notes' order: filtered says that their
// tags keep it out of the judgement, animeBytes that they use AnimeBytes. A refused
// address stands before unobtainable, which it explains.
func Notes(t *seadex.Torrent, filtered, animeBytes bool) []Note {
	_, refusal := PublishRefusal(t)
	rel := Labels(t)
	var out []Note
	for _, n := range []struct {
		note Note
		on   bool
	}{
		{NoteBroken, tagged(t.Tags, "broken")},
		{NoteIncomplete, tagged(t.Tags, "incomplete")},
		{NoteURLError, refusal == trackerlink.RefusalUnvouchableURL},
		{NoteUnknownTracker, refusal == trackerlink.RefusalUnknownTracker},
		{NoteUnobtainable, !Obtainable(&rel, t, animeBytes)},
		{NoteFiltered, filtered},
	} {
		if n.on {
			out = append(out, n.note)
		}
	}
	return out
}

// --- Shared entry-state verdict rules ---

// EntryFallback classifies an entry that lists no recommended releases.
// Theoretical beats incomplete - the one precedence compare's emptyResult
// and audit's rowQualifier must share.
type EntryFallback int

const (
	// fallbackNone means the entry warrants no fallback classification.
	fallbackNone EntryFallback = iota
	// FallbackTheoretical means the entry names only a theoretical best.
	FallbackTheoretical
	// FallbackIncomplete means the entry is incomplete with nothing recommended.
	FallbackIncomplete
)

// Fallback derives the shared fallback classification for an entry whose
// recommended-release set is empty: a theoretical-best-only entry outranks an
// incomplete one. Both compare (StatusTheoretical/StatusIncomplete) and audit
// (QualifierTheoretical/QualifierIncomplete) map their vocabulary from this
// one precedence, so the two flows cannot silently drift.
func Fallback(entry *seadex.Entry) EntryFallback {
	switch {
	case entry.HasTheoreticalBest():
		return FallbackTheoretical
	case entry.Incomplete:
		return FallbackIncomplete
	}
	return fallbackNone
}
