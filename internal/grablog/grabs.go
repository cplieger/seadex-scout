package grablog

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// Source is where a grab came from: the web UI, the arr reading the feed, or
// the arr's own search.
type Source string

// The sources.
const (
	SourceUI   Source = "ui"
	SourceFeed Source = "feed"
	SourceArr  Source = "arr"
)

// Grab is one grab as every screen shows it: an arr's download, with the
// attempt that asked for it when there is one, or an attempt the arr shows
// no grab of. At is when it got into its state, zero for a download older
// than Kept that the arr's queue still lists.
type Grab struct {
	At      time.Time
	Attempt *Attempt
	Source  Source
	ID      string
	Download
	InProgress bool
}

// Grabs are the last week's grabs at one moment, newest first.
type Grabs struct {
	heard map[string]bool
	all   []Grab
}

// Heard reports whether arr answered its last read, so its grabs are known.
func (g *Grabs) Heard(arr string) bool { return g.heard[arr] }

// clockSlack is how far an arr's clock may be off this one's: a grab that
// much older than an attempt still answers it, and one that much older than
// the queue may not be in it yet, since an arr lists a grab in its history
// at once and in its queue some seconds later.
const clockSlack = 2 * time.Minute

// Heard keeps what arr's tick read, nil after a tick that could not read
// it, and reports whether that differs from the tick before.
func (l *Log) Heard(arr string, ds []Download) (changed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	old, read := l.arrs[arr]
	if ds == nil {
		delete(l.arrs, arr)
		return read
	}
	l.arrs[arr] = ds
	return !read || !reflect.DeepEqual(old, ds)
}

// ItemHistory is every download an arr's history knows of its one item.
type ItemHistory struct {
	Downloads []Download
	Item      int
}

// over is ds with h's downloads in place of its item's.
func (h ItemHistory) over(ds []Download) []Download {
	kept := slices.DeleteFunc(slices.Clone(ds), func(d Download) bool { return d.Item == h.Item })
	return append(kept, h.Downloads...)
}

// Read is the grabs as r and the arrs' last answers hold them.
func (l *Log) Read(r *store.ReadTx) (*Grabs, error) { return l.ReadWith(r, nil) }

// ReadWith is Read with whole, by arr, in place of the last week's grabs of
// each one's item. An answer in whole counts also when the arr's last tick
// failed.
func (l *Log) ReadWith(r *store.ReadTx, whole map[string]ItemHistory) (*Grabs, error) {
	attempts, err := store.All(r, scanAttempt, selectAttempts+"order by id desc")
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	arrs := maps.Clone(l.arrs)
	for arr, h := range whole {
		arrs[arr] = h.over(arrs[arr])
	}
	g := Grabs{heard: map[string]bool{}}
	for arr, ds := range arrs {
		g.heard[arr] = true
		for i := range ds {
			g.all = append(g.all, grabOf(arr, &ds[i]))
		}
	}
	now := l.now()
	for i := range attempts {
		a := &attempts[i]
		_, read := arrs[a.Copy.Arr]
		s, inProgress := a.state(now, read)
		if s == Refused || !g.join(a) {
			row := a.grab(s, inProgress)
			if d := g.downloadOf(a); d != nil && s != Refused {
				row.share(d)
			}
			g.all = append(g.all, row)
		}
	}
	slices.SortFunc(g.all, func(a, b Grab) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(b.ID, a.ID)) })
	return &g, nil
}

func grabOf(arr string, d *Download) Grab {
	g := Grab{Download: *d, At: d.At, Source: SourceArr, InProgress: d.inProgress(), ID: arr + "-" + strconv.Itoa(d.RecordID)}
	g.Copy.Arr = arr
	if d.RecordID == 0 {
		g.ID = arr + "-" + d.DownloadID
	}
	if d.FeedItem != "" {
		g.Source = SourceFeed
	}
	return g
}

// join gives a the download its release became, when the arr shows one that
// no newer attempt asked for.
func (g *Grabs) join(a *Attempt) bool {
	i := slices.IndexFunc(g.all, func(d Grab) bool { return d.Attempt == nil && a.became(&d) })
	if i < 0 {
		return false
	}
	d := &g.all[i]
	d.Attempt, d.Source, d.Copy = a, SourceUI, a.Copy
	d.FeedItem, d.Release, d.Tier = a.FeedItem, a.Release, a.Tier
	return true
}

// downloadOf is the download a became though a newer attempt has its row:
// the same torrent grabbed again keeps its download id. It is nil for none.
func (g *Grabs) downloadOf(a *Attempt) *Grab {
	i := slices.IndexFunc(g.all, func(d Grab) bool { return a.became(&d) })
	if i < 0 {
		return nil
	}
	return &g.all[i]
}

// became reports whether d is a grab of a's release made for a or after it.
func (a *Attempt) became(d *Grab) bool {
	return d.Copy.Arr == a.Copy.Arr && fingerprint(d.GUID) == a.Fingerprint && d.GrabbedAt.After(a.RequestedAt.Add(-clockSlack))
}

// share shows on g, an attempt's own row, what became of download d; the
// newer attempt's row is the one in progress.
func (g *Grab) share(d *Grab) {
	g.At, g.GrabbedAt, g.State, g.Percent = d.At, d.GrabbedAt, d.State, d.Percent
	g.Message, g.Messages, g.InProgress = d.Message, d.Messages, false
}

func (a *Attempt) grab(s State, inProgress bool) Grab {
	g := Grab{
		Attempt: a, Source: SourceUI, ID: "attempt-" + strconv.FormatUint(a.ID, 10), InProgress: inProgress, At: a.AnsweredAt,
		State: s, Title: a.Title, Indexer: a.Indexer, FeedItem: a.FeedItem, Release: a.Release, Tier: a.Tier,
		Copy: a.Copy, Item: a.Item,
	}
	if g.At.IsZero() {
		g.At = a.RequestedAt
	}
	return g
}

// Since are the grabs that got into their state after at, newest first.
func (g *Grabs) Since(at time.Time) []Grab {
	i := slices.IndexFunc(g.all, func(x Grab) bool { return !x.At.After(at) })
	if i < 0 {
		return g.all
	}
	return g.all[:i]
}

// OfCopy are copy k's grabs, newest first.
func (g *Grabs) OfCopy(k view.Key) []Grab {
	return g.where(func(x *Grab) bool { return x.Copy == k })
}

func (g *Grabs) where(keep func(*Grab) bool) []Grab {
	var out []Grab
	for i := range g.all {
		if keep(&g.all[i]) {
			out = append(out, g.all[i])
		}
	}
	return out
}

// Current is the grab that speaks for copy k: its newest in progress, else
// its newest; found is false when it has none.
func (g *Grabs) Current(k view.Key) (Grab, bool) { return current(g.OfCopy(k)) }

// ForItem is the grab that speaks for feed item item in arr, by Current's
// rule.
func (g *Grabs) ForItem(item, arr string) (Grab, bool) {
	return current(g.where(func(x *Grab) bool { return x.FeedItem == item && x.Copy.Arr == arr }))
}

func current(of []Grab) (Grab, bool) {
	if len(of) == 0 {
		return Grab{}, false
	}
	return of[max(slices.IndexFunc(of, func(x Grab) bool { return x.InProgress }), 0)], true
}

// ErrInProgress matches Guard's refusal.
var ErrInProgress = errors.New("grablog: a grab of this copy is in progress")

// ErrUnread is Guard's refusal while the copy's arr has not answered: whether
// a grab of the copy is running there, nobody knows.
var ErrUnread = errors.New("grablog: the arr has not answered, so its grabs are not known")

// InProgressError is Guard's refusal: the state of the grab in progress and
// when it got there.
type InProgressError struct {
	At    time.Time
	State State
}

func (e *InProgressError) Error() string {
	return fmt.Sprintf("%v: %s since %s", ErrInProgress, e.State, e.At.Format(time.RFC3339))
}

// Is makes errors.Is(err, ErrInProgress) match.
func (*InProgressError) Is(target error) bool { return target == ErrInProgress }

// Owner maps Guard's refusal to the error code a route answers.
var Owner = &httpwire.Owner{
	Name:      "grablog",
	Sentinels: map[string]error{"ErrInProgress": ErrInProgress, "ErrUnread": ErrUnread},
	Types:     map[string]reflect.Type{"InProgressError": reflect.TypeFor[*InProgressError]()},
	Through:   map[string]string{"InProgressError": "it matches ErrInProgress, whose code it answers"},
	Outside:   map[string]string{"ErrUnread": "the route that sends a grab answers it with the arr's own failure, as the arr watch last stored it"},
	Codes:     []httpwire.OwnerCode{{Err: ErrInProgress, Code: "grab_in_progress"}},
}

// Guard refuses a grab of copy k with an *InProgressError while one is in
// progress, and with ErrUnread while k's arr has not answered; it reads
// inside the caller's transaction.
func (l *Log) Guard(r *store.ReadTx, k view.Key) error {
	g, err := l.Read(r)
	if err != nil {
		return err
	}
	if cur, found := g.Current(k); found && cur.InProgress {
		return &InProgressError{State: cur.State, At: cur.At}
	}
	if !g.Heard(k.Arr) {
		return ErrUnread
	}
	return nil
}
