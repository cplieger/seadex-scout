package grablog

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Delta is one event of the grab lifecycle, the only input of Apply. The
// events are numbered G1 to G12 on the delta types below (G11 writes no grab
// record, so it has none), and that name is the event attribute of the
// record's log line.
type Delta interface{ event() string }

// Request is G1: the grab route's new web UI attempt, after the copy's
// version check and Guard in the same transaction.
type Request struct {
	Copy     view.Key
	FeedItem string
	Release  string
	Tier     string
	Title    string
	Indexer  string
	GUID     string
	Attempt  Attempt
	ItemID   int
}

// Answered is G2, G3 or G4, the grab route's answer to record ID: code
// AnswerGrabbed is G2, an answer whose failure may have run is G4, and every
// other answer G3.
type Answered struct {
	Answer Answer
	ID     uint64
}

// Interrupted is G5, the start transaction's: every sending record's call
// died with its process. A sending record that does not decode is left as
// it is.
type Interrupted struct{}

// HistoryGrab is G6, one grabbed history record of Arr: Date is the arr's, and
// TickStart the start of the watch's tick that read it. Copy and FeedItem
// are the joins the watch found, and Episode is 0 for a film. FirstRead
// marks the arr's first read, whose new records are baseline. Only an
// interactive or unknown Origin may join a web UI attempt (G6a).
type HistoryGrab struct {
	Date       time.Time
	TickStart  time.Time
	FeedItem   string
	Arr        string
	GUID       string
	DownloadID string
	Release    string
	Tier       string
	Title      string
	Indexer    string
	Origin     Origin
	Copy       view.Key
	Episode    int
	ItemID     int
	FirstRead  bool
}

// HistoryEnd is G7, an end record of Arr's history for DownloadID: End is
// EndImported for downloadFolderImported (one per imported episode, Episode
// 0 for a film), EndFailed for downloadFailed, EndIgnored for
// downloadIgnored.
type HistoryEnd struct {
	Date       time.Time
	Arr        string
	DownloadID string
	Message    string
	End        End
	Episode    int
	FirstRead  bool
}

// Listed is G8, a good queue read listing DownloadID with the arr's
// trackedDownloadState Tracked.
type Listed struct {
	Arr        string
	DownloadID string
	Tracked    string
	Messages   []string
	Size       int64
	SizeLeft   int64
	FirstRead  bool
}

// QueueRead is G9, a good queue read of Arr that started at Start and listed
// exactly the download ids in Listed.
type QueueRead struct {
	Start     time.Time
	Arr       string
	Listed    []string
	FirstRead bool
}

// Window is G10, a good history read of Arr that started at Start.
type Window struct {
	Start time.Time
	Arr   string
}

// pruned is G12, which only Prune builds.
type pruned struct {
	before time.Time
	more   bool
}

func (Request) event() string     { return "G1" }
func (Answered) event() string    { return "G2-G4" }
func (Interrupted) event() string { return "G5" }
func (HistoryGrab) event() string { return "G6" }
func (HistoryEnd) event() string  { return "G7" }
func (Listed) event() string      { return "G8" }
func (QueueRead) event() string   { return "G9" }
func (Window) event() string      { return "G10" }
func (*pruned) event() string     { return "G12" }

// sameGrab bounds the dates of one grab's per-episode history records,
// inserted one after another in one handler (Sonarr HistoryService.cs:146-195).
const sameGrab = 5 * time.Second

// pruneBatch is the most records one G12 removes.
const pruneBatch = 1000

// Apply applies d by the lifecycle's Events table inside tx and returns the
// id of the record G1 or G6c created (0 for every other event). It is the
// only writer of grabs.log and arr.grab_progress; a delta from a state its
// event does not name changes nothing and logs WARN. A write that changes a
// record's state stamps a new seq and state_at and clears baseline unless
// the change keeps it; an end or a queue that no longer lists the download
// drops its percentage. A G2, G3 or G4 signals Answered once tx commits.
func (t *Tables) Apply(tx *store.Tx, d Delta) (uint64, error) {
	changes, err := t.changes(tx, d)
	if err != nil {
		return 0, err
	}
	var created uint64
	answered := false
	for i := range changes {
		c := &changes[i]
		if err := t.put(tx, c); err != nil {
			return 0, err
		}
		switch c.event {
		case "G1", "G6c":
			created = c.id
		case "G2", "G3", "G4":
			answered = true
		}
	}
	if answered {
		tx.AfterCommit(t.signalAnswered)
	}
	return created, nil
}

// put writes c, giving a new record the log's next id; only Apply calls it.
func (t *Tables) put(tx *store.Tx, c *change) error {
	if c.remove {
		if _, err := t.log.Delete(tx.Tx, c.id); err != nil {
			return err
		}
		if err := t.putProgress(tx, c, ""); err != nil {
			return err
		}
		return t.syncOpen(tx, c.id, nil)
	}
	if c.id == 0 {
		id, err := t.log.NextID(tx.Tx)
		if err != nil {
			return err
		}
		c.id = id
	}
	to := c.row.state()
	if err := t.stamp(tx, c, to); err != nil {
		return err
	}
	c.row.redactText(t.redact)
	if err := t.log.Put(tx.Tx, c.id, &c.row); err != nil {
		return err
	}
	if err := t.syncOpen(tx, c.id, &c.row); err != nil {
		return err
	}
	if err := t.putProgress(tx, c, to); err != nil {
		return err
	}
	if to != c.from {
		t.line(tx, c, to)
	}
	return nil
}

// putProgress drops c's percentage when c removes its record or moves it to
// an end or out of the queue, then stores the one c carries.
func (t *Tables) putProgress(tx *store.Tx, c *change, to State) error {
	if c.remove || (to != c.from && (c.row.End != "" || c.row.Queue != string(QueueListed))) {
		if _, err := t.progress.Delete(tx.Tx, c.id); err != nil {
			return err
		}
	}
	if c.percent == nil {
		return nil
	}
	cur, found, err := t.progress.Get(tx.Read(), c.id)
	if err != nil || (found && cur.Percent == *c.percent) {
		return err
	}
	return t.progress.Put(tx.Tx, c.id, &progressRow{Percent: *c.percent})
}

// changes plans d's writes, each read from the store before any of them is
// written: no two of one delta's changes name the same record.
func (t *Tables) changes(tx *store.Tx, d Delta) ([]change, error) {
	switch d := d.(type) {
	case Request:
		return t.request(&d), nil
	case Answered:
		return t.answered(tx, &d)
	case Interrupted:
		return t.interrupted(tx)
	case HistoryGrab:
		return t.grabbed(tx, &d)
	case HistoryEnd:
		return t.historyEnd(tx, &d)
	case Listed:
		return t.listed(tx, &d)
	case QueueRead:
		return t.queueRead(tx, &d)
	case Window:
		return t.window(tx, &d)
	case *pruned:
		return t.prune(tx, d)
	}
	return nil, fmt.Errorf("grablog: unknown delta %T", d)
}

// change is one record write: from is its state before ("" for a new
// record, whose id 0 Apply replaces with the log's next), keep holds
// baseline through a state change (the first read's own deltas), percent
// is the queue's percentage to store, and remove deletes the record (G12).
type change struct {
	percent *int
	from    State
	event   string
	row     recordRow
	id      uint64
	keep    bool
	remove  bool
}

func (t *Tables) stamp(tx *store.Tx, c *change, to State) error {
	if to == c.from {
		return nil
	}
	seq, err := tx.Seq()
	if err != nil {
		return err
	}
	c.row.Seq, c.row.StateAt = seq, store.MillisOf(t.now())
	if !c.keep {
		c.row.Baseline = false
	}
	return nil
}

func (t *Tables) line(tx *store.Tx, c *change, to State) {
	msg := "grab state"
	switch c.event {
	case "G1":
		msg = "grab requested"
	case "G2", "G3", "G4":
		msg = "grab answered"
	}
	level := slog.LevelInfo
	switch to {
	case DownloadFailed, NotInQueue, Failed, Refused, NotSeen:
		level = slog.LevelWarn
	case Sending, Unconfirmed, Grabbed, Downloading, Downloaded, ImportBlocked, NeverQueued, Untracked, Imported, Ignored, Replaced:
	}
	args := []any{
		"record", c.id, "source", c.row.Source, "arr", c.row.Arr, "al_id", c.row.AniListID,
		"title", logattr.Text(c.row.Title), "indexer", logattr.Text(c.row.Indexer), "event", c.event, "state", string(to),
	}
	if c.row.Answer.Code != "" {
		args = append(args, "answer", c.row.Answer.Code)
		if f := c.row.Answer.answer().Failure; f.Code != "" {
			args = append(args, arrwalk.LogAttrs(f, true)...)
		}
	}
	tx.Line(level, msg, args...)
}

func misapplied(tx *store.Tx, id uint64, event string, s State) {
	tx.Line(slog.LevelWarn, "grab delta from a state its event does not name", "record", id, "event", event, "state", string(s))
}

func (t *Tables) request(d *Request) []change {
	now := store.MillisOf(t.now())
	return []change{{event: "G1", row: recordRow{
		Source: string(SourceUI), Arr: d.Copy.Arr, AniListID: d.Copy.AniListID, ItemID: d.ItemID,
		FeedItem: d.FeedItem, Release: d.Release, Tier: d.Tier, Title: d.Title, Indexer: d.Indexer, GUID: d.GUID,
		Verdict: d.Attempt.Verdict, Rejections: d.Attempt.Rejections, BatchID: d.Attempt.BatchID,
		GrabAnyway: d.Attempt.GrabAnyway, CreatedAt: now,
	}}}
}

func (t *Tables) answered(tx *store.Tx, d *Answered) ([]change, error) {
	row, found, err := t.log.Get(tx.Read(), d.ID)
	if err != nil {
		return nil, err
	}
	event := "G3"
	switch {
	case d.Answer.Code == AnswerGrabbed:
		event = "G2"
	case d.Answer.Failure.MayHaveRun:
		event = "G4"
	}
	if !found {
		misapplied(tx, d.ID, event, "")
		return nil, nil
	}
	from := row.state()
	joined := row.GrabbedAt != 0
	if row.Source != string(SourceUI) || row.Answer.Code != "" || (!joined && from != Sending) {
		misapplied(tx, d.ID, event, from)
		return nil, nil
	}
	now := store.MillisOf(t.now())
	row.Answer, row.AnsweredAt = answerRowOf(&d.Answer), now
	if event == "G3" && !joined {
		row.End, row.EndedAt = string(EndRefused), now
	}
	return []change{{id: d.ID, from: from, event: event, row: row}}, nil
}

func (t *Tables) interrupted(tx *store.Tx) ([]change, error) {
	var sending []uint64
	err := t.open.Scan(tx.Read(), bolttable.Range{}, func(id uint64, o *openRow) (bool, error) {
		if State(o.State) == Sending {
			sending = append(sending, id)
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	now := store.MillisOf(t.now())
	var out []change
	_, err = t.eachRecord(tx.Read(), sending, func(id uint64, row *recordRow) (bool, error) {
		if row == nil || row.state() != Sending {
			return true, nil
		}
		row.Answer, row.AnsweredAt = answerRow{Code: AnswerInterrupted}, now
		out = append(out, change{id: id, from: Sending, event: "G5", row: *row})
		return true, nil
	})
	return out, err
}

// entries returns the row ids of ix under rg.
func entries[V any](r *bolttable.ReadTx, ix *bolttable.Index[uint64, V], rg bolttable.Range) ([]uint64, error) { //nolint:gocritic // hugeParam: callers build a Range inline
	var ids []uint64
	err := ix.Scan(r, rg, func(_ []byte, id uint64, _ []byte) (bool, error) {
		ids = append(ids, id)
		return true, nil
	})
	return ids, err
}

// read is the one per-record step of every walk over many records. A record
// that does not decode comes back skipped, never as an error, so it fails
// no walk and counts toward no limit, and the first meeting in this process
// logs one ERROR naming it. row is nil when grabs.log does not hold id or
// read skipped it.
func (t *Tables) read(r *bolttable.ReadTx, id uint64) (row *recordRow, skipped bool, err error) {
	v, found, err := t.log.Get(r, id)
	if errors.Is(err, bolttable.ErrCorrupt) {
		if _, seen := t.corrupt.LoadOrStore(id, true); !seen {
			slog.Error("grab record does not decode", "table", store.GrabsLog.Namespace.Name+"."+store.GrabsLog.Name, "record", id, "error", err)
		}
		return nil, true, nil
	}
	if err != nil || !found {
		return nil, false, err
	}
	return &v, false, nil
}

// eachRecord calls fn with each record of ids in order through read, row
// nil for an id grabs.log does not hold, until fn returns false. skipped
// holds the ids read skipped, which never reach fn.
func (t *Tables) eachRecord(r *bolttable.ReadTx, ids []uint64, fn func(id uint64, row *recordRow) (bool, error)) (skipped []uint64, err error) {
	for _, id := range ids {
		row, skip, err := t.read(r, id)
		if err != nil {
			return skipped, err
		}
		if skip {
			skipped = append(skipped, id)
			continue
		}
		if more, err := fn(id, row); err != nil || !more {
			return skipped, err
		}
	}
	return skipped, nil
}

type loaded struct {
	row recordRow
	id  uint64
}

// load reads the open records ids names; skipped holds the ids of those that
// do not decode.
func (t *Tables) load(r *bolttable.ReadTx, ids []uint64) (rows []loaded, skipped []uint64, err error) {
	rows = make([]loaded, 0, len(ids))
	skipped, err = t.eachRecord(r, ids, func(id uint64, row *recordRow) (bool, error) {
		if row == nil {
			return false, fmt.Errorf("grablog: arr.grab_open names record %d, which grabs.log does not hold", id)
		}
		rows = append(rows, loaded{id: id, row: *row})
		return true, nil
	})
	return rows, skipped, err
}

func (t *Tables) liveDownload(r *bolttable.ReadTx, arr, id string) (rows []loaded, skipped []uint64, err error) {
	ids, err := entries(r, t.byDownloadLive, bolttable.Exact(downloadKey(arr, id)))
	if err != nil {
		return nil, nil, err
	}
	return t.load(r, ids)
}

// heldInProgress reports whether any of skipped, records that do not
// decode, keeps an arr.grab_open row in progress. Such a record may be the
// match an event is looking for, and a new record beside it would be a
// second live record of one grab, so the event applies nothing.
func (t *Tables) heldInProgress(r *bolttable.ReadTx, skipped []uint64) (bool, error) {
	for _, id := range skipped {
		o, found, err := t.open.Get(r, id)
		if err != nil {
			return false, err
		}
		if found && InProgress(State(o.State)) {
			return true, nil
		}
	}
	return false, nil
}

// grabbed plans G6, the first that matches of G6b, G6a and G6c. A readable
// match takes d; past that, a step whose set holds a record that does not
// decode and is held in progress applies nothing (heldInProgress). The rows
// replace ends carry d's download id, which by_guid_live never holds, so no
// two changes name one record.
func (t *Tables) grabbed(tx *store.Tx, d *HistoryGrab) ([]change, error) {
	r := tx.Read()
	live, c, stop, err := t.downloadMatch(r, d)
	if err != nil || stop {
		return c, err
	}
	guid, err := entries(r, t.byGUIDLive, bolttable.Exact(guidKey(d.Arr, d.GUID)))
	if err != nil {
		return nil, err
	}
	attempts, skipped, err := t.load(r, guid)
	if err != nil {
		return nil, err
	}
	if d.DownloadID == "" {
		if ch, found := anotherEpisode(d, attempts); found {
			return []change{ch}, nil
		}
	}
	out := replace(d, live)
	if a := oldestAttempt(attempts); a != nil && d.Origin.mayJoin() {
		return append(out, t.join(d, a)), nil
	}
	if held, err := t.heldInProgress(r, skipped); err != nil || held {
		return nil, err
	}
	return append(out, t.newGrab(d)), nil
}

// downloadMatch is G6b over d's download id, when d has one. stop is true
// when d stops there: a readable row in progress takes it (c), or a record
// that does not decode is held in progress. live is the readable live rows
// of the download, which replace reads.
func (t *Tables) downloadMatch(r *bolttable.ReadTx, d *HistoryGrab) (live []loaded, c []change, stop bool, err error) {
	if d.DownloadID == "" {
		return nil, nil, false, nil
	}
	live, skipped, err := t.liveDownload(r, d.Arr, d.DownloadID)
	if err != nil {
		return nil, nil, true, err
	}
	if ch, found := anotherEpisode(d, live); found {
		return live, []change{ch}, true, nil
	}
	stop, err = t.heldInProgress(r, skipped)
	return live, nil, stop, err
}

// oldestAttempt is G6a's match in attempts, the live rows of one guid: the
// oldest web UI attempt with no grab, nil when there is none.
func oldestAttempt(attempts []loaded) *loaded {
	for i := range attempts {
		if a := &attempts[i]; a.row.Source == string(SourceUI) && a.row.GrabbedAt == 0 {
			return a
		}
	}
	return nil
}

// anotherEpisode is G6b over rows, the live rows of d's download id, or of
// its guid when d has none: d is another episode's record of a grab already
// recorded. With a download id, the newest row in progress; with none, the
// newest grabbed row within sameGrab of d's date.
func anotherEpisode(d *HistoryGrab, rows []loaded) (change, bool) {
	at := store.MillisOf(d.Date)
	for i := len(rows) - 1; i >= 0; i-- {
		l := &rows[i]
		ok := InProgress(l.row.state())
		if d.DownloadID == "" {
			ok = l.row.GrabbedAt != 0 && absMillis(at-l.row.GrabbedAt) <= store.Millis(sameGrab.Milliseconds())
		}
		if !ok {
			continue
		}
		from := l.row.state()
		if d.Episode != 0 && !slices.Contains(l.row.Episodes, d.Episode) {
			l.row.Episodes = append(slices.Clone(l.row.Episodes), d.Episode)
		}
		return change{id: l.id, from: from, event: "G6b", row: l.row, keep: d.FirstRead}, true
	}
	return change{}, false
}

func absMillis(m store.Millis) store.Millis {
	if m < 0 {
		return -m
	}
	return m
}

// replace ends replaced every row of live, the readable live rows of d's
// download id, that is not in progress: the later grab now speaks for that
// download. A record that does not decode is left as it is.
func replace(d *HistoryGrab, live []loaded) []change {
	var out []change
	for i := range live {
		l := &live[i]
		from := l.row.state()
		if InProgress(from) {
			continue
		}
		l.row.End, l.row.EndedAt = string(EndReplaced), store.MillisOf(d.Date)
		out = append(out, change{id: l.id, from: from, event: "G6", row: l.row, keep: d.FirstRead})
	}
	return out
}

func setGrab(row *recordRow, d *HistoryGrab) {
	row.GrabbedAt, row.DownloadID, row.DownloadSeenAt = store.MillisOf(d.Date), d.DownloadID, store.MillisOf(d.TickStart)
	if d.ItemID != 0 {
		row.ItemID = d.ItemID
	}
	if d.Episode != 0 {
		row.Episodes = []int{d.Episode}
	}
}

// join is G6a: d lands on the oldest web UI attempt of its guid with no grab.
func (*Tables) join(d *HistoryGrab, a *loaded) change {
	from := a.row.state()
	setGrab(&a.row, d)
	return change{id: a.id, from: from, event: "G6a", row: a.row, keep: d.FirstRead}
}

// newGrab is G6c: a feed record when d joins a feed item, else an arr record.
func (t *Tables) newGrab(d *HistoryGrab) change {
	src := SourceArr
	if d.FeedItem != "" {
		src = SourceFeed
	}
	row := recordRow{
		Source: string(src), Arr: d.Arr, AniListID: d.Copy.AniListID, FeedItem: d.FeedItem, Release: d.Release,
		Tier: d.Tier, Title: d.Title, Indexer: d.Indexer, GUID: d.GUID, CreatedAt: store.MillisOf(t.now()),
		Baseline: d.FirstRead,
	}
	setGrab(&row, d)
	return change{event: "G6c", row: row, keep: d.FirstRead}
}

func (t *Tables) historyEnd(tx *store.Tx, d *HistoryEnd) ([]change, error) {
	switch d.End {
	case EndImported, EndFailed, EndIgnored:
	default:
		return nil, fmt.Errorf("grablog: a history end is imported, failed or ignored, not %q", d.End)
	}
	if d.DownloadID == "" {
		return nil, nil
	}
	rows, _, err := t.liveDownload(tx.Read(), d.Arr, d.DownloadID)
	if err != nil {
		return nil, err
	}
	at := store.MillisOf(d.Date)
	out := make([]change, 0, len(rows))
	for i := range rows {
		l := &rows[i]
		from := l.row.state()
		if d.End == EndImported {
			if d.Episode != 0 && !slices.Contains(l.row.ImportedEpisodes, d.Episode) {
				l.row.ImportedEpisodes = append(slices.Clone(l.row.ImportedEpisodes), d.Episode)
			}
			l.row.ImportedAt = at
		}
		if d.End != EndImported || l.row.covered() {
			l.row.End, l.row.EndedAt, l.row.EndMessage = string(d.End), at, d.Message
		}
		out = append(out, change{id: l.id, from: from, event: "G7", row: l.row, keep: d.FirstRead})
	}
	return out, nil
}

// stepOf maps the arr's trackedDownloadState to a step; ok is false for a
// state whose history record ends the grab (imported, ignored) or that no
// step names.
func stepOf(tracked string) (s Step, ok, known bool) {
	switch tracked {
	case "downloading":
		return StepDownloading, true, true
	case "importPending", "importing":
		return StepDownloaded, true, true
	case "importBlocked":
		return StepImportBlocked, true, true
	case "failedPending", "failed":
		return StepDownloadFailed, true, true
	case "imported", "ignored":
		return "", false, true
	}
	return "", false, false
}

func (t *Tables) listed(tx *store.Tx, d *Listed) ([]change, error) {
	step, ok, known := stepOf(d.Tracked)
	if !known {
		if _, seen := t.warned.LoadOrStore(d.Tracked, true); !seen {
			tx.Line(slog.LevelWarn, "grab queue state unknown", "arr", d.Arr, "tracked_download_state", logattr.Text(d.Tracked))
		}
		return nil, nil
	}
	if !ok || d.DownloadID == "" {
		return nil, nil
	}
	rows, _, err := t.liveDownload(tx.Read(), d.Arr, d.DownloadID)
	if err != nil {
		return nil, err
	}
	pct := percent(d.Size, d.SizeLeft)
	out := make([]change, 0, len(rows))
	for i := range rows {
		l := &rows[i]
		from := l.row.state()
		l.row.Step, l.row.Queue = string(step), string(QueueListed)
		l.row.StepMessage = nil
		if step == StepImportBlocked || step == StepDownloadFailed {
			l.row.StepMessage = d.Messages
		}
		out = append(out, change{id: l.id, from: from, event: "G8", row: l.row, keep: d.FirstRead, percent: pct})
	}
	return out, nil
}

// percent is 1 − left / size as a whole percentage, rounded down; nil for a
// size of 0, which stores none.
func percent(size, left int64) *int {
	if size <= 0 {
		return nil
	}
	pct := int(min(max((size-left)*100/size, 0), 100))
	return &pct
}

func (t *Tables) queueRead(tx *store.Tx, d *QueueRead) ([]change, error) {
	ids, err := entries(tx.Read(), t.byDownloadLive, bolttable.Range{Prefix: arrPrefix(d.Arr)})
	if err != nil {
		return nil, err
	}
	rows, _, err := t.load(tx.Read(), ids)
	if err != nil {
		return nil, err
	}
	var out []change
	for i := range rows {
		l := &rows[i]
		if slices.Contains(d.Listed, l.row.DownloadID) {
			continue
		}
		from := l.row.state()
		switch from {
		case Downloading, Downloaded, ImportBlocked, DownloadFailed:
			l.row.Queue = string(QueueGone)
		case Grabbed:
			graced := d.Start.Before(timeOf(l.row.DownloadSeenAt).Add(QueueGrace))
			if graced && (!d.FirstRead || !l.row.Baseline) {
				continue
			}
			l.row.Queue = string(QueueNever)
		default:
			continue
		}
		out = append(out, change{id: l.id, from: from, event: "G9", row: l.row, keep: d.FirstRead})
	}
	return out, nil
}

func (t *Tables) window(tx *store.Tx, d *Window) ([]change, error) {
	ids, err := entries(tx.Read(), t.byGUIDLive, bolttable.Range{Prefix: arrPrefix(d.Arr)})
	if err != nil {
		return nil, err
	}
	rows, _, err := t.load(tx.Read(), ids)
	if err != nil {
		return nil, err
	}
	var out []change
	for i := range rows {
		l := &rows[i]
		if l.row.Source != string(SourceUI) || l.row.GrabbedAt != 0 {
			continue
		}
		if d.Start.Before(timeOf(l.row.CreatedAt).Add(CallWindow)) {
			continue
		}
		from := l.row.state()
		l.row.End, l.row.EndedAt = string(EndNotSeen), store.MillisOf(d.Start)
		out = append(out, change{id: l.id, from: from, event: "G10", row: l.row})
	}
	return out, nil
}

func (t *Tables) prune(tx *store.Tx, d *pruned) ([]change, error) {
	cutoff := store.MillisOf(d.before)
	if cutoff <= 0 {
		return nil, nil
	}
	r := tx.Read()
	var out []change
	err := t.byTime.Scan(r, bolttable.Range{To: appendTime(nil, cutoff+1)}, func(_ []byte, id uint64, _ []byte) (bool, error) {
		row, _, err := t.read(r, id)
		if err != nil {
			return false, err
		}
		if row == nil {
			return true, nil
		}
		if len(out) == pruneBatch {
			d.more = true
			return false, nil
		}
		out = append(out, change{id: id, event: "G12", remove: true})
		return true, nil
	})
	return out, err
}

// Prune is grabs.log's retention function, G12: it removes up to 1,000
// records whose created_at is Kept or more before now, in any state, with
// their percentage and grab_open row. A record that does not decode is
// kept: bolttable's delete decodes the stored row to find its index
// entries, and returns ErrCorrupt when that decode fails.
func (t *Tables) Prune(tx *store.Tx, now time.Time) (more bool, err error) {
	d := &pruned{before: now.Add(-Kept)}
	_, err = t.Apply(tx, d)
	return d.more, err
}

// RebuildOpen rewrites arr.grab_open from grabs.log through syncOpen: every
// stored row and every record with no end. It runs only as a store.Start
// closer, before any event reads the sets, so a release that changes how a
// state maps from a record's fields leaves no stale row. A record that does
// not decode keeps its row, so its copy's Current and Guard fail while no
// newer record of the copy is in progress; the rest of the start
// transaction goes on.
func (t *Tables) RebuildOpen(tx *store.Tx) error {
	open := map[uint64]bool{}
	err := t.open.Scan(tx.Read(), bolttable.Range{}, func(id uint64, _ *openRow) (bool, error) {
		open[id] = true
		return true, nil
	})
	if err != nil {
		return err
	}
	ids := maps.Clone(open)
	// A table scan stops at the first row that does not decode; the index
	// scan reads keys only.
	logged, err := entries(tx.Read(), t.byTime, bolttable.Range{})
	if err != nil {
		return err
	}
	for _, id := range logged {
		ids[id] = true
	}
	_, err = t.eachRecord(tx.Read(), slices.Sorted(maps.Keys(ids)), func(id uint64, row *recordRow) (bool, error) {
		if row != nil && row.End != "" && !open[id] {
			return true, nil
		}
		return true, t.syncOpen(tx, id, row)
	})
	return err
}
