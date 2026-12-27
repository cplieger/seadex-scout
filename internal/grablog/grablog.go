// Package grablog owns the grab log: one record per release grabbed through
// the web UI, the feed or an arr's own search, and per web UI attempt,
// followed through the arr's download to its import, failure or ignore. It
// owns grabs.log, arr.grab_progress and arr.grab_open. Apply is the only
// writer of grabs.log and arr.grab_progress, and syncOpen the one encoder of
// an arr.grab_open row; every reader asks the derived fields here.
package grablog

import (
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/view"
)

// State is a record's place in the grab lifecycle; StateOf computes it from
// the record's fields.
type State string

// The states.
const (
	Sending        State = "sending"
	Unconfirmed    State = "unconfirmed"
	Grabbed        State = "grabbed"
	Downloading    State = "downloading"
	Downloaded     State = "downloaded"
	ImportBlocked  State = "import_blocked"
	DownloadFailed State = "download_failed"
	NotInQueue     State = "not_in_queue"
	NeverQueued    State = "never_queued"
	Untracked      State = "untracked"
	Imported       State = "imported"
	Failed         State = "failed"
	Ignored        State = "ignored"
	Replaced       State = "replaced"
	Refused        State = "refused"
	NotSeen        State = "not_seen"
)

// States lists every state.
func States() []State {
	return []State{
		Sending, Unconfirmed, Grabbed, Downloading, Downloaded, ImportBlocked, DownloadFailed,
		NotInQueue, NeverQueued, Untracked, Imported, Failed, Ignored, Replaced, Refused, NotSeen,
	}
}

// Source is where a grab came from: the web UI, the arr reading the feed, or
// the arr's own search.
type Source string

// The sources.
const (
	SourceUI   Source = "ui"
	SourceFeed Source = "feed"
	SourceArr  Source = "arr"
)

// Origin is what made the arr grab a HistoryGrab's release, as its history
// record names it.
type Origin string

// The origins. OriginUnknown is a record that names no origin, or one this
// list does not name.
const (
	OriginUnknown     Origin = ""
	OriginInteractive Origin = "interactive" // picked from a release search, as a web UI grab is
	OriginAutomatic   Origin = "automatic"   // RSS sync, an automatic search or a release push
)

// mayJoin reports whether a grab of origin o may be a web UI attempt's: the
// web UI grabs through the arr's release search, and an unknown origin keeps
// the join an arr that names none needs.
func (o Origin) mayJoin() bool { return o == OriginUnknown || o == OriginInteractive }

// Step is a download's step as the arr's queue last listed it.
type Step string

// The steps.
const (
	StepDownloading    Step = "downloading"
	StepDownloaded     Step = "downloaded"
	StepImportBlocked  Step = "import_blocked"
	StepDownloadFailed Step = "download_failed"
)

// Queue is what the good queue reads have said of a record's download: empty
// until one decides, Listed while the newest lists it, Gone once a read
// stopped listing a download an earlier read listed, Never when no read
// listed it within QueueGrace.
type Queue string

// The queue facts.
const (
	QueueListed Queue = "listed"
	QueueGone   Queue = "gone"
	QueueNever  Queue = "never"
)

// End is how a record ended; empty while it has not.
type End string

// The ends: Imported, Failed and Ignored from the arr's history, Replaced by
// a later grab of the same download id, Refused and NotSeen for an attempt.
const (
	EndImported End = "imported"
	EndFailed   End = "failed"
	EndIgnored  End = "ignored"
	EndReplaced End = "replaced"
	EndRefused  End = "refused"
	EndNotSeen  End = "not_seen"
)

// The answer codes Apply reads itself: the arr's 200, and the start
// transaction's answer for a call whose process died.
const (
	AnswerGrabbed     = "grabbed"
	AnswerInterrupted = "interrupted"
)

// CallWindow is how long after its request an attempt with no grab can still
// turn out to have grabbed: the arr's slowest grab call with one qBittorrent
// client, every request on the call's path hanging to its 100-second
// timeout, is 30 min 12 s (Sonarr ManagedHttpDispatcher.cs:70,
// DownloadClientBase.cs:30-42, QBittorrent.cs:167-257).
const CallWindow = 31 * time.Minute

// QueueGrace is how long after the tick that read its grabbed record a grab
// the queue never listed stays in progress: both arrs refresh their tracked
// downloads 5 s after a grab and every minute by default (Sonarr
// DownloadMonitoringService.cs:56, TaskManager.cs:71-75), so a second tick
// is the margin.
const QueueGrace = 2 * time.Minute

// Kept is how long a record is kept from its created_at, in any state.
const Kept = 365 * 24 * time.Hour

// Answer is the grab route's answer to an attempt: its code (AnswerGrabbed,
// a refusal code, outcome_unknown, a failure class or AnswerInterrupted) and,
// where it has one, the classified arr failure it was chosen from.
type Answer struct {
	Code    string
	Failure arrwalk.ArrFailure
}

// Attempt is what only the scout knows of a web UI attempt.
type Attempt struct {
	Verdict    string
	Rejections []string
	BatchID    uint64
	GrabAnyway bool
}

// Record is one grab record. Copy has a zero AniListID when the record joins
// no copy, FeedItem is empty when it joins no feed item, and Episodes is
// empty for a film's grab.
type Record struct {
	CreatedAt        time.Time
	StateAt          time.Time
	AnsweredAt       time.Time
	GrabbedAt        time.Time
	DownloadSeenAt   time.Time
	ImportedAt       time.Time
	EndedAt          time.Time
	EndMessage       string
	Step             Step
	Source           Source
	Arr              string
	FeedItem         string
	Release          string
	Tier             string
	Title            string
	Indexer          string
	GUID             string
	DownloadID       string
	End              End
	Queue            Queue
	Copy             view.Key
	Episodes         []int
	ImportedEpisodes []int
	StepMessage      []string
	Attempt          Attempt
	Answer           Answer
	ID               uint64
	ItemID           int
	Seq              uint64
	Baseline         bool
}

// StateOf returns rec's state by the lifecycle's States table; readers
// outside grablog derive a state only through it.
func StateOf(rec *Record) State {
	return stateOf(rec.End, rec.Source, rec.Answer.Code, !rec.GrabbedAt.IsZero(), rec.DownloadID, rec.Queue, rec.Step)
}

// endStates is the state of a record with each end.
var endStates = map[End]State{
	EndImported: Imported, EndFailed: Failed, EndIgnored: Ignored,
	EndReplaced: Replaced, EndRefused: Refused, EndNotSeen: NotSeen,
}

func stateOf(end End, src Source, answer string, grabbed bool, downloadID string, q Queue, step Step) State {
	if s, ok := endStates[end]; ok {
		return s
	}
	if !grabbed {
		switch {
		case src != SourceUI:
			return Grabbed
		case answer == "":
			return Sending
		case answer == AnswerGrabbed:
			return Grabbed
		}
		return Unconfirmed
	}
	if downloadID == "" {
		return Untracked
	}
	switch q {
	case QueueListed:
		switch step {
		case StepDownloaded:
			return Downloaded
		case StepImportBlocked:
			return ImportBlocked
		case StepDownloadFailed:
			return DownloadFailed
		case StepDownloading:
		}
		return Downloading
	case QueueGone:
		return NotInQueue
	case QueueNever:
		return NeverQueued
	}
	return Grabbed
}

// InProgress reports whether a release in state s may be on its way to the
// download client, or is: while it holds, the copy offers no Grab and Guard
// refuses one.
func InProgress(s State) bool {
	switch s {
	case Sending, Unconfirmed, Grabbed, Downloading, Downloaded, ImportBlocked:
		return true
	case DownloadFailed, NotInQueue, NeverQueued, Untracked, Imported, Failed, Ignored, Replaced, Refused, NotSeen:
	}
	return false
}

// Covered reports whether the arr has finished importing rec's grab by its
// own rule (Sonarr CompletedDownloadService.cs:216-288 VerifyImport): a film
// once any import record arrived (Radarr's allMoviesImported is .Any()); a
// series once every grabbed episode is imported, or once at least as many
// episodes as it grabbed, and one, are imported, inside the grabbed set or
// not.
func Covered(rec *Record) bool {
	return covered(rec.Episodes, rec.ImportedEpisodes, !rec.ImportedAt.IsZero())
}

func covered(episodes, imported []int, importedAt bool) bool {
	if len(episodes) == 0 {
		return importedAt
	}
	if len(imported) >= len(episodes) {
		return true
	}
	for _, e := range episodes {
		if !slices.Contains(imported, e) {
			return false
		}
	}
	return true
}

// Counts returns how many episodes rec's grab named (1 for a film) and how
// many of those the arr has imported; an imported episode outside the
// grabbed set counts for Covered, not here.
func Counts(rec *Record) (episodes, imported int) {
	if len(rec.Episodes) == 0 {
		if rec.ImportedAt.IsZero() {
			return 1, 0
		}
		return 1, 1
	}
	for _, e := range rec.Episodes {
		if slices.Contains(rec.ImportedEpisodes, e) {
			imported++
		}
	}
	return len(rec.Episodes), imported
}
