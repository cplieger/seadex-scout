package alerting

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

const releaseFinding = "seadex_scout_release_finding"

var opLedgerTest = store.Op{Name: "test.ledger", Kind: store.KindAction}

var scrapeAt = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

type ledgerFixture struct {
	st   *store.Store
	t    *Tables
	src  Sources
	in   *inputs.Tables
	path string
}

func openLedger(t *testing.T, path string) *ledgerFixture {
	t.Helper()
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	in, err := inputs.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	feed, err := indexer.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	v, err := view.Declare(s, feed)
	if err != nil {
		t.Fatal(err)
	}
	set, err := settings.Declare(s)
	if err != nil {
		t.Fatal(err)
	}
	src := Sources{View: v, Settings: set, Inputs: in}
	tables, err := Declare(s, src)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &ledgerFixture{st: st, t: tables, src: src, in: in, path: path}
}

func newLedger(t *testing.T) *ledgerFixture {
	t.Helper()
	return openLedger(t, filepath.Join(t.TempDir(), "seadex-scout.db"))
}

func (f *ledgerFixture) put(t *testing.T, k Key, r *row) {
	t.Helper()
	err := f.st.Write(t.Context(), opLedgerTest, func(tx *store.Tx) error { return f.t.putKey(tx, k, r) })
	if err != nil {
		t.Fatal(err)
	}
}

// countingViewer counts the read transactions the collector opens.
type countingViewer struct {
	v     Viewer
	views atomic.Int32
	err   error
}

func (c *countingViewer) View(ctx context.Context, fn func(*store.ReadTx) error) error {
	c.views.Add(1)
	if c.err != nil {
		return c.err
	}
	return c.v.View(ctx, fn)
}

func (f *ledgerFixture) scrape(t *testing.T, v Viewer, at time.Time) []measure.Sample {
	t.Helper()
	reg := measure.NewRegistry("")
	if err := reg.Register(f.t.Collector(v, func() time.Time { return at })); err != nil {
		t.Fatal(err)
	}
	fams, err := reg.Gather(t.Context())
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	for _, fam := range fams {
		if fam.Name == releaseFinding {
			if fam.Type != measure.TypeGauge {
				t.Errorf("%s is a %s, want a gauge", releaseFinding, fam.Type)
			}
			return fam.Samples
		}
	}
	t.Fatalf("no %s family", releaseFinding)
	return nil
}

func release(alID int, arr, identity string) Release {
	r := fullRelease()
	r.AniListID, r.Arr, r.FindingIdentity = alID, arr, identity
	return r
}

func keyOf(alID int, arr, identity string) Key {
	r := release(alID, arr, identity)
	return r.Key()
}

func openRow(r *Release) *row {
	return &row{Labels: r.Labels(), AnnouncedAt: store.MillisOf(scrapeAt.Add(-48 * time.Hour))}
}

func sampleValues(s *measure.Sample) []string {
	out := make([]string, len(s.Labels))
	for i, l := range s.Labels {
		out[i] = l.Value
	}
	return out
}

func TestCollector(t *testing.T) {
	t.Run("the export rule per key", func(t *testing.T) {
		f := newLedger(t)
		cases := []struct {
			name   string
			mutate func(*row)
			want   []float64
		}{
			{"open", func(*row) {}, []float64{1}},
			{"open and marked gone", func(r *row) { r.GoneAt = store.MillisOf(scrapeAt.Add(-time.Hour)) }, []float64{1}},
			{"resolved under 12 hours ago", func(r *row) { r.ResolvedAt = store.MillisOf(scrapeAt.Add(-12*time.Hour + time.Millisecond)) }, []float64{0}},
			{"resolved 12 hours ago", func(r *row) { r.ResolvedAt = store.MillisOf(scrapeAt.Add(-12 * time.Hour)) }, nil},
			{"resolved a day ago", func(r *row) { r.ResolvedAt = store.MillisOf(scrapeAt.Add(-24 * time.Hour)) }, nil},
			{"forfeited", func(r *row) { r.Forfeited, r.AnnouncedAt = true, 0 }, nil},
			{"forfeited and resolved within the hold", func(r *row) {
				r.Forfeited, r.ResolvedAt = true, store.MillisOf(scrapeAt.Add(-time.Hour))
			}, nil},
		}
		for i, tc := range cases {
			rel := release(100+i, "sonarr", tc.name)
			r := openRow(&rel)
			tc.mutate(r)
			f.put(t, rel.Key(), r)
		}
		samples := f.scrape(t, f.st, scrapeAt)
		byAlID := map[string][]float64{}
		for i := range samples {
			byAlID[sampleValues(&samples[i])[1]] = append(byAlID[sampleValues(&samples[i])[1]], samples[i].Value)
		}
		for i, tc := range cases {
			id := strconv.Itoa(100 + i)
			if got := byAlID[id]; !slices.Equal(got, tc.want) {
				t.Errorf("%s: exported %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("a series carries its row's 18 frozen labels, empty ones as empty", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "id")
		rel.NyaaURL, rel.EntryURL, rel.Season = "", "", 0
		frozen := rel.Labels()
		f.put(t, rel.Key(), &row{Labels: frozen, AnnouncedAt: store.MillisOf(scrapeAt)})
		samples := f.scrape(t, f.st, scrapeAt)
		if len(samples) != 1 {
			t.Fatalf("%d series, want 1", len(samples))
		}
		var names []string
		for _, l := range samples[0].Labels {
			names = append(names, l.Name)
		}
		if !slices.Equal(names, LabelNames()) {
			t.Errorf("label names = %v, want %v", names, LabelNames())
		}
		if got := sampleValues(&samples[0]); !slices.Equal(got, frozen.Values()) {
			t.Errorf("label values\n got %q\nwant %q", got, frozen.Values())
		}
	})

	t.Run("the stored labels are served, not rebuilt", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "id")
		frozen := rel.Labels()
		f.put(t, rel.Key(), &row{Labels: frozen, AnnouncedAt: store.MillisOf(scrapeAt)})
		rel.Title, rel.ArrURL, rel.EntryURL = "Edited Title", "http://new.example/", "https://new.example/e/21"
		samples := f.scrape(t, f.st, scrapeAt)
		if got := sampleValues(&samples[0]); !slices.Equal(got, frozen.Values()) {
			t.Errorf("after a title and URL change\n got %q\nwant the frozen %q", got, frozen.Values())
		}
	})

	t.Run("the frozen labels survive a restart", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		f := openLedger(t, path)
		a, b := release(21, "sonarr", "a"), release(22, "radarr", "b")
		b.Class = MixedGroup
		f.put(t, a.Key(), openRow(&a))
		f.put(t, b.Key(), &row{Labels: b.Labels(), ResolvedAt: store.MillisOf(scrapeAt.Add(-time.Hour))})
		before := f.scrape(t, f.st, scrapeAt)
		if err := f.st.Close(); err != nil {
			t.Fatal(err)
		}
		g := openLedger(t, path)
		after := g.scrape(t, g.st, scrapeAt)
		if len(before) != 2 || !slices.EqualFunc(before, after, func(x, y measure.Sample) bool {
			return x.Value == y.Value && slices.Equal(x.Labels, y.Labels)
		}) {
			t.Errorf("series changed across a reopen\nbefore %+v\n after %+v", before, after)
		}
	})

	t.Run("one read transaction per scrape", func(t *testing.T) {
		f := newLedger(t)
		for i := range 5 {
			rel := release(200+i, "sonarr", "x")
			f.put(t, rel.Key(), openRow(&rel))
		}
		v := &countingViewer{v: f.st}
		if got := len(f.scrape(t, v, scrapeAt)); got != 5 {
			t.Errorf("%d series, want 5", got)
		}
		if got := v.views.Load(); got != 1 {
			t.Errorf("%d read transactions for one scrape, want 1", got)
		}
	})

	t.Run("one registry follows each commit at its next scrape", func(t *testing.T) {
		f := newLedger(t)
		reg := measure.NewRegistry("")
		if err := reg.Register(f.t.Collector(f.st, func() time.Time { return scrapeAt })); err != nil {
			t.Fatal(err)
		}
		values := func() []float64 {
			t.Helper()
			fams, err := reg.Gather(t.Context())
			if err != nil {
				t.Fatalf("Gather: %v", err)
			}
			var out []float64
			for _, fam := range fams {
				if fam.Name != releaseFinding {
					continue
				}
				for _, s := range fam.Samples {
					out = append(out, s.Value)
				}
			}
			return out
		}
		if got := values(); len(got) != 0 {
			t.Errorf("an empty ledger exports %v, want nothing", got)
		}
		rel := release(21, "sonarr", "x")
		r := openRow(&rel)
		f.put(t, rel.Key(), r)
		if got := values(); !slices.Equal(got, []float64{1}) {
			t.Errorf("after an open row's commit: %v, want [1]", got)
		}
		r.ResolvedAt = store.MillisOf(scrapeAt.Add(-time.Hour))
		f.put(t, rel.Key(), r)
		if got := values(); !slices.Equal(got, []float64{0}) {
			t.Errorf("after its resolve's commit: %v, want [0]", got)
		}
	})

	t.Run("a failed read serves the last run's samples", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "x")
		f.put(t, rel.Key(), openRow(&rel))
		v := &countingViewer{v: f.st}
		reg := measure.NewRegistry("")
		if err := reg.Register(f.t.Collector(v, func() time.Time { return scrapeAt })); err != nil {
			t.Fatal(err)
		}
		scrape := func() []float64 {
			t.Helper()
			fams, err := reg.Gather(t.Context())
			if err != nil {
				t.Fatalf("Gather = %v, want nil", err)
			}
			var out []float64
			for _, fam := range fams {
				if fam.Name == releaseFinding {
					for _, s := range fam.Samples {
						out = append(out, s.Value)
					}
				}
			}
			return out
		}
		if got := scrape(); !slices.Equal(got, []float64{1}) {
			t.Fatalf("first scrape: %v, want [1]", got)
		}
		v.err = errors.New("closed")
		if got := scrape(); !slices.Equal(got, []float64{1}) {
			t.Errorf("a failed read served %v, want the last run's [1]", got)
		}
	})

	t.Run("a failed read before any run serves nothing", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "x")
		f.put(t, rel.Key(), openRow(&rel))
		if got := f.scrape(t, &countingViewer{v: f.st, err: errors.New("closed")}, scrapeAt); len(got) != 0 {
			t.Errorf("exported %+v from a failed first read, want nothing", got)
		}
	})

	t.Run("a row whose class or cause is outside its list is dropped and reported", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(*Labels)
		}{
			{"class", func(l *Labels) { l.Class = "worse_release" }},
			{"cause", func(l *Labels) { l.Class, l.Cause = string(Unverifiable), "order_unknown" }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newLedger(t)
				good, stray := release(21, "sonarr", "good"), release(22, "sonarr", "stray")
				f.put(t, good.Key(), openRow(&good))
				r := openRow(&stray)
				tc.mutate(&r.Labels)
				f.put(t, stray.Key(), r)
				reg := measure.NewRegistry("")
				if err := reg.Register(f.t.Collector(f.st, func() time.Time { return scrapeAt })); err != nil {
					t.Fatal(err)
				}
				fams, err := reg.Gather(t.Context())
				if err == nil {
					t.Error("Gather reported no dropped sample")
				}
				var ids []string
				for _, fam := range fams {
					if fam.Name == releaseFinding {
						for i := range fam.Samples {
							ids = append(ids, sampleValues(&fam.Samples[i])[1])
						}
					}
				}
				if !slices.Equal(ids, []string{"21"}) {
					t.Errorf("served al_id %v, want only the good row's [21]", ids)
				}
			})
		}
	})
}

func TestPutKey(t *testing.T) {
	f := newLedger(t)
	rel := release(21, "sonarr", "x")
	f.put(t, rel.Key(), openRow(&rel))
	if got := len(f.scrape(t, f.st, scrapeAt)); got != 1 {
		t.Fatalf("%d series after putKey, want 1", got)
	}
	f.put(t, rel.Key(), nil)
	if got := len(f.scrape(t, f.st, scrapeAt)); got != 0 {
		t.Errorf("%d series after putKey with no row, want the key deleted", got)
	}
}

func TestKeyEncoding(t *testing.T) {
	for _, k := range []Key{
		keyOf(1, "sonarr", "a"),
		keyOf(21, "", "b"),
		keyOf(1<<40, "radarr-4k", "c"),
	} {
		var c keyCodec
		got, err := c.ParseKey(c.AppendKey(nil, k))
		if err != nil || got != k {
			t.Errorf("round trip of %+v = %+v, %v", k, got, err)
		}
	}
	var c keyCodec
	if _, err := c.ParseKey([]byte{1, 2, 3}); err == nil {
		t.Error("a 3-byte key parsed, want an error")
	}
}
