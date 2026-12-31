package alerting

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

const releaseFinding = "seadex_scout_release_finding"

var scrapeAt = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

type ledgerFixture struct {
	publicURL string
	st        *store.Store
	t         *Tables
	src       Sources
}

func newLedger(t *testing.T) *ledgerFixture {
	t.Helper()
	f := &ledgerFixture{st: storetest.Open(t)}
	f.src = Sources{View: &view.Tables{}, Inputs: &inputs.Tables{}, PublicURL: func() string { return f.publicURL }}
	f.t = New(f.src)
	return f
}

// row is one alerts row beside its id, and the labels its facts give.
type row struct {
	Facts       Release
	Labels      labels
	Releases    []string
	AnnouncedAt store.Millis
	ResolvedAt  store.Millis
	GoneAt      store.Millis
	Forfeited   bool
}

func (f *ledgerFixture) put(t *testing.T, id string, r *row) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		_, err := tx.Exec(`insert into alerts (al_id, arr, finding, facts, announced_at, resolved_at, gone_at, forfeited)
			values (?, ?, ?, ?, ?, ?, ?, ?) on conflict do update set resolved_at = excluded.resolved_at`,
			r.Facts.AniListID, r.Facts.Arr, id, store.JSON(&r.Facts), r.AnnouncedAt, r.ResolvedAt, r.GoneAt, r.Forfeited)
		return err
	})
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
	reg := measure.NewRegistry("seadex_scout")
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

func keyOf(alID int, arr, identity string) string {
	r := release(alID, arr, identity)
	return r.Finding()
}

func openRow(r *Release) *row {
	return &row{Facts: *r, AnnouncedAt: store.MillisOf(scrapeAt.Add(-48 * time.Hour))}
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
			f.put(t, rel.Finding(), r)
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

	t.Run("a series carries its row's 18 labels, empty ones as empty", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "id")
		rel.NyaaURL, rel.EntryURL, rel.Season = "", "", 0
		frozen := rel.labels(rel.Finding())
		f.put(t, rel.Finding(), &row{Facts: rel, AnnouncedAt: store.MillisOf(scrapeAt)})
		samples := f.scrape(t, f.st, scrapeAt)
		if len(samples) != 1 {
			t.Fatalf("%d series, want 1", len(samples))
		}
		var names []string
		for _, l := range samples[0].Labels {
			names = append(names, l.Name)
		}
		if !slices.Equal(names, labelNames()) {
			t.Errorf("label names = %v, want %v", names, labelNames())
		}
		if got := sampleValues(&samples[0]); !slices.Equal(got, frozen.values()) {
			t.Errorf("label values\n got %q\nwant %q", got, frozen.values())
		}
	})

	t.Run("the stored facts are served, not the copy's of now", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "id")
		frozen := rel.labels(rel.Finding())
		f.put(t, rel.Finding(), &row{Facts: rel, AnnouncedAt: store.MillisOf(scrapeAt)})
		rel.Title, rel.ArrURL, rel.EntryURL = "Edited Title", "http://new.example/", "https://new.example/e/21"
		samples := f.scrape(t, f.st, scrapeAt)
		if got := sampleValues(&samples[0]); !slices.Equal(got, frozen.values()) {
			t.Errorf("after a title and URL change\n got %q\nwant the frozen %q", got, frozen.values())
		}
	})

	t.Run("one read transaction per scrape", func(t *testing.T) {
		f := newLedger(t)
		for i := range 5 {
			rel := release(200+i, "sonarr", "x")
			f.put(t, rel.Finding(), openRow(&rel))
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
		reg := measure.NewRegistry("seadex_scout")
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
		f.put(t, rel.Finding(), r)
		if got := values(); !slices.Equal(got, []float64{1}) {
			t.Errorf("after an open row's commit: %v, want [1]", got)
		}
		r.ResolvedAt = store.MillisOf(scrapeAt.Add(-time.Hour))
		f.put(t, rel.Finding(), r)
		if got := values(); !slices.Equal(got, []float64{0}) {
			t.Errorf("after its resolve's commit: %v, want [0]", got)
		}
	})

	t.Run("a failed read serves the last run's samples", func(t *testing.T) {
		f := newLedger(t)
		rel := release(21, "sonarr", "x")
		f.put(t, rel.Finding(), openRow(&rel))
		v := &countingViewer{v: f.st}
		reg := measure.NewRegistry("seadex_scout")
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
		f.put(t, rel.Finding(), openRow(&rel))
		if got := f.scrape(t, &countingViewer{v: f.st, err: errors.New("closed")}, scrapeAt); len(got) != 0 {
			t.Errorf("exported %+v from a failed first read, want nothing", got)
		}
	})

	t.Run("a row whose class or cause is outside its list is dropped and reported", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(*Release)
		}{
			{"class", func(r *Release) { r.Class = "worse_release" }},
			{"cause", func(r *Release) { r.Class, r.Cause = Unverifiable, "order_unknown" }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newLedger(t)
				good, stray := release(21, "sonarr", "good"), release(22, "sonarr", "stray")
				f.put(t, good.Finding(), openRow(&good))
				r := openRow(&stray)
				tc.mutate(&r.Facts)
				f.put(t, stray.Finding(), r)
				reg := measure.NewRegistry("seadex_scout")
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

func TestGet(t *testing.T) {
	f := newLedger(t)
	open, resolved, forfeited := release(21, "sonarr", "open"), release(22, "radarr", "resolved"), release(23, "sonarr", "forfeited")
	f.put(t, open.Finding(), openRow(&open))
	done := openRow(&resolved)
	done.ResolvedAt = store.MillisOf(scrapeAt.Add(-240 * time.Hour))
	f.put(t, resolved.Finding(), done)
	f.put(t, forfeited.Finding(), &row{Facts: forfeited, Forfeited: true})
	for name, tc := range map[string]struct {
		id         string
		alID       int
		resolvedAt time.Time
	}{
		"an open one":                      {id: open.Finding(), alID: 21},
		"one resolved long ago":            {id: resolved.Finding(), alID: 22, resolvedAt: scrapeAt.Add(-240 * time.Hour)},
		"one there at the first check":     {id: forfeited.Finding()},
		"one the ledger never heard about": {id: "000000000000"},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Read(t, f.st, func(r *store.ReadTx) error {
				got, found, err := f.t.Get(r, tc.id)
				if found != (tc.alID != 0) || got.AniListID != tc.alID || !got.ResolvedAt.Equal(tc.resolvedAt) {
					t.Errorf("Get = %+v (found %t), want AniList id %d resolved at %v", got, found, tc.alID, tc.resolvedAt)
				}
				if found && (got.ID != tc.id || !got.AnnouncedAt.Equal(scrapeAt.Add(-48*time.Hour))) {
					t.Errorf("Get = id %s told at %v, want %s at %v", got.ID, got.AnnouncedAt, tc.id, scrapeAt.Add(-48*time.Hour))
				}
				return err
			})
		})
	}
}
