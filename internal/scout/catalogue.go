package scout

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// coverageSkew is the skew this host allows between SeaDex's `updated` stamps
// and its own clock: a window reaches every change after a full fetch only when
// its cutoff is at least this much earlier than the fetch's start.
const coverageSkew = time.Hour

// catalogue is the scout's held copy of SeaDex's entry set, so a quick check's
// feed pass folds the whole catalogue with its window merged in. The scout is
// its one writer: a full fetch replaces it (newCatalogue) and an accepted
// window updates it (accept).
type catalogue struct {
	// coverage is when the base's full fetch started, in UTC milliseconds, the
	// precision of the cutoff a window fetch sends.
	coverage time.Time
	// overlay holds the entries the accepted windows since the base fetched,
	// keyed by AniList id. Each replaces the base entry of its id until the next
	// full fetch confirms or removes it, so a later window that omits the id
	// never brings the older base entry back.
	overlay map[int]seadex.Entry
	// base is the last accepted full fetch, gzip-compressed one JSON entry at a
	// time: decoded, the catalogue is about 16 MiB of heap, which a container
	// running close to its memory limit cannot keep resident.
	base []byte
}

// newCatalogue holds entries, the result of a full fetch that started at start.
func newCatalogue(entries []seadex.Entry, start time.Time) (*catalogue, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	for i := range entries {
		if err := enc.Encode(&entries[i]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &catalogue{
		coverage: start.UTC().Truncate(time.Millisecond),
		overlay:  map[int]seadex.Entry{},
		base:     buf.Bytes(),
	}, nil
}

// covers reports whether a window fetched with cutoff since reaches every
// change SeaDex stamped after the base's fetch started.
func (c *catalogue) covers(since time.Time) bool {
	return !since.UTC().Truncate(time.Millisecond).After(c.coverage.Add(-coverageSkew))
}

// age is how long ago the base's fetch started, for the coverage WARN.
func (c *catalogue) age(now time.Time) time.Duration {
	return now.Sub(c.coverage).Truncate(time.Minute)
}

// accept writes an accepted window's entries into the overlay.
func (c *catalogue) accept(window []seadex.Entry) {
	for i := range window {
		c.overlay[window[i].AniListID] = window[i]
	}
}

// entries decodes the base and returns it with the overlay in place, in
// AniList id order.
func (c *catalogue) entries() ([]seadex.Entry, error) {
	zr, err := gzip.NewReader(bytes.NewReader(c.base))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(zr)
	var out []seadex.Entry
	replaced := make(map[int]bool, len(c.overlay))
	for {
		var e seadex.Entry
		if err := dec.Decode(&e); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, err
		}
		if o, ok := c.overlay[e.AniListID]; ok {
			e, replaced[e.AniListID] = o, true
		}
		out = append(out, e)
	}
	for id := range c.overlay {
		if !replaced[id] {
			out = append(out, c.overlay[id])
		}
	}
	slices.SortFunc(out, func(a, b seadex.Entry) int { return cmp.Compare(a.AniListID, b.AniListID) })
	return out, nil
}
