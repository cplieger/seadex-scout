package obs

import (
	"context"
	"strconv"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

// FeedRead is the last answered RSS check or search of one feed key, read
// as class, tv or movies.
type FeedRead struct {
	At    time.Time
	Class string
	KeyID uint64
}

// feedClasses are the class each arr reads the feed as.
var feedClasses = map[string]string{library.ArrSonarr: "tv", library.ArrRadarr: "movies"}

// WatchFeed registers the feed's families, read at each scrape: each
// reader's last read from reads, which lives in the process's memory, and
// the usable feed keys and the enabled arrs from t in st. A series names a
// key by its number, since a name can change or go to another key, and
// feed_key_present alone adds the name. A read is served only while its key
// is usable.
func (m *Metrics) WatchFeed(st *store.Store, t *Tables, reads func() []FeedRead) error {
	last := measure.NewGaugeDesc("seadex_scout_feed_last_read_timestamp_seconds",
		"Unix time a feed key last read the feed, an RSS check or a search, as tv (Sonarr) or movies (Radarr); absent until it reads after a start.",
		measure.UnitSeconds, []string{"key_id", classLabel})
	present := measure.NewGaugeDesc("seadex_scout_feed_key_present",
		"1 for each feed key that reads the feed.", measure.UnitNone, []string{"key_id", "key"})
	enabled := measure.NewGaugeDesc("seadex_scout_feed_class_enabled",
		"1 for each class whose app is on: tv while Sonarr is, movies while Radarr is.", measure.UnitNone, []string{classLabel})
	return m.Register(measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		names, arrs, err := t.feedSources(ctx, st)
		if err != nil {
			return err
		}
		for id, name := range names {
			e.Emit(present, 1, strconv.FormatUint(id, 10), name)
		}
		for _, arr := range arrs {
			e.Emit(enabled, 1, feedClasses[arr])
		}
		for _, read := range reads() {
			if _, ok := names[read.KeyID]; ok {
				e.Emit(last, seconds(read.At), strconv.FormatUint(read.KeyID, 10), read.Class)
			}
		}
		return nil
	}, last, present, enabled))
}

// feedSources are the usable feed keys' names by id and the enabled arrs,
// from one read of st.
func (t *Tables) feedSources(ctx context.Context, st *store.Store) (names map[uint64]string, arrs []string, err error) {
	err = st.View(ctx, func(r *bolttable.ReadTx) error {
		keys, kerr := t.FeedKeys.List(r)
		if kerr != nil {
			return kerr
		}
		names = map[uint64]string{}
		for i := range keys {
			if keys[i].RevokedAt.IsZero() {
				names[keys[i].ID] = keys[i].Name
			}
		}
		arrs, err = t.enabledArrs(r)
		return err
	})
	return names, arrs, err
}
