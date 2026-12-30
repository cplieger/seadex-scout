// Package obs holds the app's /metrics registry: the store, condition and
// clock series the shipped rules read, beside measure's Go and process
// families.
package obs

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/healthstate"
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
	requests   *measure.LabeledCounter
	latency    *measure.LabeledHistogram
	source     atomic.Pointer[conditionSource]
	hold       bool
}

type conditionSource struct {
	st     *store.Store
	tables *Tables
}

// Condition is one series of the condition family: the trouble's code, and the
// one thing it names, an arr or a secret setting's name (never its value), ""
// for a trouble that names nothing.
type Condition struct{ Code, ID string }

// classLabel is the label the feed families name an arr's items by.
const classLabel = "class"

// New returns the registry of an opened store, whose store_open is 1, in the
// build version names.
func New(version string) *Metrics {
	m := &Metrics{
		reg: measure.NewRegistry(""),
		deadline: measure.NewGauge("seadex_scout_scan_deadline_timestamp_seconds",
			"Unix time by which the next guaranteed pass must have finished; 0 until set.", measure.UnitSeconds),
		fullCheck: measure.NewGauge("seadex_scout_last_full_check_timestamp_seconds",
			"Unix time the last full check completed; 0 before the first.", measure.UnitSeconds),
		conditions: measure.NewGaugeDesc("seadex_scout_condition",
			"1 while the app reports this trouble, else 0; id is the arr or the setting it names.", measure.UnitNone,
			[]string{"code", "id"},
			measure.WithValues("code", slices.Concat(plainCodes(), arrCodes, []string{codeSecretRejected})...),
			measure.WithValues("id", ids()...)),
		info: measure.NewGaugeDesc("seadex_scout_info",
			"Always 1, labelled with the public address of the app, empty while none is set.", measure.UnitNone, []string{"public_url"}),
		requests: measure.NewLabeledCounter("seadex_scout_http_requests_total",
			"Requests the web UI port answered outside the Torznab feed and the event stream, by route, status and gate refusal.", measure.UnitCount,
			[]string{"method", "route", "code", "refusal"}),
		latency: measure.NewLabeledHistogram("seadex_scout_http_request_duration_seconds",
			"How long the web UI port took to answer a request outside the Torznab feed and the event stream, by route.", measure.UnitSeconds,
			[]string{"method", "route"}),
	}
	m.reg.MustRegister(storeOpen(1), buildInfo(version), m.deadline, m.fullCheck,
		m.requests, m.latency, measure.NewCollector(m.collect, m.conditions, m.info))
	return m
}

// NewHold returns the registry of the hold state, which has no store: it
// serves store_open at 0, build_info and the Go and process families only, and
// every setter and Register do nothing.
func NewHold(version string) *Metrics {
	m := &Metrics{reg: measure.NewRegistry(""), hold: true}
	m.reg.MustRegister(storeOpen(0), buildInfo(version))
	return m
}

func buildInfo(version string) *measure.Info {
	i := measure.NewInfo("seadex_scout_build_info", "Always 1, labelled with the running version.", []string{"version"})
	i.Set(version)
	return i
}

func storeOpen(v float64) *measure.Gauge {
	g := measure.NewGauge("seadex_scout_store_open", "1 once the store opened, 0 while it cannot open.", measure.UnitNone)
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

// collect emits nothing before WatchConditions, and on a failed read serves
// its last run: a 0 would store a false resolved value.
func (m *Metrics) collect(ctx context.Context, e *measure.Emitter) error {
	src := m.source.Load()
	if src == nil {
		return nil
	}
	var in *Inputs
	err := src.st.View(ctx, func(r *store.ReadTx) (err error) {
		in, err = src.tables.Read(r)
		return err
	})
	if err != nil {
		return err
	}
	in.Store = healthstate.StoreFactsOf(src.st)
	known, active := Conditions(in)
	for _, c := range known {
		v := 0.0
		if slices.Contains(active, c) {
			v = 1
		}
		e.Emit(m.conditions, v, c.Code, c.ID)
	}
	e.Emit(m.info, 1, in.PublicURL)
	return nil
}

// Register adds a scrape-time collector, such as the release findings'.
func (m *Metrics) Register(c *measure.Collector) error {
	if m.hold {
		return nil
	}
	return m.reg.Register(c)
}

// Gather reads every family as the page serves it.
func (m *Metrics) Gather(ctx context.Context) ([]measure.Family, error) {
	return m.reg.Gather(ctx)
}

// Handler serves the page.
func (m *Metrics) Handler() http.Handler { return m.reg.Handler() }

func seconds(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}
