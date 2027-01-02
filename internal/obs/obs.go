// Package obs holds the app's /metrics registry: the store, condition and
// clock series the shipped rules read, beside measure's Go and process
// families.
package obs

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Metrics is one registry and the series the app sets on it. Every method is
// safe for concurrent use.
type Metrics struct {
	reg        *measure.Registry
	deadline   *measure.Gauge
	fullCheck  *measure.Gauge
	conditions *measure.Desc
	info       *measure.Desc
	ends       *measure.Desc
	requests   *measure.LabeledCounter
	latency    *measure.LabeledHistogram
	source     atomic.Pointer[conditionSource]
	hold       bool
}

type conditionSource struct {
	st     *store.Store
	tables *Tables
	// last is what the last good read gave.
	last atomic.Pointer[Inputs]
}

// classLabel is the label the feed families name an arr's items by.
const classLabel = "class"

// New returns the registry of an opened store, whose store_open is 1, in the
// build version names.
func New(version string) *Metrics {
	m := &Metrics{
		reg: measure.NewRegistry("seadex_scout"),
		deadline: measure.NewGauge("scan_deadline_timestamp_seconds",
			"Unix time by which the next guaranteed pass must have finished; 0 for none.", measure.UnitSeconds),
		fullCheck: measure.NewGauge("last_full_check_timestamp_seconds",
			"Unix time the last full check completed; 0 before the first.", measure.UnitSeconds),
		conditions: conditionDesc(),
		info: measure.NewGaugeDesc("info",
			"Always 1, labelled with the public address of the app, empty while none is set.", measure.UnitNone, []string{"public_url"}),
		ends: measure.NewCounterDesc("unclean_ends_total",
			"Times the app served and then ended though nobody had stopped it, counted by the next start.", measure.UnitCount, nil),
		requests: measure.NewLabeledCounter("http_requests_total",
			"Requests the web UI port answered outside the Torznab feed and the event stream, by route, status and gate refusal.", measure.UnitCount,
			[]string{"method", "route", "code", "refusal"}),
		latency: measure.NewLabeledHistogram("http_request_duration_seconds",
			"How long the web UI port took to answer a request outside the Torznab feed and the event stream, by route.", measure.UnitSeconds,
			[]string{"method", "route"}),
	}
	m.reg.MustRegister(storeOpen(1), buildInfo(version), m.deadline, m.fullCheck,
		m.requests, m.latency, measure.NewCollector(m.collect, m.conditions, m.info, m.ends))
	return m
}

func conditionDesc() *measure.Desc {
	return measure.NewGaugeDesc("condition",
		"1 while the app reports this trouble, else 0; id is the arr, the setting or the section of settings it names.", measure.UnitNone,
		[]string{"code", "id"},
		measure.WithValues("code", codesFor(nil).Names()...),
		measure.WithValues("id", ids()...))
}

// NewHold returns the registry of the hold state, which has no store: it serves store_open at
// 0, build_info, the Go and process families, and each condition of wrong at 1. No other one
// is there, since nobody can judge it. Every setter and Register do nothing.
func NewHold(version string, wrong func() []health.Condition) *Metrics {
	m := &Metrics{reg: measure.NewRegistry("seadex_scout"), hold: true, conditions: conditionDesc()}
	m.reg.MustRegister(storeOpen(0), buildInfo(version), measure.NewCollector(func(_ context.Context, e *measure.Emitter) error {
		for _, s := range Conditions(&Inputs{Store: wrong()}) {
			if s.Active {
				e.Emit(m.conditions, 1, s.Code, s.ID)
			}
		}
		return nil
	}, m.conditions))
	return m
}

func buildInfo(version string) *measure.Info {
	i := measure.NewInfo("build_info", "Always 1, labelled with the running version.", []string{"version"})
	i.Set(version)
	return i
}

func storeOpen(v float64) *measure.Gauge {
	g := measure.NewGauge("store_open", "1 once the store opened, 0 while it cannot open.", measure.UnitNone)
	g.Set(v)
	return g
}

// RecordHTTP is httpserver.WithRecordRouteMetric's hook, which bounds the
// method and route labels.
func (m *Metrics) RecordHTTP(r httpserver.RequestMetric) {
	if m.hold {
		return
	}
	measure.RecordHTTP(m.requests, nil, r.Latency, r.Method, r.Path, strconv.Itoa(r.Status), string(r.Refusal))
	m.latency.Observe(r.Latency.Seconds(), r.Method, r.Path)
}

// SetScanDeadline sets the scan-deadline series to t.
func (m *Metrics) SetScanDeadline(t time.Time) {
	if !m.hold {
		m.deadline.Set(seconds(t))
	}
}

// SetLastFullCheck sets the last-full-check series to t; the zero time means
// no full check has completed.
func (m *Metrics) SetLastFullCheck(t time.Time) {
	if !m.hold {
		m.fullCheck.Set(seconds(t))
	}
}

// WatchConditions sets where condition and info are read from at each scrape:
// st's write health and, in one read transaction, t's tables.
func (m *Metrics) WatchConditions(st *store.Store, t *Tables) {
	if !m.hold {
		m.source.Store(&conditionSource{st: st, tables: t})
	}
}

// collect emits nothing before WatchConditions. On a failed read it serves what the last good
// one gave, since a 0 would store a false resolved value, with what is wrong with the store
// now.
func (m *Metrics) collect(ctx context.Context, e *measure.Emitter) error {
	src := m.source.Load()
	if src == nil {
		return nil
	}
	e.Emit(m.ends, float64(src.st.UncleanEnds()))
	var in *Inputs
	err := src.st.View(ctx, func(r *store.ReadTx) (err error) {
		in, err = src.tables.read(r)
		return err
	})
	wrong := src.st.Conditions(ctx)
	was := src.last.Load()
	switch {
	case err == nil:
		src.last.Store(in)
	case was == nil || len(wrong) == 0:
		return err
	default:
		in = was // what is wrong with the store itself is new, and it has said why
	}
	now := *in
	now.Store = wrong
	for _, s := range Conditions(&now) {
		v := 0.0
		if s.Active {
			v = 1
		}
		e.Emit(m.conditions, v, s.Code, s.ID)
	}
	e.Emit(m.info, 1, now.PublicURL)
	return nil
}

// Register adds a scrape-time collector, such as the release findings'.
func (m *Metrics) Register(c *measure.Collector) error {
	if m.hold {
		return nil
	}
	return m.reg.Register(c)
}

// CountErrors has the page serve the count of the lines at ERROR, also in the hold state.
func (m *Metrics) CountErrors(l *measure.ErrorsLogged) error { return m.reg.Register(l) }

// Handler serves the page.
func (m *Metrics) Handler() http.Handler { return m.reg.Handler() }

func seconds(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}
