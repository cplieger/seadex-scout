package obs_test

import (
	"testing"
	"time"

	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/obs"
)

// TestFeedSeries: each class's last read is served once there is one, beside
// a series per class whose app is on.
func TestFeedSeries(t *testing.T) {
	const last, enabled = "seadex_scout_feed_last_read_timestamp_seconds", "seadex_scout_feed_class_enabled"
	p, m := newConditionStore(t), obs.New("v3.0.0-test")
	at := time.Unix(1_800_000_000, 0)
	var reads map[string]time.Time
	if err := m.WatchFeed(p.st, p.tables, func() map[string]time.Time { return reads }); err != nil {
		t.Fatal(err)
	}
	sonarr := func(on bool) {
		t.Helper()
		p.sonarr(t, on)
	}
	tv, movies := map[string]string{"class": "tv"}, map[string]string{"class": "movies"}
	series := func(name string, labels map[string]string) (float64, bool) { return value(gather(t, m), name, labels) }

	sonarr(true)
	if v, ok := series(enabled, tv); !ok || v != 1 {
		t.Errorf("%s{tv} = %v, %t with Sonarr on, want 1", enabled, v, ok)
	}
	if _, ok := series(enabled, movies); ok {
		t.Errorf("%s{movies} is served with Radarr off", enabled)
	}
	if _, ok := series(last, tv); ok {
		t.Errorf("%s is served before any read", last)
	}
	reads = map[string]time.Time{"tv": at}
	if v, ok := series(last, tv); !ok || v != 1_800_000_000 {
		t.Errorf("%s = %v, %t, want the read's time", last, v, ok)
	}
	if f := gather(t, m)[last]; len(f.Samples) != 1 || f.Type != measure.TypeGauge {
		t.Errorf("%s = %+v, want one series", last, f)
	}
	sonarr(false)
	if _, ok := series(enabled, tv); ok {
		t.Errorf("%s{tv} is served with Sonarr off", enabled)
	}
}
