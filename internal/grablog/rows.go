package grablog

import (
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// recordRow is a Record as grabs.log keeps it. Its own tagged copy of the
// arr failure keeps a field rename in arrwalk from changing stored bytes.
type recordRow struct {
	Source           string       `json:"source"`
	Arr              string       `json:"arr"`
	FeedItem         string       `json:"feed_item,omitempty"`
	Release          string       `json:"release,omitempty"`
	Tier             string       `json:"tier,omitempty"`
	Title            string       `json:"title,omitempty"`
	Indexer          string       `json:"indexer,omitempty"`
	GUID             string       `json:"guid,omitempty"`
	Verdict          string       `json:"verdict,omitempty"`
	DownloadID       string       `json:"download_id,omitempty"`
	Step             string       `json:"step,omitempty"`
	Queue            string       `json:"queue,omitempty"`
	End              string       `json:"end,omitempty"`
	EndMessage       string       `json:"end_message,omitempty"`
	Episodes         []int        `json:"episodes,omitempty"`
	Rejections       []string     `json:"rejections,omitempty"`
	ImportedEpisodes []int        `json:"imported_episodes,omitempty"`
	StepMessage      []string     `json:"step_message,omitempty"`
	Answer           answerRow    `json:"answer,omitzero"`
	CreatedAt        store.Millis `json:"created_at"`
	ItemID           int          `json:"item_id,omitempty"`
	BatchID          uint64       `json:"batch_id,omitempty"`
	Seq              uint64       `json:"seq"`
	AniListID        int          `json:"al_id,omitempty"`
	StateAt          store.Millis `json:"state_at"`
	AnsweredAt       store.Millis `json:"answered_at,omitempty"`
	GrabbedAt        store.Millis `json:"grabbed_at,omitempty"`
	DownloadSeenAt   store.Millis `json:"download_seen_at,omitempty"`
	ImportedAt       store.Millis `json:"imported_at,omitempty"`
	EndedAt          store.Millis `json:"ended_at,omitempty"`
	GrabAnyway       bool         `json:"grab_anyway,omitempty"`
	Baseline         bool         `json:"baseline,omitempty"`
}

type answerRow struct {
	Code    string     `json:"code"`
	Failure failureRow `json:"failure,omitzero"`
}

type failureRow struct {
	Code       string `json:"code"`
	Reason     string `json:"reason,omitempty"`
	App        string `json:"app,omitempty"`
	Version    string `json:"version,omitempty"`
	Current    string `json:"current,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Cause      string `json:"cause,omitempty"`
	Status     int    `json:"status,omitempty"`
	DeadlineMS int64  `json:"deadline_ms,omitempty"`
	Failed     int    `json:"failed,omitempty"`
	Kept       int    `json:"kept,omitempty"`
	Transient  bool   `json:"transient,omitempty"`
	MayHaveRun bool   `json:"may_have_run,omitempty"`
}

// redactText puts the arr's own words in r through redact before r is
// stored: the end message, the step messages, the rejections and the
// answer's failure. A field the write carries from the stored row goes
// through it too, so every write meets the rule held now.
func (r *recordRow) redactText(redact arrwalk.Redact) {
	r.EndMessage = redact(r.EndMessage)
	r.StepMessage = redact.All(r.StepMessage)
	r.Rejections = redact.All(r.Rejections)
	a := r.Answer.answer()
	a.Failure = a.Failure.Redacted(redact)
	r.Answer = answerRowOf(&a)
}

// Canonicalize sorts the sets: the episode ids, and the arr's texts, which
// the screens show as a list with no order of their own.
func (r *recordRow) Canonicalize() {
	r.Rejections = sortedSet(r.Rejections)
	r.StepMessage = sortedSet(r.StepMessage)
	r.Episodes = sortedSet(r.Episodes)
	r.ImportedEpisodes = sortedSet(r.ImportedEpisodes)
}

func sortedSet[E string | int](xs []E) []E {
	if len(xs) == 0 {
		return nil
	}
	out := slices.Clone(xs)
	slices.Sort(out)
	return slices.Compact(out)
}

func (r *recordRow) state() State {
	return stateOf(End(r.End), Source(r.Source), r.Answer.Code, r.GrabbedAt != 0, r.DownloadID, Queue(r.Queue), Step(r.Step))
}

func (r *recordRow) covered() bool { return covered(r.Episodes, r.ImportedEpisodes, r.ImportedAt != 0) }

// openRow is a record with no end as arr.grab_open keeps it: what the
// lifecycle's matches and the in-progress sets read.
type openRow struct {
	Arr            string       `json:"arr"`
	FeedItem       string       `json:"feed_item,omitempty"`
	GUID           string       `json:"guid,omitempty"`
	DownloadID     string       `json:"download_id,omitempty"`
	State          string       `json:"state"`
	AniListID      int          `json:"al_id,omitempty"`
	ItemID         int          `json:"item_id,omitempty"`
	CreatedAt      store.Millis `json:"created_at"`
	DownloadSeenAt store.Millis `json:"download_seen_at,omitempty"`
}

func (*openRow) Canonicalize() {}

func openOf(r *recordRow) openRow {
	return openRow{
		Arr: r.Arr, FeedItem: r.FeedItem, GUID: r.GUID, DownloadID: r.DownloadID, State: string(r.state()),
		AniListID: r.AniListID, ItemID: r.ItemID, CreatedAt: r.CreatedAt, DownloadSeenAt: r.DownloadSeenAt,
	}
}

// progressRow is a download's whole percentage while the queue lists it.
type progressRow struct {
	Percent int `json:"percent"`
}

func (*progressRow) Canonicalize() {}

func (r *recordRow) record(id uint64) Record {
	rec := Record{
		ID: id, Source: Source(r.Source), Arr: r.Arr, FeedItem: r.FeedItem, Release: r.Release, Tier: r.Tier,
		Title: r.Title, Indexer: r.Indexer, GUID: r.GUID, DownloadID: r.DownloadID, Step: Step(r.Step),
		Queue: Queue(r.Queue), End: End(r.End), EndMessage: r.EndMessage, Answer: r.Answer.answer(),
		Attempt: Attempt{
			Verdict: r.Verdict, Rejections: slices.Clone(r.Rejections), BatchID: r.BatchID, GrabAnyway: r.GrabAnyway,
		},
		Episodes: slices.Clone(r.Episodes), ImportedEpisodes: slices.Clone(r.ImportedEpisodes),
		StepMessage: slices.Clone(r.StepMessage), ItemID: r.ItemID, Seq: r.Seq, Baseline: r.Baseline,
		CreatedAt: timeOf(r.CreatedAt), StateAt: timeOf(r.StateAt), AnsweredAt: timeOf(r.AnsweredAt),
		GrabbedAt: timeOf(r.GrabbedAt), DownloadSeenAt: timeOf(r.DownloadSeenAt),
		ImportedAt: timeOf(r.ImportedAt), EndedAt: timeOf(r.EndedAt),
	}
	if r.AniListID != 0 {
		rec.Copy = view.Key{Arr: r.Arr, AniListID: r.AniListID}
	}
	return rec
}

// answerRowOf is a in its row form.
func answerRowOf(a *Answer) answerRow {
	f := a.Failure
	return answerRow{Code: a.Code, Failure: failureRow{
		Code: string(f.Code), Reason: f.Reason, App: f.App, Version: f.Version, Current: f.Current,
		Detail: f.Detail, Cause: f.Cause, Status: f.Status, DeadlineMS: f.DeadlineMS, Failed: f.Failed,
		Kept: f.Kept, Transient: f.Transient, MayHaveRun: f.MayHaveRun,
	}}
}

func (a *answerRow) answer() Answer {
	f := a.Failure
	return Answer{Code: a.Code, Failure: arrwalk.ArrFailure{
		Code: arrwalk.FailureCode(f.Code), Reason: f.Reason, App: f.App, Version: f.Version, Current: f.Current,
		Detail: f.Detail, Cause: f.Cause, Status: f.Status, DeadlineMS: f.DeadlineMS, Failed: f.Failed,
		Kept: f.Kept, Transient: f.Transient, MayHaveRun: f.MayHaveRun,
	}}
}

func timeOf(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}
