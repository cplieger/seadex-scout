package obs_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/obs"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestFeedSeries: a key's last read is served while the key reads the feed,
// labelled by its number and class, beside a series per usable key and per
// class whose app is on.
func TestFeedSeries(t *testing.T) {
	const last, present, enabled = "seadex_scout_feed_last_read_timestamp_seconds", "seadex_scout_feed_key_present", "seadex_scout_feed_class_enabled"
	p, m := newProblemStore(t), obs.New()
	at := time.Unix(1_800_000_000, 0)
	var reads []obs.FeedRead
	if err := m.WatchFeed(p.st, p.tables, func() []obs.FeedRead { return reads }); err != nil {
		t.Fatal(err)
	}
	// Turning Sonarr on and off calls both hooks; this store holds no copy
	// and no component.
	p.tables.Settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
	})
	var id uint64
	var saved settings.Saved
	write := func(fn func(tx *store.Tx) error) {
		t.Helper()
		if err := p.st.Write(t.Context(), opObserve, fn); err != nil {
			t.Fatal(err)
		}
	}
	write(func(tx *store.Tx) (err error) {
		if id, err = p.tables.FeedKeys.Create(tx, &feedkeys.New{Name: "Sonarr", Hash: []byte{1}}, at); err != nil {
			return err
		}
		saved, err = p.tables.Settings.Apply(tx, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, 0, at)
		return err
	})
	series := func(name string, labels map[string]string) (float64, bool) { return value(gather(t, m), name, labels) }
	number := strconv.FormatUint(id, 10)
	key, tv := map[string]string{"key_id": number, "key": "Sonarr"}, map[string]string{"class": "tv"}
	read := map[string]string{"key_id": number, "class": "tv"}

	if v, ok := series(present, key); !ok || v != 1 {
		t.Errorf("%s = %v, %t, want 1", present, v, ok)
	}
	if v, ok := series(enabled, tv); !ok || v != 1 {
		t.Errorf("%s{tv} = %v, %t with Sonarr on, want 1", enabled, v, ok)
	}
	if _, ok := series(enabled, map[string]string{"class": "movies"}); ok {
		t.Errorf("%s{movies} is served with Radarr off", enabled)
	}
	if _, ok := series(last, read); ok {
		t.Errorf("%s is served before any read", last)
	}
	reads = []obs.FeedRead{{KeyID: id, Class: "tv", At: at}, {KeyID: id + 1, Class: "movies", At: at}}
	if v, ok := series(last, read); !ok || v != 1_800_000_000 {
		t.Errorf("%s = %v, %t, want the read's time", last, v, ok)
	}
	if f := gather(t, m)[last]; len(f.Samples) != 1 || f.Type != measure.TypeGauge {
		t.Errorf("%s = %+v, want the known key's one series", last, f)
	}
	write(func(tx *store.Tx) error {
		if err := p.tables.FeedKeys.Revoke(tx, id, at); err != nil {
			return err
		}
		_, err := p.tables.Settings.Apply(tx, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989"}}, saved.Version, at)
		return err
	})
	for name, labels := range map[string]map[string]string{present: key, last: read, enabled: tv} {
		if _, ok := series(name, labels); ok {
			t.Errorf("%s is served once the key is revoked and Sonarr off", name)
		}
	}
}
