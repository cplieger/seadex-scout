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

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Metrics is one registry and the series the app sets on it. Every method is
// safe for concurrent use.
type Metrics struct {
	reg       *measure.Registry
	deadline  *measure.Gauge
	fullCheck *measure.Gauge
	problemsD *measure.Desc
	requests  *measure.LabeledCounter
	latency   *measure.LabeledHistogram
	source    atomic.Pointer[problemSource]
	hold      bool
}

type problemSource struct {
	st     *store.Store
	tables *Tables
}

// Problem is one labelled combination of the problem_active family. Secret
// is a setting's name, never its value.
type Problem struct {
	Class     string
	Condition string
	Arr       string
	Secret    string
	Caller    string
}

// classLabel is the label name of problem_active's problem class.
const classLabel = "class"

// New returns the registry of an opened store, whose store_open is 1.
func New() *Metrics {
	m := &Metrics{
		reg: measure.NewRegistry(""),
		deadline: measure.NewGauge("seadex_scout_scan_deadline_timestamp_seconds",
			"Unix time by which the next guaranteed pass must have finished; 0 until set.", measure.UnitSeconds),
		fullCheck: measure.NewGauge("seadex_scout_last_full_check_timestamp_seconds",
			"Unix time the last full check completed; 0 before the first.", measure.UnitSeconds),
		problemsD: measure.NewGaugeDesc("seadex_scout_problem_active",
			"1 while the app reports this problem, else 0.", measure.UnitNone,
			[]string{classLabel, "condition", "arr", "secret", "caller"},
			measure.WithValues(classLabel, classFault, classUpstream, classLibrary, classFeed),
			measure.WithValues("secret", append([]string{""}, names(settings.SecretNames())...)...)),
		requests: measure.NewLabeledCounter("seadex_scout_http_requests_total",
			"Requests the web UI port answered outside the Torznab feed and the event stream, by route, status and gate refusal.", measure.UnitCount,
			[]string{"method", "route", "code", "refusal"}),
		latency: measure.NewLabeledHistogram("seadex_scout_http_request_duration_seconds",
			"How long the web UI port took to answer a request outside the Torznab feed and the event stream, by route.", measure.UnitSeconds,
			[]string{"method", "route"}),
	}
	m.reg.MustRegister(storeOpen(1), m.deadline, m.fullCheck,
		m.requests, m.latency, measure.NewCollector(m.collectProblems, m.problemsD))
	return m
}

func names[S ~string](vals []S) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = string(v)
	}
	return out
}

// NewHold returns the registry of the hold state, which has no store: it
// serves store_open at 0 and the Go and process families only, and every
// setter and Register do nothing.
func NewHold() *Metrics {
	m := &Metrics{reg: measure.NewRegistry(""), hold: true}
	m.reg.MustRegister(storeOpen(0))
	return m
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

// WatchProblems sets where problem_active is read from at each scrape: st's
// write health and, in one read transaction, t's tables.
func (m *Metrics) WatchProblems(st *store.Store, t *Tables) {
	if !m.hold {
		m.source.Store(&problemSource{st: st, tables: t})
	}
}

// collectProblems emits nothing before WatchProblems, and on a failed read
// serves its last run: a 0 would store a false resolved value.
func (m *Metrics) collectProblems(ctx context.Context, e *measure.Emitter) error {
	src := m.source.Load()
	if src == nil {
		return nil
	}
	var in *Inputs
	err := src.st.View(ctx, func(r *bolttable.ReadTx) (err error) {
		in, err = src.tables.Read(r)
		return err
	})
	if err != nil {
		return err
	}
	in.Store = healthstate.StoreFactsOf(src.st.Reader())
	known, active := Problems(in)
	for _, p := range known {
		v := 0.0
		if slices.Contains(active, p) {
			v = 1
		}
		e.Emit(m.problemsD, v, p.Class, p.Condition, p.Arr, p.Secret, p.Caller)
	}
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
