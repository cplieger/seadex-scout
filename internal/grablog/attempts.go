package grablog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// CallWindow is how long after its request an attempt with no grab can still
// turn out to have grabbed: the arr's slowest grab call with one qBittorrent
// client, every request on the call's path hanging to its 100-second
// timeout, is 30 min 12 s (Sonarr ManagedHttpDispatcher.cs:70,
// DownloadClientBase.cs:30-42, QBittorrent.cs:167-257).
const CallWindow = 31 * time.Minute

// The answers the states read themselves: the arr's 200, a call whose end
// nobody knows, and the start's answer for a call whose process died.
const (
	AnswerGrabbed     = "grabbed"
	AnswerUnknown     = "outcome_unknown"
	AnswerInterrupted = "interrupted"
)

// Answer is the grab route's answer to an attempt: its code (one of the
// above, a refusal's or a failure class) and, where it has one, the
// classified arr failure it was chosen from.
type Answer struct {
	Code    string             `json:"code"`
	Failure arrwalk.ArrFailure `json:"failure,omitzero"`
}

// doubt reports whether the arr may have grabbed for all the answer says.
func (a *Answer) doubt() bool {
	return a.Code == AnswerUnknown || a.Code == AnswerInterrupted || a.Failure.MayHaveRun
}

// refusal reports whether the arr did not take the release.
func (a *Answer) refusal() bool { return a.Code != AnswerGrabbed && !a.doubt() }

// Attempt is one grab the scout sent. Verdict and Rejections are the arr's
// word on the release when it was offered; Answer is nil while none came. GUID
// can be a tracker's link with a passkey in it, so only its fingerprint is
// stored, by which a download is known again.
type Attempt struct {
	RequestedAt time.Time `json:"-"`
	AnsweredAt  time.Time `json:"-"`
	Answer      *Answer   `json:"-"`
	FeedItem    string    `json:"feed_item,omitempty"`
	GUID        string    `json:"-"`
	Fingerprint string    `json:"guid_sha256,omitempty"`
	Title       string    `json:"title"`
	Indexer     string    `json:"indexer,omitempty"`
	Release     string    `json:"release,omitempty"`
	Tier        string    `json:"tier,omitempty"`
	Verdict     string    `json:"verdict,omitempty"`
	Rejections  []string  `json:"rejections,omitempty"`
	Copy        view.Key  `json:"-"`
	ID          uint64    `json:"-"`
	BatchID     uint64    `json:"batch_id,omitempty"`
	Item        int       `json:"item,omitempty"`
	GrabAnyway  bool      `json:"grab_anyway,omitempty"`
}

// Log is the grabs: the one writer of the attempts, and the holder of what
// the arrs last said.
type Log struct {
	arrs   map[string][]Download
	redact arrwalk.Redact
	now    func() time.Time
	wake   chan struct{}
	mu     sync.RWMutex
}

// New returns the grabs on the clock now. The arr's own words in an attempt
// are stored through redact.
func New(redact arrwalk.Redact, now func() time.Time) *Log {
	return &Log{arrs: map[string][]Download{}, redact: redact, now: now, wake: make(chan struct{}, 1)}
}

// fingerprint is guid's SHA-256 in hexadecimal, "" for none.
func fingerprint(guid string) string {
	if guid == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(guid))
	return hex.EncodeToString(sum[:])
}

var topicGrabs = []string{store.TopicGrabs}

// Request stores a, a grab about to be sent, and returns its id. The caller
// asked Guard in the same transaction.
func (l *Log) Request(tx *store.Tx, a *Attempt) (uint64, error) {
	kept := *a
	kept.Rejections, kept.Fingerprint = l.redact.All(a.Rejections), fingerprint(a.GUID)
	id, err := tx.Insert("insert into grab_attempts (arr, al_id, requested_at, body) values (?, ?, ?, ?)",
		a.Copy.Arr, a.Copy.AniListID, store.MillisOf(l.now()), store.JSON(&kept))
	if err != nil {
		return 0, err
	}
	tx.Changed(topicGrabs...)
	tx.Line(slog.LevelInfo, "grab requested", "attempt", id, "arr", a.Copy.Arr, "al_id", a.Copy.AniListID,
		"title", logattr.Text(a.Title), "indexer", logattr.Text(a.Indexer))
	return id, nil
}

// Answer stores the arr's answer to attempt id, and wakes the watch, which
// reads what the arr made of it. An attempt already answered keeps its answer.
func (l *Log) Answer(tx *store.Tx, id uint64, a Answer) error { //nolint:gocritic // hugeParam: a is a copy, so the caller keeps its own words
	a.Failure = a.Failure.Redacted(l.redact)
	n, err := tx.ExecFor(topicGrabs, "update grab_attempts set answer = ?, answered_at = ? where id = ? and answer is null",
		store.JSON(&a), store.MillisOf(l.now()), id)
	if err != nil || n == 0 {
		return err
	}
	level := slog.LevelInfo
	args := []any{"attempt", id, "answer", logattr.Text(a.Code)}
	if a.refusal() {
		level = slog.LevelWarn
	}
	if a.Failure.Code != "" {
		args = append(args, slog.Group("failure", arrwalk.LogAttrs(a.Failure, true)...))
	}
	tx.Line(level, "grab answered", args...)
	tx.AfterCommit(func() {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	})
	return nil
}

// Answered receives after an attempt's answer is stored; several coalesce
// while one is pending. The arr watch is its one reader.
func (l *Log) Answered() <-chan struct{} { return l.wake }

// Interrupt answers every attempt the previous process left open: whether
// the arr took them, nobody knows. The start transaction calls it.
func (l *Log) Interrupt(tx *store.Tx) error {
	_, err := tx.Exec("update grab_attempts set answer = ?, answered_at = ? where answer is null",
		store.JSON(&Answer{Code: AnswerInterrupted}), store.MillisOf(l.now()))
	return err
}

// Prune deletes attempts older than Kept.
var Prune = store.Prune("delete from grab_attempts where id in (select id from grab_attempts where requested_at < ? limit ?)", Kept, store.TopicGrabs)

const selectAttempts = "select id, arr, al_id, requested_at, answered_at, body, answer from grab_attempts "

func scanAttempt(scan store.Scan) (Attempt, error) {
	var a Attempt
	var requested, answered store.Millis
	var id uint64
	var k view.Key
	var answer *string
	err := scan(&id, &k.Arr, &k.AniListID, &requested, &answered, store.JSON(&a), &answer)
	if err != nil {
		return a, err
	}
	a.ID, a.Copy, a.RequestedAt, a.AnsweredAt = id, k, requested.Time(), answered.TimeOrZero()
	if answer != nil {
		err = json.Unmarshal([]byte(*answer), &a.Answer)
	}
	return a, err
}

// LastAttempt is the newest attempt for copy k; found is false for none.
func (*Log) LastAttempt(r *store.ReadTx, k view.Key) (a Attempt, found bool, err error) {
	return store.One(r, scanAttempt, selectAttempts+"where arr = ? and al_id = ? order by id desc limit 1", k.Arr, k.AniListID)
}

// Lapsed reports whether the CallWindow of an attempt ended after from and
// not after to: the clock alone may have changed its state between them.
func (*Log) Lapsed(r *store.ReadTx, from, to time.Time) (bool, error) {
	return store.Value[bool](r, "select exists (select 1 from grab_attempts where requested_at > ? and requested_at <= ?)",
		store.MillisOf(from.Add(-CallWindow)), store.MillisOf(to.Add(-CallWindow)))
}

// state is a's own state at now, for an attempt the arr shows no grab of;
// read is whether the arr's history is known.
func (a *Attempt) state(now time.Time, read bool) (s State, inProgress bool) {
	open := now.Sub(a.RequestedAt) < CallWindow
	switch {
	case a.Answer != nil && a.Answer.refusal():
		return Refused, false
	case !open && read:
		return NotSeen, false
	case a.Answer == nil:
		return Sending, open
	case a.Answer.Code == AnswerGrabbed:
		return Grabbed, open
	}
	return Unconfirmed, open
}
