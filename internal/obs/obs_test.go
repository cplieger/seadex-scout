package obs_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/obs"
)

func gather(t *testing.T, m *obs.Metrics) map[string]measure.Family {
	t.Helper()
	fams, err := m.Gather(t.Context())
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	out := map[string]measure.Family{}
	for _, f := range fams {
		out[f.Name] = f
	}
	return out
}

func labelsOf(s *measure.Sample) map[string]string {
	out := map[string]string{}
	for _, l := range s.Labels {
		out[l.Name] = l.Value
	}
	return out
}

// value is the one sample of family name whose labels hold want; ok is false
// when there is none.
func value(fams map[string]measure.Family, name string, want map[string]string) (v float64, ok bool) {
	for i := range fams[name].Samples {
		s := &fams[name].Samples[i]
		got := labelsOf(s)
		match := true
		for k, w := range want {
			if got[k] != w {
				match = false
			}
		}
		if match {
			return s.Value, true
		}
	}
	return 0, false
}

func mustValue(t *testing.T, fams map[string]measure.Family, name string, want map[string]string) float64 {
	t.Helper()
	v, ok := value(fams, name, want)
	if !ok {
		t.Fatalf("%s has no series %v; samples %+v", name, want, fams[name].Samples)
	}
	return v
}

const (
	storeOpen = "seadex_scout_store_open"
	deadline  = "seadex_scout_scan_deadline_timestamp_seconds"
	fullCheck = "seadex_scout_last_full_check_timestamp_seconds"
	condition = "seadex_scout_condition"
	info      = "seadex_scout_info"
	build     = "seadex_scout_build_info"
)

// TestStoreSeries: an opened store's registry serves store_open at 1 and no
// write series, since an unknown commit ends the process.
func TestStoreSeries(t *testing.T) {
	fams := gather(t, obs.New("v3.0.0-test"))
	if v := mustValue(t, fams, storeOpen, nil); v != 1 {
		t.Errorf("%s = %v, want 1", storeOpen, v)
	}
	for name := range fams {
		if strings.HasPrefix(name, "seadex_scout_store_") && name != storeOpen {
			t.Errorf("/metrics serves %s; the store's one series is %s", name, storeOpen)
		}
	}
}

func TestClocks(t *testing.T) {
	m := obs.New("v3.0.0-test")
	fams := gather(t, m)
	for _, name := range []string{deadline, fullCheck} {
		if v := mustValue(t, fams, name, nil); v != 0 {
			t.Errorf("%s = %v before it is set, want 0", name, v)
		}
	}
	m.SetScanDeadline(time.Unix(1_800_000_000, 250_000_000))
	m.SetLastFullCheck(time.Unix(1_799_990_000, 0))
	fams = gather(t, m)
	if v := mustValue(t, fams, deadline, nil); v != 1_800_000_000.25 {
		t.Errorf("%s = %v, want 1800000000.25", deadline, v)
	}
	if v := mustValue(t, fams, fullCheck, nil); v != 1_799_990_000 {
		t.Errorf("%s = %v, want 1799990000", fullCheck, v)
	}
	m.SetLastFullCheck(time.Time{})
	if v := mustValue(t, gather(t, m), fullCheck, nil); v != 0 {
		t.Errorf("%s = %v for no full check, want 0", fullCheck, v)
	}
}

func conditionLabels(c obs.Condition) map[string]string {
	return map[string]string{"code": c.Code, "id": c.ID}
}

// TestSeriesTable pins each family obs serves: its name, type, label names in
// order, and that it is on the page before any write.
func TestSeriesTable(t *testing.T) {
	m := obs.New("v3.0.0-test")
	p := newConditionStore(t)
	m.WatchConditions(p.st, p.tables)
	fams := gather(t, m)
	for _, tc := range []struct {
		name   string
		typ    measure.Type
		labels []string
	}{
		{storeOpen, measure.TypeGauge, nil},
		{deadline, measure.TypeGauge, nil},
		{fullCheck, measure.TypeGauge, nil},
		{condition, measure.TypeGauge, []string{"code", "id"}},
		{info, measure.TypeGauge, []string{"public_url"}},
		{build, measure.TypeGauge, []string{"version"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ok := fams[tc.name]
			if !ok || len(f.Samples) == 0 {
				t.Fatalf("%s is not on the page before any write", tc.name)
			}
			if f.Type != tc.typ {
				t.Errorf("type = %s, want %s", f.Type, tc.typ)
			}
			if f.Help == "" {
				t.Error("no HELP text")
			}
			for _, s := range f.Samples {
				var names []string
				for _, l := range s.Labels {
					names = append(names, l.Name)
				}
				if !slices.Equal(names, tc.labels) {
					t.Errorf("labels = %v, want %v", names, tc.labels)
				}
			}
		})
	}
}

func TestHoldRegistry(t *testing.T) {
	m := obs.NewHold("v3.0.0-test", func() []health.Condition {
		return []health.Condition{{Code: "store_format", ID: "seadex-scout", Level: health.LevelProblem}}
	})
	m.WatchConditions(nil, nil)
	fams := gather(t, m)
	if v := mustValue(t, fams, storeOpen, nil); v != 0 {
		t.Errorf("%s = %v in the hold state, want 0", storeOpen, v)
	}
	for name := range fams {
		if strings.HasPrefix(name, "seadex_scout_") && name != storeOpen && name != build && name != condition {
			t.Errorf("the hold state serves %s, want only %s, %s and %s", name, storeOpen, build, condition)
		}
	}
	if v := mustValue(t, fams, condition, conditionLabels(plain("store_format"))); v != 1 {
		t.Errorf("what is wrong with the store = %v, want 1", v)
	}
	if v, there := value(fams, condition, conditionLabels(plain("pass_failed"))); there {
		t.Errorf("pass_failed = %v in the hold state, want no series: nobody can judge it", v)
	}
	if v := mustValue(t, fams, build, map[string]string{"version": "v3.0.0-test"}); v != 1 {
		t.Errorf("%s = %v, want 1", build, v)
	}
	if _, ok := fams["process_start_time_seconds"]; !ok {
		t.Error("the hold state has no process families")
	}
}

func TestGoAndProcessFamilies(t *testing.T) {
	fams := gather(t, obs.New("v3.0.0-test"))
	for _, name := range []string{"go_goroutines", "go_info", "process_start_time_seconds", "process_resident_memory_bytes"} {
		if _, ok := fams[name]; !ok {
			t.Errorf("no %s family", name)
		}
	}
}

func TestHandlerServesThePage(t *testing.T) {
	m := obs.New("v3.0.0-test")
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	if rec.Code != 200 || !strings.Contains(string(body), "\nseadex_scout_store_open 1\n") {
		t.Errorf("GET /metrics = %d, want 200 with store_open 1:\n%s", rec.Code, body)
	}
}

func TestRegisterCollector(t *testing.T) {
	m := obs.New("v3.0.0-test")
	d := measure.NewGaugeDesc("seadex_scout_test_family", "A test family.", measure.UnitNone, []string{"a"})
	c := measure.NewCollector(func(_ context.Context, e *measure.Emitter) error { e.Emit(d, 1, "x"); return nil }, d)
	if err := m.Register(c); err != nil {
		t.Fatal(err)
	}
	if v := mustValue(t, gather(t, m), "seadex_scout_test_family", map[string]string{"a": "x"}); v != 1 {
		t.Errorf("registered collector = %v, want 1", v)
	}
}
