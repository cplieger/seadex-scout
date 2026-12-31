package grablog

import (
	"cmp"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/seadex-scout/internal/view"
)

// Source is where a grab came from: the arr reading the feed, or the arr's own
// search.
type Source string

// The sources.
const (
	SourceFeed Source = "feed"
	SourceArr  Source = "arr"
)

// Grab is one grab as every screen shows it. At is when it got into its state,
// zero for a download older than Kept that the arr's queue still lists.
type Grab struct {
	At     time.Time
	Source Source
	ID     string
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

// clockSlack is how far an arr's clock may be off this one's: a grab that much
// older than the queue may not be in it yet, since an arr lists a grab in its
// history at once and in its queue some seconds later.
const clockSlack = 2 * time.Minute

// Log holds what the arrs last said of their grabs.
type Log struct {
	arrs map[string][]Download
	mu   sync.RWMutex
}

// New returns a log that heard no arr yet.
func New() *Log { return &Log{arrs: map[string][]Download{}} }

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

// Read is the grabs as the arrs' last answers hold them.
func (l *Log) Read() *Grabs { return l.ReadWith(nil) }

// ReadWith is Read with whole, by arr, in place of the last week's grabs of
// each one's item. An answer in whole counts also when the arr's last tick
// failed.
func (l *Log) ReadWith(whole map[string]ItemHistory) *Grabs {
	l.mu.RLock()
	arrs := maps.Clone(l.arrs)
	l.mu.RUnlock()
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
	slices.SortFunc(g.all, func(a, b Grab) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(b.ID, a.ID)) })
	return &g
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
