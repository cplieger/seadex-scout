package arrwalk

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/again"
	"github.com/cplieger/seadex-scout/internal/library"
)

// errNoItemReader is ReadItem's and WalkItems' answer for an arr the walker
// has no by-id reader for: not configured, or its client serves no by-id
// reads (Config).
var errNoItemReader = errors.New("arrwalk: no by-id reader for this arr")

// ErrNoKey is a read's answer for an arr that is turned on and has no usable
// API key (Config.Keyless): nothing was sent.
var ErrNoKey = errors.New("arrwalk: this arr has no usable API key")

func (w *Walker) noReader(arr string) error {
	if slices.Contains(w.keyless, arr) {
		return ErrNoKey
	}
	return errNoItemReader
}

// SonarrItemPass is the pinned Sonarr surface of the by-id reads.
type SonarrItemPass interface {
	SonarrPass
	SeriesByID(ctx context.Context, id int) (sonarr.Series, bool, error)
}

var _ SonarrItemPass = (*sonarr.Pinned)(nil)

// sonarrItemClient opens the pass of one ReadItem or WalkItems call, so a
// series and its episodes come from one Sonarr version.
type sonarrItemClient interface {
	PinItems(ctx context.Context) (SonarrItemPass, error)
}

var _ sonarrItemClient = sonarrPins{}

// radarrItemClient is the Radarr surface of the by-id reads.
type radarrItemClient interface {
	MovieByID(ctx context.Context, id int) (radarr.Movie, bool, error)
	Tags(ctx context.Context) ([]arrapi.Tag, error)
}

var _ radarrItemClient = radarrBound{}

// ItemRef names one arr item: its arr (library.ArrSonarr or library.ArrRadarr)
// and its id in that arr.
type ItemRef struct {
	Arr string
	ID  int
}

// ItemRead is what a single-item walk read of one ref. When Err is set the
// read failed and every other field but Ref is zero.
type ItemRead struct {
	Err  error
	Ref  ItemRef
	Item library.Item // set when Kept
	// Found is false when the arr has no such item (arrapi's by-id found flag).
	Found bool
	// Kept is Found and arr_tags keeps the item.
	Kept bool
}

// ReadItem reads one arr item by id, for the entry open check, as one
// callgate.ReadSource on the arr's binding, sent again when it failed and can
// pass, all its tries within deadline of the first: a series with its episode files and its episode list, the full walk's reads
// for it, or a movie with its file. A failed read of any of them is the
// error, never an item with unknown episode facts. found is false, with a nil
// error, when the arr has no such item. arr_tags does not apply. Every request
// is a GET.
func (w *Walker) ReadItem(ctx context.Context, ref ItemRef, deadline time.Duration) (library.Item, bool, error) {
	switch {
	case ref.Arr == library.ArrSonarr && w.sonarrItems != nil:
		it, found, err := readItem(ctx, w.log, deadline, w.sonarr.Binding(), func(ctx context.Context) (library.Item, bool, error) {
			return w.readSeries(ctx, ref.ID)
		})
		if whole, torn := untorn(err); torn {
			return whole, true, nil
		}
		return it, found, err
	case ref.Arr == library.ArrRadarr && w.radarrItems != nil:
		return readItem(ctx, w.log, deadline, w.radarr.Binding(), func(ctx context.Context) (library.Item, bool, error) {
			m, found, err := w.radarrItems.MovieByID(ctx, ref.ID)
			if err != nil || !found {
				return library.Item{}, false, err
			}
			it, err := w.wholeMovie(&m)
			return it, true, err
		})
	default:
		return library.Item{}, false, w.noReader(ref.Arr)
	}
}

// readItem is read as ReadSource calls it on b, sent again but for a time-out. A person waits
// for it, so a later try has what the first left of deadline.
func readItem(ctx context.Context, log *slog.Logger, deadline time.Duration, b *callgate.Binding, read func(context.Context) (library.Item, bool, error)) (it library.Item, found bool, err error) {
	var end time.Time
	it, err = again.Read(ctx, log, "an arr's title", func(ctx context.Context) (it library.Item, err error) {
		it, found, err = callgate.ReadSource(ctx, deadline, b, func(ctx context.Context) (library.Item, bool, error) {
			if end.IsZero() {
				end, _ = ctx.Deadline() // ReadSource's, from when it has a slot
			}
			ctx, cancel := context.WithDeadline(ctx, end)
			defer cancel()
			return read(ctx)
		})
		if httpclient.CauseOf(err) == httpclient.CauseTimeout {
			err = httpclient.Permanent(err)
		}
		return it, err
	})
	return it, found, err
}

func (w *Walker) readSeries(ctx context.Context, id int) (library.Item, bool, error) {
	pass, err := w.sonarrItems.PinItems(ctx)
	if err != nil {
		return library.Item{}, false, err
	}
	s, found, err := pass.SeriesByID(ctx, id)
	if err != nil || !found {
		return library.Item{}, false, err
	}
	item, err := w.wholeSeries(ctx, pass, &s)
	return item, true, err
}

// wholeSeries is the item of s with its files and its episode list, both read
// through pass, or a *tornError.
func (w *Walker) wholeSeries(ctx context.Context, pass SonarrPass, s *sonarr.Series) (library.Item, error) {
	files, err := pass.EpisodeFiles(ctx, s.ID)
	if err != nil {
		return library.Item{}, err
	}
	episodes, err := pass.Episodes(ctx, s.ID)
	if err != nil {
		return library.Item{}, err
	}
	join := func() library.Item {
		item := w.seriesItem(s, files)
		w.joinEpisodes(s, files, episodes, &item)
		return item
	}
	byID := filesByID(files)
	if slices.ContainsFunc(episodes, func(ep sonarr.Episode) bool { return ep.FileID > 0 && byID[ep.FileID] == nil }) {
		return library.Item{}, &tornError{item: join}
	}
	return join(), nil
}

// tornError is a series with an episode on a file that its file list lacks, as an import
// between the two reads leaves it: both are worth another try. When that is no help, item is
// the series as the two lists have it.
type tornError struct{ item func() library.Item }

func (*tornError) Error() string { return "arrwalk: an episode is on a file that the file list lacks" }

// IsTransient makes it an httpclient.Transient.
func (*tornError) IsTransient() bool { return true }

// untorn is the item of the torn series that err is, false for any other.
func untorn(err error) (library.Item, bool) {
	torn, ok := errors.AsType[*tornError](err)
	if !ok {
		return library.Item{}, false
	}
	return torn.item(), true
}

// WalkItems is the single-item walk of the entry re-check: it reads each ref by
// id and builds its item as the full walk does, arr_tags applied, and returns
// one ItemRead per ref in ref order. Each arr's refs are read in one background
// call on its binding, and its pass and tag list once; a failure in either, or
// the gate's refusal of the call, fails every ref of that arr, and any other
// failure, a failed episode list included, only its own ref. What failed and can
// pass is read again in a further call. Every request is a GET.
func (w *Walker) WalkItems(ctx context.Context, refs []ItemRef) []ItemRead {
	out := make([]ItemRead, len(refs))
	var son, rad []int
	for i, ref := range refs {
		out[i] = ItemRead{Ref: ref}
		switch {
		case ref.Arr == library.ArrSonarr && w.sonarrItems != nil:
			son = append(son, i)
		case ref.Arr == library.ArrRadarr && w.radarrItems != nil:
			rad = append(rad, i)
		default:
			out[i].Err = w.noReader(ref.Arr)
		}
	}
	if len(son) > 0 {
		var b seriesBatch
		walkBatch(ctx, w.log, w.sonarr.Binding(), &itemBatch{out: out, left: son, open: func(ctx context.Context) (err error) {
			if b.pass, err = w.sonarrItems.PinItems(ctx); err != nil {
				return err
			}
			b.include, b.exclude, err = w.resolveTags(ctx, b.pass.Tags)
			return err
		}, read: func(ctx context.Context, r *ItemRead) { w.walkSeries(ctx, &b, r) }})
		for _, i := range son {
			if it, torn := untorn(out[i].Err); torn {
				out[i] = ItemRead{Ref: out[i].Ref, Item: it, Found: true, Kept: true}
			}
		}
	}
	if len(rad) > 0 {
		var tags tagSets
		walkBatch(ctx, w.log, w.radarr.Binding(), &itemBatch{out: out, left: rad, open: func(ctx context.Context) (err error) {
			tags.include, tags.exclude, err = w.resolveTags(ctx, w.radarrItems.Tags)
			return err
		}, read: func(ctx context.Context, r *ItemRead) { w.walkMovie(ctx, &tags, r) }})
	}
	return out
}

// itemBatch is one arr's part of a WalkItems: left are the places in out that open and then
// read have not read yet, or failed to and can again.
type itemBatch struct {
	open   func(context.Context) error
	read   func(context.Context, *ItemRead)
	out    []ItemRead
	left   []int
	opened bool
}

// walkBatch reads b in one background call on bind, and what is left of it in a further
// one. A failure that endsWalk, or one of the call itself, is each unread ref's error.
func walkBatch(ctx context.Context, log *slog.Logger, bind *callgate.Binding, b *itemBatch) {
	_, err := again.Read(ctx, log, "titles of an arr", func(ctx context.Context) (struct{}, error) {
		return struct{}{}, bind.Call(ctx, callgate.Background, b.readLeft)
	})
	if err == nil {
		return
	}
	for _, i := range b.left {
		if b.out[i].Err == nil {
			b.out[i].Err = err
		}
	}
}

// readLeft reads each of b.left. Its error is one that can pass, else the first other.
func (b *itemBatch) readLeft(ctx context.Context) error {
	if !b.opened {
		if err := b.open(ctx); err != nil {
			return err
		}
		b.opened = true
	}
	var failed error
	var lost []int
	for n, i := range b.left {
		b.out[i] = ItemRead{Ref: b.out[i].Ref}
		b.read(ctx, &b.out[i])
		switch err := b.out[i].Err; {
		case ctx.Err() != nil || endsWalk(err):
			b.left = append(lost, b.left[n+1:]...)
			return cmp.Or(err, ctx.Err())
		case httpclient.IsTransient(err):
			lost, failed = append(lost, i), err
		case failed == nil:
			failed = err
		}
	}
	b.left = lost
	return failed
}

// tagSets is one arr's resolved arr_tags for one WalkItems call.
type tagSets struct {
	include, exclude map[int]struct{}
}

type seriesBatch struct {
	pass SonarrItemPass
	tagSets
}

func (w *Walker) walkSeries(ctx context.Context, b *seriesBatch, r *ItemRead) {
	s, found, err := b.pass.SeriesByID(ctx, r.Ref.ID)
	if err != nil || !found {
		r.Err = err
		return
	}
	if !keepByTags(s.Tags, b.include, b.exclude) {
		r.Found = true
		return
	}
	item, err := w.wholeSeries(ctx, b.pass, &s)
	if err != nil {
		r.Err = err
		return
	}
	r.Item, r.Found, r.Kept = item, true, true
}

func (w *Walker) walkMovie(ctx context.Context, tags *tagSets, r *ItemRead) {
	m, found, err := w.radarrItems.MovieByID(ctx, r.Ref.ID)
	if err != nil || !found {
		r.Err = err
		return
	}
	if !keepByTags(m.Tags, tags.include, tags.exclude) {
		r.Found = true
		return
	}
	item, err := w.wholeMovie(&m)
	if err != nil {
		r.Err = err
		return
	}
	r.Item, r.Found, r.Kept = item, true, true
}

// wholeMovie is the item of m, or the full walk's error for one whose file Radarr names and
// does not send.
func (w *Walker) wholeMovie(m *radarr.Movie) (library.Item, error) {
	item := w.movieItem(m)
	if item.Failed {
		return library.Item{}, errNoFilePayload
	}
	return item, nil
}
