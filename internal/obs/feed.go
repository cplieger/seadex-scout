package obs

import (
	"context"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/store"
)

// feedClasses are the class each arr reads the feed as.
var feedClasses = map[string]string{library.ArrSonarr: "tv", library.ArrRadarr: "movies"}

// WatchFeed registers the feed's families, read at each scrape: each
// class's last answered RSS check or search from reads, which lives in the
// process's memory, and the enabled arrs from t in st.
func (m *Metrics) WatchFeed(st *store.Store, t *Tables, reads func() map[string]time.Time) error {
	last := measure.NewGaugeDesc("seadex_scout_feed_last_read_timestamp_seconds",
		"Unix time the feed was last read, an RSS check or a search, as tv (Sonarr) or movies (Radarr); absent until it is read after a start.",
		measure.UnitSeconds, []string{classLabel})
	enabled := measure.NewGaugeDesc("seadex_scout_feed_class_enabled",
		"1 for each class whose app is on: tv while Sonarr is, movies while Radarr is.", measure.UnitNone, []string{classLabel})
	return m.Register(measure.NewCollector(func(ctx context.Context, e *measure.Emitter) error {
		var arrs []string
		err := st.View(ctx, func(r *bolttable.ReadTx) (err error) {
			arrs, err = t.enabledArrs(r)
			return err
		})
		if err != nil {
			return err
		}
		for _, arr := range arrs {
			e.Emit(enabled, 1, feedClasses[arr])
		}
		for class, at := range reads() {
			e.Emit(last, seconds(at), class)
		}
		return nil
	}, last, enabled))
}
