package arrwalk

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/seadex-scout/internal/library"
)

// ErrNoItemReader is ReadItem's and WalkItems' answer for an arr the walker
// has no by-id reader for: not configured, or its client serves no by-id
// reads (Config).
var ErrNoItemReader = errors.New("arrwalk: no by-id reader for this arr")

// ErrNoKey is a read's answer for an arr that is turned on and has no usable
// API key (Config.Keyless): nothing was sent.
var ErrNoKey = errors.New("arrwalk: this arr has no usable API key")

func (w *Walker) noReader(arr string) error {
	if slices.Contains(w.keyless, arr) {
		return ErrNoKey
	}
	return ErrNoItemReader
}

// SonarrItemPass is the pinned Sonarr surface of the by-id reads.
type SonarrItemPass interface {
	SonarrPass
	SeriesByID(ctx context.Context, id int) (sonarr.Series, bool, error)
}

var _ SonarrItemPass = (*sonarr.Pinned)(nil)

// SonarrItemClient opens the pass of one ReadItem or WalkItems call, so a
// series and its episodes come from one Sonarr version.
type SonarrItemClient interface {
	PinItems(ctx context.Context) (SonarrItemPass, error)
}

var _ SonarrItemClient = sonarrPins{}

// RadarrItemClient is the Radarr surface of the by-id reads.
type RadarrItemClient interface {
	MovieByID(ctx context.Context, id int) (radarr.Movie, bool, error)
	Tags(ctx context.Context) ([]arrapi.Tag, error)
}

var _ RadarrItemClient = radarrBound{}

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
// callgate.ReadSource on the arr's binding, the read bounded by deadline: a
// series with its episode files and its episode list, the full walk's reads
// for it, or a movie with its file. A failed read of any of them is the
// error, never an item with unknown episode facts. found is false, with a nil
// error, when the arr has no such item. arr_tags does not apply. Every request
// is a GET.
func (w *Walker) ReadItem(ctx context.Context, ref ItemRef, deadline time.Duration) (library.Item, bool, error) {
	switch {
	case ref.Arr == library.ArrSonarr && w.sonarrItems != nil:
		return callgate.ReadSource(ctx, deadline, w.sonarr.Binding(), func(ctx context.Context) (library.Item, bool, error) {
			return w.readSeries(ctx, ref.ID)
		})
	case ref.Arr == library.ArrRadarr && w.radarrItems != nil:
		return callgate.ReadSource(ctx, deadline, w.radarr.Binding(), func(ctx context.Context) (library.Item, bool, error) {
			m, found, err := w.radarrItems.MovieByID(ctx, ref.ID)
			if err != nil || !found {
				return library.Item{}, false, err
			}
			return w.movieItem(&m), true, nil
		})
	default:
		return library.Item{}, false, w.noReader(ref.Arr)
	}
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
	return item, err == nil, err
}

// wholeSeries is the item of s with its files and its episode list, both read
// through pass.
func (w *Walker) wholeSeries(ctx context.Context, pass SonarrPass, s *sonarr.Series) (library.Item, error) {
	files, err := pass.EpisodeFiles(ctx, s.ID)
	if err != nil {
		return library.Item{}, err
	}
	episodes, err := pass.Episodes(ctx, s.ID)
	if err != nil {
		return library.Item{}, err
	}
	item := w.seriesItem(s, files)
	w.joinEpisodes(s, files, episodes, &item)
	return item, nil
}

// WalkItems is the single-item walk of the entry re-check: it reads each ref by
// id and builds its item as the full walk does, arr_tags applied, and returns
// one ItemRead per ref in ref order. Each arr's refs are read in one background
// call on its binding, and its pass and tag list once for the call; a failure in
// either, or the gate's refusal of the call, fails every ref of that arr, and
// any other failure, a failed episode list included, only its own ref. Nothing
// is sent twice, and every request is a GET.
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
		walkBatch(ctx, w.sonarr.Binding(), out, son, func(ctx context.Context, r *ItemRead) { w.walkSeries(ctx, &b, r) })
	}
	if len(rad) > 0 {
		var b movieBatch
		walkBatch(ctx, w.radarr.Binding(), out, rad, func(ctx context.Context, r *ItemRead) { w.walkMovie(ctx, &b, r) })
	}
	return out
}

// walkBatch reads out's refs at idx through read, in one background call on
// b whose error is the first failed read's. A call the gate refused, or one
// whose ctx ended, is each unread ref's error.
func walkBatch(ctx context.Context, b *callgate.Binding, out []ItemRead, idx []int, read func(context.Context, *ItemRead)) {
	done := 0
	err := b.Call(ctx, callgate.Background, func(ctx context.Context) error {
		var first error
		for _, i := range idx {
			if err := ctx.Err(); err != nil {
				return err
			}
			read(ctx, &out[i])
			done++
			if first == nil {
				first = out[i].Err
			}
		}
		return first
	})
	if err != nil {
		for _, i := range idx[done:] {
			out[i].Err = err
		}
	}
}

// tagSets is one arr's resolved arr_tags for one WalkItems call.
type tagSets struct {
	include, exclude map[int]struct{}
}

type seriesBatch struct {
	err    error
	pass   SonarrItemPass
	tags   tagSets
	opened bool
}

type movieBatch struct {
	err    error
	tags   tagSets
	opened bool
}

func (w *Walker) walkSeries(ctx context.Context, b *seriesBatch, r *ItemRead) {
	if !b.opened {
		b.opened = true
		b.pass, b.err = w.sonarrItems.PinItems(ctx)
		if b.err == nil {
			b.tags.include, b.tags.exclude, b.err = w.resolveTags(ctx, b.pass.Tags)
		}
	}
	if b.err != nil {
		r.Err = b.err
		return
	}
	s, found, err := b.pass.SeriesByID(ctx, r.Ref.ID)
	if err != nil || !found {
		r.Err = err
		return
	}
	if !keepByTags(s.Tags, b.tags.include, b.tags.exclude) {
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

func (w *Walker) walkMovie(ctx context.Context, b *movieBatch, r *ItemRead) {
	if !b.opened {
		b.opened = true
		b.tags.include, b.tags.exclude, b.err = w.resolveTags(ctx, w.radarrItems.Tags)
	}
	if b.err != nil {
		r.Err = b.err
		return
	}
	m, found, err := w.radarrItems.MovieByID(ctx, r.Ref.ID)
	if err != nil || !found {
		r.Err = err
		return
	}
	r.Found = true
	if keepByTags(m.Tags, b.tags.include, b.tags.exclude) {
		r.Item, r.Kept = w.movieItem(&m), true
	}
}
