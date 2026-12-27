package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/alerting"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/arrwatch"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/match"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
	"go.etcd.io/bbolt"
	"pgregory.net/rapid"
)

// stamped is one committed test write: the keys it wrote and each one's stamp.
type stamped struct {
	keys []uint64
	seqs []uint64
}

// committedChanges reads every retained change after rev 0 with the
// derived test table's keys each one touched.
func (h *harness) committedChanges(t *rapid.T) map[uint64][]uint64 {
	out := map[uint64][]uint64{}
	err := h.st.View(context.Background(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(0, 1<<20)
		if err != nil {
			return err
		}
		for _, c := range page.Changes {
			for _, sub := range c.Subjects {
				if len(sub) == 9 && sub[0] == harnessDerived.Prefix {
					out[c.Rev] = append(out[c.Rev], binary.BigEndian.Uint64(sub[1:]))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestChangeSequence interleaves every writer that stamps a seq with reads
// and a derived reset: the test writers of each transaction kind, the
// publish of a full check, the entry open check, the settings and override
// saves and the grab log's Apply through the composed daemon; and moves the
// seen mark, which stamps nothing and never stands above the head.
func TestChangeSequence(t *testing.T) {
	base := t.TempDir()
	ids := []int{1, 2, 3, 4, 1001, 1002, 1003}
	rapid.Check(t, func(rt *rapid.T) {
		dir, err := os.MkdirTemp(base, "run")
		if err != nil {
			rt.Fatal(err)
		}
		up := newUpstreamFakes(rt)
		up.setMapping(rt, fixtureDocument(ids))
		p := openPassHarness(rt, dir, up, harnessOptions{testTables: true})
		h := p.h

		ctx := context.Background()
		var writes []stamped
		publishes := map[uint64]uint64{}
		// own holds the run finishes and observations, each in a
		// transaction of its own: revision to the seq it stamped.
		own := map[uint64]uint64{}
		var lastHead uint64
		var mark *triage.Mark
		// sending are the grab records no answer has reached, oldest first.
		var sending []uint64
		nextKey := uint64(1)
		steps := rapid.IntRange(1, 25).Draw(rt, "steps")
		for i := range steps {
			switch rapid.SampledFrom([]string{"write", "concurrent", "publish", "verify", "seen", "finish", "observe", "read", "reset", "filters", "override", "grab"}).Draw(rt, fmt.Sprintf("step%d", i)) {
			case "grab":
				id := uint64(0)
				var d grablog.Delta = grablog.Request{
					Copy: view.Key{Arr: library.ArrSonarr, AniListID: rapid.SampledFrom(ids).Draw(rt, "grab copy")},
					GUID: fmt.Sprintf("guid-%d", i),
				}
				if len(sending) > 0 && rapid.Bool().Draw(rt, "answer") {
					id, sending = sending[0], sending[1:]
					code := rapid.SampledFrom([]string{grablog.AnswerGrabbed, "release_unavailable"}).Draw(rt, "answer code")
					d = grablog.Answered{ID: id, Answer: grablog.Answer{Code: code}}
				}
				if created := applyGrabs(rt, p.c.db.db, p.deps.schema.grabs, d)[0]; created != 0 {
					id = created
					sending = append(sending, id)
				}
				rec, found := grabRecord(rt, p.c.db.db, p.deps.schema.grabs, id)
				if !found || rec.Seq == 0 {
					rt.Fatalf("grab record %d = %+v (found %t), want it stamped", id, rec, found)
				}
				own[p.rev(rt)] = rec.Seq
			case "filters", "override":
				before := p.copies(rt)
				rj := p.drawSave(rt, fmt.Sprintf("step%d", i))
				wantRejudgeStamped(rt, "the save", before, p.copies(rt), rj.Changed, rj.Seq)
				if rj.Changed > 0 {
					own[p.rev(rt)] = rj.Seq
				}
			case "verify":
				if rapid.Bool().Draw(rt, "the arr moved") {
					up.setLibrary(drawFixture(rt, fmt.Sprintf("verify %d", i)).copies)
				}
				id := rapid.SampledFrom(ids).Draw(rt, "entry")
				rev := p.rev(rt)
				if _, err := p.c.scout.VerifyEntry(ctx, p.c.db.state, id); err != nil {
					rt.Fatalf("VerifyEntry(%d): %v", id, err)
				}
				if revs := p.revisionsSince(rt, rev); len(revs) != 0 {
					rt.Fatalf("the entry check of %d committed revisions %v, want none", id, revs)
				}
			case "seen":
				m := p.moveSeen(rt, mark, rapid.Uint64Range(0, lastHead+2).Draw(rt, "cursor"))
				mark = &m
			case "finish":
				rev, seq := p.finishRun(rt)
				own[rev] = seq
			case "observe":
				rev, seq := p.observeRadarr(rt)
				own[rev] = seq
			case "write":
				op := rapid.SampledFrom(harnessOps).Draw(rt, "op")
				n := rapid.IntRange(1, 4).Draw(rt, "rows")
				keys := keyRange(&nextKey, n)
				seqs, err := h.write(ctx, op, keys...)
				if err != nil {
					rt.Fatalf("%s: %v", op.Name, err)
				}
				writes = append(writes, stamped{seqs: seqs, keys: keys})
			case "concurrent":
				n := rapid.IntRange(2, 6).Draw(rt, "writers")
				batch := make([]stamped, n)
				errs := make([]error, n)
				var wg sync.WaitGroup
				for j := range batch {
					batch[j].keys = keyRange(&nextKey, 1)
					wg.Go(func() { batch[j].seqs, errs[j] = h.write(ctx, opTestObserve, batch[j].keys...) })
				}
				wg.Wait()
				for _, err := range errs {
					if err != nil {
						rt.Fatalf("concurrent %s: %v", opTestObserve.Name, err)
					}
				}
				writes = append(writes, batch...)
			case "publish":
				f := drawFixture(rt, fmt.Sprintf("publish %d", i))
				if len(f.entries) == 0 {
					// SeaDex is never empty: seadexapi refuses an empty catalogue.
					f.entries[f.copies[0].ID] = gib
				}
				p.clock.advance(time.Hour)
				updated := map[int]time.Time{}
				for id := range f.entries {
					updated[id] = p.clock.now()
				}
				up.setEntries(f.entries, updated)
				up.setLibrary(f.copies)
				before, rev := p.copies(rt), p.rev(rt)
				p.run(ctx, passes.KindFull)
				after := p.copies(rt)
				for _, c := range f.copies {
					if p.routedAway(rt, c.ID) {
						continue
					}
					if _, ok := after[c.key()]; !ok {
						rt.Fatalf("the publish judged no copy for %v", c.key())
					}
				}
				var seq uint64
				for k, c := range after {
					if old, ok := before[k]; ok && old.StateSeq == c.StateSeq {
						continue
					}
					if seq == 0 {
						seq = c.StateSeq
					} else if c.StateSeq != seq {
						rt.Errorf("one publish stamps two values: %d and %d (on %v)", seq, c.StateSeq, k)
					}
				}
				if seq == 0 {
					break
				}
				var publish []uint64
				err := p.c.db.db.View(ctx, func(r *bolttable.ReadTx) error {
					page, err := r.Since(rev, 1000)
					for _, c := range page.Changes {
						if slices.ContainsFunc(c.Subjects, func(s bolttable.Subject) bool { return s[0] == store.Copies.Prefix }) {
							publish = append(publish, c.Rev)
						}
					}
					return err
				})
				if err != nil || len(publish) != 1 {
					rt.Fatalf("the publish wrote copies in revisions %v (%v), want one", publish, err)
				}
				publishes[publish[0]] = seq
			case "read":
				err := h.st.View(ctx, func(r *bolttable.ReadTx) error {
					head, err := h.st.SeqHead(r)
					if err != nil {
						return err
					}
					err = h.derived.Scan(r, bolttable.Range{}, func(k uint64, v *harnessRow) (bool, error) {
						if v.Seq > head {
							rt.Errorf("a read at head %d sees row %d stamped %d", head, k, v.Seq)
						}
						return true, nil
					})
					if err != nil {
						return err
					}
					err = p.deps.schema.grabs.BySeq(r, &bolttable.Range{}, func(rec *grablog.Record) (bool, error) {
						if rec.Seq > head {
							rt.Errorf("a read at head %d sees grab record %d stamped %d", head, rec.ID, rec.Seq)
						}
						return true, nil
					})
					if err != nil {
						return err
					}
					return p.deps.schema.view.Each(r, func(k view.Key, c *view.Copy) bool {
						if c.StateSeq > head {
							rt.Errorf("a read at head %d sees copy %v stamped %d", head, k, c.StateSeq)
						}
						return true
					})
				})
				if err != nil {
					rt.Fatal(err)
				}
			case "reset":
				p.reopen(rt, harnessOptions{testTables: true, derivedVersion: h.opts.derivedVersion + 1})
				h = p.h
				// The start transaction answered them (G5).
				sending = nil
				if len(h.st.OpenReport().Reset) != 1 {
					rt.Fatalf("the derived format change reset %+v", h.st.OpenReport().Reset)
				}
			}
			var head uint64
			if err := h.st.View(ctx, func(r *bolttable.ReadTx) (err error) { head, err = h.st.SeqHead(r); return err }); err != nil {
				rt.Fatal(err)
			}
			if head < lastHead {
				rt.Fatalf("the sequence head fell from %d to %d", lastHead, head)
			}
			lastHead = head
			if mark != nil {
				got, found := p.seen(rt)
				if !found || got.Seq != mark.Seq || !got.At.Equal(mark.At) || got.Seq > head {
					rt.Fatalf("the seen mark = %+v (found %t) at head %d, want %+v unchanged and at most the head", got, found, head, *mark)
				}
			}
		}

		seqOf := map[uint64]uint64{}
		for _, w := range writes {
			for i, k := range w.keys {
				seqOf[k] = w.seqs[i]
			}
		}
		stamps := maps.Clone(publishes)
		maps.Copy(stamps, own)
		for rev, keys := range h.committedChanges(rt) {
			seq := seqOf[keys[0]]
			for _, k := range keys[1:] {
				if seqOf[k] != seq {
					rt.Errorf("revision %d stamps two values: key %d has %d, key %d has %d", rev, keys[0], seq, k, seqOf[k])
				}
			}
			if copySeq, ok := stamps[rev]; ok && copySeq != seq {
				rt.Errorf("revision %d stamps %d on the test rows and %d on the copies", rev, seq, copySeq)
			}
			stamps[rev] = seq
		}
		var prev uint64
		for _, rev := range slices.Sorted(maps.Keys(stamps)) {
			if stamps[rev] <= prev {
				rt.Errorf("revision %d stamps %d, not above the earlier revision's %d", rev, stamps[rev], prev)
			}
			prev = stamps[rev]
		}
	})
}

// revisionsSince lists the revisions committed after rev.
func (p *passHarness) revisionsSince(t harnessT, rev uint64) []uint64 {
	t.Helper()
	var revs []uint64
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) error {
		page, err := r.Since(rev, 1000)
		for _, c := range page.Changes {
			revs = append(revs, c.Rev)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return revs
}

// seen reads the owner's seen mark.
func (p *passHarness) seen(t harnessT) (m triage.Mark, found bool) {
	t.Helper()
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		m, found, err = p.deps.schema.triage.Seen(r, seenUser)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, found
}

// moveSeen sets the owner's mark to the head when was is nil, as the
// account's creation does, and otherwise marks seen up to cursor. It wants
// the stored mark (min(cursor, head), kept only when above was) and
// a write that stamps no seq, and returns the stored mark.
func (p *passHarness) moveSeen(t harnessT, was *triage.Mark, cursor uint64) triage.Mark {
	t.Helper()
	now := p.clock.now().Truncate(time.Millisecond)
	var head uint64
	err := p.c.db.db.Write(t.Context(), opTestAction, func(tx *store.Tx) (err error) {
		if head, err = tx.Head(); err != nil {
			return err
		}
		if was == nil {
			return p.deps.schema.triage.InitSeen(tx, seenUser, now)
		}
		_, err = p.deps.schema.triage.MarkSeen(tx, seenUser, cursor, now)
		return err
	})
	if err != nil {
		t.Fatalf("moving the seen mark to %d: %v", cursor, err)
	}
	want := triage.Mark{Seq: head, At: now}
	if was != nil {
		if want.Seq = min(cursor, head); want.Seq <= was.Seq {
			want = *was
		}
	}
	got, found := p.seen(t)
	if !found || got.Seq != want.Seq || !got.At.Equal(want.At) {
		t.Fatalf("seen mark after %+v and cursor %d at head %d = %+v (found %t), want %+v", was, cursor, head, got, found, want)
	}
	var after uint64
	err = p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { after, err = p.c.db.db.SeqHead(r); return err })
	if err != nil {
		t.Fatal(err)
	}
	if after != head {
		t.Fatalf("moving the seen mark moved the head from %d to %d", head, after)
	}
	return got
}

// testRunIDs gives startedRun's ids, far above the ones a harness executor
// gives, so a pass the harness runs later never meets a test's row.
var testRunIDs atomic.Uint64

func init() { testRunIDs.Store(1 << 32) }

// startedRun is an open run row of kind from src, queued and started at at.
func startedRun(kind passes.Kind, src passes.Source, at time.Time) *passes.Record {
	return &passes.Record{
		Queued: at, Started: at, Kind: kind, Trigger: src, Phase: passes.PhaseStarted, ID: testRunIDs.Add(1),
	}
}

// finishedRun writes rec's start row and its finish f in tx.
func finishedRun(tx *store.Tx, runs *passes.Tables, rec *passes.Record, f *passes.Finish) error {
	if err := runs.Begin(tx, rec); err != nil {
		return err
	}
	rec.Finish = *f
	_, err := runs.Finish(tx, rec)
	return err
}

// finishRun starts a quick check in one transaction and finishes it in a
// second, and returns the finish's revision and the seq its run row holds.
func (p *passHarness) finishRun(t *rapid.T) (rev, seq uint64) {
	ctx := context.Background()
	runs := p.c.db.runs
	rec := startedRun(passes.KindQuick, passes.SourceTimer, p.clock.now())
	id := rec.ID
	err := p.c.db.db.Write(ctx, passes.OpRunStart, func(tx *store.Tx) error { return runs.Begin(tx, rec) })
	if err != nil {
		t.Fatal(err)
	}
	err = p.c.db.db.Write(ctx, passes.OpRunFinish, func(tx *store.Tx) error {
		rec.Finish = passes.Finish{At: p.clock.now(), Result: passes.ResultOK}
		_, err := runs.Finish(tx, rec)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var stored passes.Record
	err = p.c.db.db.View(ctx, func(r *bolttable.ReadTx) error {
		var err error
		stored, _, err = runs.Run(r, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return p.rev(t), stored.Seq
}

// observeRadarr observes radarr's walk as complete when its problem episode
// is open and as failed when none is, so the write ends or opens one, and
// returns the write's revision and the seq of the newest episode.
func (p *passHarness) observeRadarr(t *rapid.T) (rev, seq uint64) {
	ctx := context.Background()
	health := p.c.db.health
	var open bool
	err := p.c.db.db.View(ctx, func(r *bolttable.ReadTx) (err error) {
		_, open, err = health.OpenEpisode(r, "arr:radarr")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	failed := !open
	facts := healthstate.ArrFacts{Walk: healthstate.WalkComplete, Configured: true}
	var failure *arrwalk.ArrFailure
	if failed {
		facts.Walk = healthstate.WalkFailed
		failure = &arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}
	}
	err = p.c.db.db.Write(ctx, opTestObserve, func(tx *store.Tx) error {
		_, err := health.ObserveArr(tx, "radarr", facts, failure, p.clock.now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = p.c.db.db.View(ctx, func(r *bolttable.ReadTx) error {
		eps, err := health.Episodes(r, "arr:radarr")
		for _, e := range eps {
			seq = max(seq, e.Seq)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return p.rev(t), seq
}

func keyRange(next *uint64, n int) []uint64 {
	keys := make([]uint64, n)
	for i := range keys {
		keys[i] = *next
		*next++
	}
	return keys
}

// rowTypeViolations lists the fields of row type typ that break canonical
// encoding: a slice or map without omitempty, a pointer, a float, a time.Time.
func rowTypeViolations(typ reflect.Type) []string {
	var out []string
	var walk func(t reflect.Type, at string, omitempty bool)
	walk = func(t reflect.Type, at string, omitempty bool) {
		switch t.Kind() {
		case reflect.Pointer:
			out = append(out, at+": a pointer")
		case reflect.Float32, reflect.Float64:
			out = append(out, at+": a float")
		case reflect.Slice, reflect.Map:
			if !omitempty {
				out = append(out, at+": a "+t.Kind().String()+" without omitempty")
			}
			if t.Kind() == reflect.Map {
				walk(t.Key(), at+"[key]", true)
			}
			walk(t.Elem(), at+"[]", true)
		case reflect.Struct:
			if t == reflect.TypeFor[time.Time]() {
				out = append(out, at+": a time.Time")
				return
			}
			for f := range t.Fields() {
				tag := f.Tag.Get("json")
				if !f.IsExported() || tag == "-" {
					continue
				}
				_, opts, _ := strings.Cut(tag, ",")
				walk(f.Type, at+"."+f.Name, slices.Contains(strings.Split(opts, ","), "omitempty"))
			}
		default:
		}
	}
	walk(typ, typ.String(), true)
	return out
}

type timeRow struct {
	At time.Time `json:"at"`
}

func (*timeRow) Canonicalize() {}

func TestRowTypesCanonical(t *testing.T) {
	t.Run("every row type of the schema", func(t *testing.T) {
		s, _, _, err := harnessSchema(1)
		if err != nil {
			t.Fatal(err)
		}
		types := s.schema.ValueTypes()
		if len(types) == 0 {
			t.Fatal("the schema registers no row type")
		}
		for _, typ := range types {
			for _, v := range rowTypeViolations(typ) {
				t.Error(v)
			}
		}
	})

	t.Run("a registered row type holding a time.Time is refused", func(t *testing.T) {
		s, _, _, err := harnessSchema(1)
		if err != nil {
			t.Fatal(err)
		}
		spec := store.TableSpec{Namespace: harnessDerivedNS, Name: "times", Prefix: 0xD2}
		if _, err := store.Define[uint64, timeRow](s.schema, spec, bolttable.Uint64Key{}, 1); err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, typ := range s.schema.ValueTypes() {
			found = append(found, rowTypeViolations(typ)...)
		}
		if want := []string{"main.timeRow.At: a time.Time"}; !slices.Equal(found, want) {
			t.Errorf("violations = %v, want %v", found, want)
		}
	})

	t.Run("each other broken field is refused", func(t *testing.T) {
		type broken struct {
			Ptr   *int           `json:"ptr,omitempty"`
			Tags  []string       `json:"tags"`
			Index map[string]int `json:"index"`
			Ratio float64        `json:"ratio"`
			Parts []struct {
				Times []time.Time `json:"times,omitempty"`
			} `json:"parts,omitempty"`
		}
		got := rowTypeViolations(reflect.TypeFor[broken]())
		want := []string{
			"main.broken.Ptr: a pointer",
			"main.broken.Tags: a slice without omitempty",
			"main.broken.Index: a map without omitempty",
			"main.broken.Ratio: a float",
			"main.broken.Parts[].Times[]: a time.Time",
		}
		if !slices.Equal(got, want) {
			t.Errorf("violations = %v, want %v", got, want)
		}
	})
}

var opGoldenSeq = store.Op{Name: "golden.seq", Kind: store.KindAction}

const goldenPath = "testdata/format.golden"

// goldenFeedInfo makes 154587 a film filed under no Sonarr series, so the
// feed offers its release to Radarr and withholds it from Sonarr.
var goldenFeedInfo = indexer.FeedInfo{Entry: func(alID int) indexer.EntryInfo {
	if alID == 154587 {
		return indexer.EntryInfo{Kind: indexer.KindMovie, Withheld: indexer.WithheldSeriesNotInSonarr}
	}
	return indexer.EntryInfo{}
}}

// TestFormatGolden pins every namespace's digest, every table's key and
// value bytes for the fixture rows, and every table's place in the file.
// Regenerate with UPDATE_GOLDEN=1 go test -run '^TestFormatGolden$' .
func TestFormatGolden(t *testing.T) {
	var got []byte
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		ss, err := newStoreSchema(time.Now)
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(path, ss.schema, store.Options{Build: "golden"})
		if err != nil {
			t.Fatal(err)
		}
		err = st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			if _, err := tx.Seq(); err != nil {
				return err
			}
			if err := writeInputsFixture(tx, ss.inputs); err != nil {
				return err
			}
			if err := writeRunsFixture(tx, ss.runs); err != nil {
				return err
			}
			if err := writeHealthFixture(tx, ss.health); err != nil {
				return err
			}
			if err := writeViewFixture(tx, ss.view); err != nil {
				return err
			}
			if err := writeUserFixture(tx, &ss); err != nil {
				return err
			}
			if err := writeAlertsFixture(tx, &ss); err != nil {
				return err
			}
			if err := writeTelemetryFixture(tx, ss.telemetry); err != nil {
				return err
			}
			if err := writeGrabFixture(tx, ss.grabs, ss.batches); err != nil {
				return err
			}
			if err := writeWatchFixture(tx, ss.watch); err != nil {
				return err
			}
			return writeTriageFixture(tx, ss.triage)
		})
		if err != nil {
			t.Fatal(err)
		}
		publishFeed(t, st, ss, []seadex.Entry{feedRelease(21519, "2")}, goldenFeedInfo)
		publishFeed(t, st, ss, []seadex.Entry{feedRelease(21519, "2"), feedRelease(154587, "1")}, goldenFeedInfo)
		err = st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			_, err := tx.Seq()
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		err = st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			_, err := ss.triage.MarkSeen(tx, goldenOwner, math.MaxUint64, time.Date(2000, 1, 1, 0, 0, 1, 0, time.UTC))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := writeCallsFixture(t.Context(), st, ss.telemetry); err != nil {
			t.Fatalf("writing the call buckets fixture: %v", err)
		}
		acc := accounts.New(st, ss.accounts, ss.triage.InitSeen)
		written, err := writeAccountsFixture(t.Context(), acc)
		if err != nil {
			t.Fatalf("writing the accounts fixture: %v", err)
		}
		if d, err := readAccountsFixture(t.Context(), acc, &written); err != nil || d != "" {
			t.Errorf("the accounts fixture reads back with %s differing (%v)", d, err)
		}
		methods, err := writeMethodsFixture(t.Context(), acc, written.user.ID)
		if err != nil {
			t.Fatalf("writing the account methods fixture: %v", err)
		}
		if d, err := readMethodsFixture(t.Context(), acc, &methods); err != nil || d != "" {
			t.Errorf("the account methods fixture reads back with %s differing (%v)", d, err)
		}
		log, err := writeSecurityLogFixture(t.Context(), acc)
		if err != nil {
			t.Fatalf("writing the security log fixture: %v", err)
		}
		if d, err := readSecurityLogFixture(t.Context(), acc, &log); err != nil || d != "" {
			t.Errorf("the security log fixture reads back with %s differing (%v)", d, err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		got = append(dumpFile(t, path), declarations(ss.schema)...)
	})

	t.Run("the fixture rows hold what was written", func(t *testing.T) {
		for _, want := range []string{
			`{"head":2}`,
			`{"count":1}`,
			`"notes":"BD over TV"`,
			`"theoretical_best":"a remux"`,
			`{"items":1}`,
			`{"tag":"v2026.11.01","refused_tag":"v2026.10.30","refused_reason":"refresh checksum mismatch","refused_by":{"max_document_bytes":1,"version":2,"max_rows":2,"max_row_bytes":3,"max_episodes":4}}`,
			`{"label":"Dual Audio","first_seen":946684800000,"torrents":1}`,
			`"title":"Show - 01 (1080p) [G]"`,
			`"nyaa":1`,
			`"verdict":"have_alt"`,
			`{"withheld":"series_not_in_sonarr"}`,
			`{"title":"Show - 01 (1080p) [G]","category":2000}`,
			`{"title":"Show - 01 (1080p) [G]","category":5070}`,
			`"place_cause":"order_not_in_order"`,
			`"shape":"hidden","last_change":"added","title":"Frieren","hidden_reason":"other_copy_judged"`,
			`"kept_reason":"anilist_failed"`,
			`"baseline":true`,
			`{"parts":{"filters":3},"build":"golden","overrides":2}`,
			`"reasons":{"walk-failed":0},"skipped":{"radarr":{"reason":"walk-failed","failure":{"code":"arr_status","status":503,"transient":true}}}`,
			`"durations_ms":{"publish":2000,"walk":1000}`,
			`"kind":"full","trigger":"timer","phase":"publish","result":"degraded"`,
			`"counts":{"judged":3,"changed":1}`,
			`"compared":true,"baseline":true`,
			`"completed":1,"completed_at":946684800000`,
			`"state":"failing","reason":"walk_failed","arr":"radarr","failure":{"code":"arr_status","status":503,"transient":true}`,
			`"arr":{"walk":"walk-failed","configured":true}`,
			`"arr":{"walk":"partial","unread":[{"failure":{"code":"arr_status","status":503,"transient":true},"arr_id":7}],"partial_streak":1,"unread_more":3,"configured":true}`,
			`"changed_at":946684800000`,
			`"seadex":{"catalogue_failures":1,"last_failed":true}`,
			`{"component":"arr:radarr","arr":"radarr","reason":"walk_failed","worst":"failing"`,
			`{"release_key":"rk1","action":"better_release","groups":["alpha","zeta"],"at":946684800000}`,
			`{"seq":2,"at":946684801000,"prev_seq":1,"prev_at":946684800000}`,
			`{"connections":{"sonarr":{"url":"http://sonarr.example.com:8989","public_url":"https://sonarr.example.com","enabled":true}},"version":1,"saved_at":946684800000}`,
			`"filters":{"exclude_tags":{"broken":["feed","findings"]},"ignore":[5,9],"require_dual_audio":true}`,
			`{"display":{"columns":["title","verdict"],"include_alt_upgrades":true},"version":1,"saved_at":946684800000}`,
			`"expected_callers":[{"arr":"sonarr","route":"prowlarr","env_key":true,"recorded_at":946684800000}]`,
			`"public_url":"https://seadex.example.com"`,
			`{"tvdb_id":424536,"season_tvdb":1,"version":1,"saved_at":946684800000}`,
			`"name":"sonarr","prefix":"sxs_","suffix":"a1b2"`,
			`{"kind":"request","scope":"nyaa","function":"search","class":"movies","outcome":"answered","q":"Frieren","season":"1","ep":"2","client":"192.0.2.10","at":946684800000,"duration_us":1500,"key_id":7,"returned":2,"curated":1,"catalogue":1,"identity_conflicts":1,"placeholder":true,"truncated":true}`,
			`{"kind":"request","scope":"ab","function":"rss","class":"tv","outcome":"rejected","reason":"bad_apikey","at":946684800000}`,
			`{"kind":"dropped","at":946684800000,"dropped":3}`,
			`{"failures":{"auth":1},"latency":[2,1,0,0,0,0,0],"calls":2,"attempts":3,"retries":1,"waits":1}`,
			`"download_id":"ABCDEF","step":"downloading","queue":"listed","episodes":[1],"rejections":["Custom format score","Not an upgrade"],"answer":{"code":"grabbed"}`,
			`"created_at":946684800000,"item_id":7,"batch_id":1,"seq":1`,
			`"grab_anyway":true}`,
			`"end":"refused","answer":{"code":"arr_refused","failure":{"code":"arr_status","status":400}}`,
			`"download_id":"ABCDEF","state":"downloading","al_id":154587,"item_id":7`,
			`{"percent":75}`,
			`"state":"interrupted","credential_kind":"session","credential_id":"session-1"`,
			`"state":"grabbed","offer_id":"offer-1","title":"[Zeta] Frieren - 01","indexer":"seadex-scout (Nyaa)","verdict":"have_alt","rejections":["Not an upgrade"],"al_id":154587,"offer_index":2`,
			`"state":"review","reason":"interrupted","al_id":21519`,
			`"state":"running","credential_kind":"key","credential_id":"7"`,
			`{"overlap_ids":[41,42],"backfill":{"read_at":946684800000,"at":946684800000,"oldest":946681200000,"seq":1,"top_id":3,"count":1},"history_date":946681500000,"history_id":42}`,
			`{"backfill":{"read_at":946684800000,"count":0}}`,
			`{"read_at":946684800000}`,
			`{"failure":{"code":"arr_status","status":503,"transient":true},"read_at":946684800000,"failing_since":946684860000}`,
			`{"state":"ok","arr":"sonarr","since":946684800000}`,
			`"password_hash":"$argon2id$golden","role":"admin","oidc_issuer":"https://idp.example.org","oidc_subject":"subject-1"`,
			`"enabled":false}`,
			`"token_hash":"golden-session-hash","auth_method":"passkey"`,
			`"step_up_time":946684860000,`,
			`"absolute_cap_ns":7200000000000,"multi_factor":true}`,
			`"key_hash":"golden-key-hash"`,
			`"scopes":[{"v":"read","i":0},{"v":"operate","i":1}]`,
			`"discoverable_set":true,"discoverable":true`,
			`{"locked_at":946684800000,"count":5,"locked":true,"unreported":true}`,
			`"purpose":"invite","role":"admin","username":"invitee"`,
			`"expires_at":946688400000,"issued_by_key":1}`,
			`{"sealed":"golden-sealed-totp","created_at":946684800000,"last_step":31556926}`,
			`{"hash":"golden-recovery-hash","created_at":946684800000}`,
			`{"hash":"golden-temporary-hash","created_at":946684800000,"expires_at":946688400000,"dormant":true}`,
			`{"mode":1}`,
			`{"labels":{},"forfeited":true}`,
			`{"labels":{"class":"better_release","al_id":"21519","arr":"radarr","finding":"`,
			`"title":"Kimi no Na wa","recommended_group":"Alpha","ab_tracker":"AnimeBytes","seadex_url":"https://seadex.moe/21519/","arr_url":"https://radarr.example.com/movie/9","nyaa_url":"https://nyaa.si/view/1","ab_url":"https://animebytes.tv/torrent/1","entry_url":"https://seadex.example.com/entry/21519#radarr","seadex_tags":"best"},"releases":["a1","d4"],"announced_at":946684800000}`,
		} {
			if !bytes.Contains(got, []byte(hex.EncodeToString([]byte(want)))) {
				t.Errorf("the dump holds no value %s", want)
			}
		}
	})

	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(goldenPath, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read %s: %v; regenerate with UPDATE_GOLDEN=1 go test -run '^TestFormatGolden$' .", goldenPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the stored format differs from %s; bump the codec or index version if the change is real, then regenerate with UPDATE_GOLDEN=1 go test -run '^TestFormatGolden$' .\n%s", goldenPath, lineDiff(want, got))
	}
}

// writeInputsFixture writes one row of every inputs table.
func writeInputsFixture(tx *store.Tx, in *inputs.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	entry := seadex.Entry{
		AniListID: 154587, Notes: "BD over TV", TheoreticalBest: "a remux",
		Torrents: []seadex.Torrent{{
			ReleaseGroup: "Zeta", Tracker: "Nyaa", InfoHash: "b2", URL: "https://nyaa.si/view/2", IsBest: true, DualAudio: true,
			Files: []seadex.File{{Name: "Frieren - 01.mkv", Length: 800}}, Tags: []string{"Dual Audio"},
		}},
	}
	if err := in.ReplaceCatalogue(tx, []seadex.Entry{entry}, 1, at); err != nil {
		return err
	}
	item := library.Item{
		Arr: library.ArrSonarr, ArrID: 7, Title: "Frieren", TvdbID: 424536, HasFile: true, Groups: []string{"zeta"},
		SeasonGroups: map[int][]string{1: {"zeta"}}, FileBytes: map[int]int64{11: 800},
		Listed: map[int]map[int]library.ListedEpisode{1: {1: {Group: "zeta", HasFile: true}}},
		Order:  &library.Order{Type: "dvd", Name: "DVD"},
	}
	if err := in.ReplaceLibrary(tx, library.ArrSonarr, []library.Item{item}); err != nil {
		return err
	}
	cache := mapping.Cache{
		Tag: "v2026.11.01", RefusedTag: "v2026.10.30", RefusedReason: "refresh checksum mismatch",
		RefusedBy: mapping.Reader{Version: 2, Limits: mapread.Limits{MaxDocumentBytes: 1, MaxRows: 2, MaxRowBytes: 3, MaxEpisodes: 4}},
		Records:   []mapping.Record{{AniListID: 154587, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1, AniDBID: 17617}},
		Mappings:  map[int]mapping.Mapping{17617: {Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 28}}, SeasonsTvdb: 424536}},
	}
	if err := in.ReplaceMappingCache(tx, &cache); err != nil {
		return err
	}
	memo := match.Memo{Entries: map[int]match.MemoEntry{154587: {Titles: []string{"Sousou no Frieren"}, Year: 2023, Expiry: at}}}
	if err := in.ReplaceMemo(tx, &memo); err != nil {
		return err
	}
	return in.ApplyCensus(tx, []inputs.TagCount{{Tag: "dual audio", Label: "Dual Audio", Torrents: 1}}, func(string) bool { return false }, at)
}

// writeRunsFixture writes one finished full check with every field of the
// finish set, which also writes runs_latest.
func writeRunsFixture(tx *store.Tx, runs *passes.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	rec := startedRun(passes.KindFull, passes.SourceTimer, at)
	rec.ID = 1
	if err := runs.Begin(tx, rec); err != nil {
		return err
	}
	rec.Phase, rec.Step = "publish", passes.Step{N: 8, Of: 8}
	failure := arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 503, Transient: true}
	rec.Finish = passes.Finish{
		At: at, FetchAt: at, Result: passes.ResultDegraded, Reasons: []string{"walk-failed"},
		Skipped:   []passes.Skip{{Arr: "radarr", Reason: "walk-failed", Failure: failure}},
		Partial:   map[string]int{"sonarr": 2},
		Durations: map[passes.Phase]time.Duration{"walk": time.Second, "publish": 2 * time.Second},
		Feed:      passes.FeedCounts{PerTracker: map[string]int{"nyaa": 1}, New: 1, HeldAB: 1},
		Counts:    passes.Counts{Judged: 3, Changed: 1},
		Compared:  true, Baseline: true,
	}
	_, err := runs.Finish(tx, rec)
	return err
}

// writeHealthFixture writes a condition, an observation of two parts and an
// open problem episode.
func writeHealthFixture(tx *store.Tx, h *healthstate.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	failure := arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 503, Transient: true}
	if _, err := h.ObserveArr(tx, "radarr", healthstate.ArrFacts{Walk: healthstate.WalkFailed, Configured: true}, &failure, at); err != nil {
		return err
	}
	partial := healthstate.ArrFacts{
		Walk: healthstate.WalkPartial, PartialStreak: 1, Configured: true, UnreadMore: 3,
		Unread: []healthstate.SeriesFailure{{ArrID: 7, Failure: failure}},
	}
	if _, err := h.ObserveArr(tx, "sonarr", partial, nil, at); err != nil {
		return err
	}
	_, err := h.ObserveSeaDex(tx, healthstate.SeaDexFacts{CatalogueFailures: 1, Observed: true, LastFailed: true}, at)
	return err
}

// writeTelemetryFixture writes an answered request with every field, a
// rejected one, and a dropped row.
func writeTelemetryFixture(tx *store.Tx, tel *telemetry.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	recs := []telemetry.Request{
		{
			At: at, Duration: 1500 * time.Microsecond, Scope: "nyaa", Function: telemetry.FunctionSearch,
			Class: telemetry.ClassMovies, Key: telemetry.Key{ID: 7}, Outcome: telemetry.OutcomeAnswered,
			Query: "Frieren", Season: "1", Episode: "2", Returned: 2, Curated: 1, Catalogue: 1,
			IdentityConflicts: 1, Placeholder: true, Truncated: true, Client: "192.0.2.10",
		},
		{
			At: at, Scope: "ab", Function: telemetry.FunctionRSS, Class: telemetry.ClassTV,
			Outcome: telemetry.OutcomeRejected, Reason: telemetry.ReasonBadKey,
		},
	}
	return tel.Append(tx, recs, 3, at)
}

// writeCallsFixture folds two SeaDex calls into the bubble's first hour: one
// retried after a 429 and answered, one refused with a 401.
func writeCallsFixture(ctx context.Context, st *store.Store, tel *telemetry.Tables) error {
	folder := telemetry.NewFolder(st, tel, time.Now)
	obs := folder.Calls("seadex")
	obs.Attempt(httpclient.Attempt{Number: 1, Status: http.StatusTooManyRequests, Duration: 120 * time.Millisecond, Wait: time.Second})
	obs.Attempt(httpclient.Attempt{Number: 2, Status: http.StatusOK, Duration: 80 * time.Millisecond})
	obs.Outcome(httpclient.Outcome{Attempts: 2})
	obs.Attempt(httpclient.Attempt{Number: 1, Status: http.StatusUnauthorized, Duration: 20 * time.Millisecond})
	obs.Outcome(httpclient.Outcome{Attempts: 1, Err: &httpclient.StatusError{Code: http.StatusUnauthorized}})
	return folder.Flush(ctx)
}

// writeGrabFixture writes a web UI grab of a batch followed into the queue,
// an attempt the arr refused, the batch closed interrupted with its grabbed
// line, and a running batch started by an API key.
func writeGrabFixture(tx *store.Tx, g *grablog.Tables, b *arrcmd.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	frieren := view.Key{Arr: library.ArrSonarr, AniListID: 154587}
	kimi := view.Key{Arr: library.ArrSonarr, AniListID: 21519}
	cut, err := b.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "session-1"}, []view.Key{frieren, kimi})
	if err != nil {
		return err
	}
	const guid = "https://nyaa.si/view/2"
	grab, err := g.Apply(tx, grablog.Request{
		Copy: frieren, FeedItem: "nyaa:2", Release: "b2", Tier: "best", Title: "[Zeta] Frieren - 01",
		Indexer: "seadex-scout (Nyaa)", GUID: guid, ItemID: 7,
		Attempt: grablog.Attempt{Verdict: "have_alt", Rejections: []string{"Not an upgrade", "Custom format score"}, BatchID: cut, GrabAnyway: true},
	})
	if err != nil {
		return err
	}
	refused, err := g.Apply(tx, grablog.Request{Copy: kimi, ItemID: 8, GUID: "https://nyaa.si/view/1", Title: "[Alpha] Kimi no Na wa"})
	if err != nil {
		return err
	}
	deltas := []grablog.Delta{
		grablog.Answered{ID: grab, Answer: grablog.Answer{Code: grablog.AnswerGrabbed}},
		grablog.HistoryGrab{Date: at, TickStart: at, Copy: frieren, Arr: library.ArrSonarr, GUID: guid, DownloadID: "ABCDEF", Episode: 1, ItemID: 7},
		grablog.Listed{Arr: library.ArrSonarr, DownloadID: "ABCDEF", Tracked: "downloading", Size: 1000, SizeLeft: 250},
		grablog.Answered{ID: refused, Answer: grablog.Answer{Code: "arr_refused", Failure: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 400}}},
	}
	for _, d := range deltas {
		if _, err := g.Apply(tx, d); err != nil {
			return err
		}
	}
	line := arrcmd.Line{
		State: arrcmd.LineGrabbed, OfferID: "offer-1", OfferIndex: 2,
		Offered: arrcmd.Offered{Title: "[Zeta] Frieren - 01", Indexer: "seadex-scout (Nyaa)", Verdict: "have_alt", Rejections: []string{"Not an upgrade"}},
	}
	if err := b.SetLine(tx, cut, 0, &line); err != nil {
		return err
	}
	if err := b.CloseInterrupted(tx); err != nil {
		return err
	}
	_, err = b.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialKey, ID: "7"}, []view.Key{kimi})
	return err
}

// writeWatchFixture writes Radarr's first read, a film grabbed and imported
// inside the history overlap, and Sonarr's, which found no grab and lists
// writeGrabFixture's download, then a Sonarr tick a minute later whose
// queue read failed.
func writeWatchFixture(tx *store.Tx, w *arrwatch.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	film := arrwatch.Reads{Start: at, History: []arrwatch.HistoryRecord{
		{
			Date: at.Add(-time.Hour), GUID: "https://nyaa.si/view/3", DownloadID: "FILM", Title: "[Beta] Kimi no Na wa",
			Indexer: "Nyaa", InfoURL: "https://nyaa.si/view/3", Source: arrapi.SourceRSS, Event: arrwatch.EventGrabbed, ID: 41, Item: 8,
		},
		{Date: at.Add(-time.Hour + 5*time.Minute), DownloadID: "FILM", Event: arrwatch.EventImported, ID: 42, Item: 8},
	}}
	if err := w.Commit(tx, library.ArrRadarr, &film); err != nil {
		return err
	}
	queue := []arrwatch.QueueItem{{DownloadID: "ABCDEF", Tracked: "downloading", Size: 1000, SizeLeft: 250}}
	if err := w.Commit(tx, library.ArrSonarr, &arrwatch.Reads{Start: at, Queue: queue}); err != nil {
		return err
	}
	failed := arrwatch.Reads{Start: at.Add(time.Minute), Err: &arrapi.StatusError{Code: http.StatusServiceUnavailable, Message: "database is locked"}}
	return w.Commit(tx, library.ArrSonarr, &failed)
}

// writeViewFixture writes a copy row of each shape, every field of the
// judged body set, and the view_meta row.
func writeViewFixture(tx *store.Tx, v *view.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	o := view.PutOptions{Now: at, Baseline: true}
	judged := view.Judged{
		Verdict: "have_alt", Qualifier: "older_revision", PlaceCause: "order_not_in_order",
		OrderType: "dvd", OrderName: "DVD", Numbering: "differs", ReleaseKey: "rk1",
		Action: "better_release", Tier: "best", ActionReason: "alt_held", Filter: "dual_audio", Finding: "f1", MatchedBy: "mapping",
		Headline: view.Headline{
			Release: "b2", URL: "http://nyaa.si/view/2", Link: "https://nyaa.si/view/2", Tracker: "Nyaa", Group: "Zeta", Revision: "v3",
		},
		Holds: view.Holds{
			Revision: "v2", Groups: []string{"zeta", "alpha"}, Bytes: 800, Episodes: 28, Specials: 1,
			BytesKnown: true, EpisodesKnown: true, SpecialsKnown: true,
		},
		Scope:  view.Scope{Kind: "episodes", Episodes: []view.Episode{{Season: 1, Episode: 2}, {Season: 1, Episode: 1}}, Of: 28, Placed: 2},
		Aired:  []view.Episode{{Season: 1, Episode: 1}},
		Offers: []view.Offer{{Group: "Zeta", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Bytes: 800, CurrentBytes: 700, Pos: 0, Best: true}},
		Releases: []view.FeedRelease{
			{Release: "b2", Item: "nyaa:2"},
			{Release: "a1", Item: "nyaa:1"},
			{Release: "c3"},
		},
		StaleInputs: store.MillisOf(at), Monitored: true,
	}
	rows := []struct {
		k view.Key
		c view.Copy
	}{
		{view.Key{Arr: library.ArrSonarr, AniListID: 154587}, view.Copy{Shape: view.ShapeJudged, Title: "Frieren", Year: 2023, Item: 7, Judged: judged}},
		{view.Key{Arr: library.ArrRadarr, AniListID: 154587}, view.Copy{Shape: view.ShapeHidden, Title: "Frieren", HiddenReason: "other_copy_judged", Item: 3}},
		{view.Key{Arr: library.ArrSonarr, AniListID: 21519}, view.Copy{Shape: view.ShapeKept, Title: "Kimi no Na wa", Year: 2016, Item: 8, KeptReason: "anilist_failed", KeptFrom: at, Judged: view.Judged{Verdict: "have_best", Action: "none"}}},
	}
	for i := range rows {
		if _, err := v.Put(tx, rows[i].k, &rows[i].c, o); err != nil {
			return err
		}
	}
	return v.PutMeta(tx, &view.Meta{Parts: map[string]uint64{"filters": 3}, Build: "golden", Overrides: 2})
}

// writeUserFixture saves a Connections, Filters, Indexer and Security
// part, an override and a feed key, with the save hooks doing nothing.
func writeUserFixture(tx *store.Tx, ss *storeSchema) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	ss.settings.Bind(settings.Hooks{
		Rejudge:     func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil },
		Unconfigure: func(*store.Tx, settings.Removed, time.Time) error { return nil },
		PruneTags:   func(*store.Tx, func(string) bool) error { return nil },
	})
	ss.overrides.Bind(overrides.Hooks{Rejudge: func(*store.Tx) (overrides.Rejudged, error) { return overrides.Rejudged{}, nil }})
	parts := []settings.Part{
		&settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: "http://sonarr.example.com:8989", PublicURL: "https://sonarr.example.com"}},
		&settings.Filters{ExcludeTags: map[string][]string{"broken": {"findings", "feed"}}, Ignore: []int{9, 5}, RequireDualAudio: true},
		&settings.Display{Columns: []string{"verdict", "title"}, IncludeAltUpgrades: true},
		&settings.Indexer{
			NyaaTorznabURL:  "http://prowlarr.example.com:9696/1/api",
			ExpectedCallers: []settings.ExpectedCaller{{Arr: "sonarr", Route: settings.RouteProwlarr, EnvKey: true}},
		},
		&settings.Security{PublicURL: "https://seadex.example.com"},
	}
	for _, part := range parts {
		if _, err := ss.settings.Apply(tx, part, 0, at); err != nil {
			return fmt.Errorf("%s: %w", part.PartName(), err)
		}
	}
	body := []byte(`{"anilist_id":154587,"tvdb_id":424536,"season_tvdb":1}`)
	if _, err := ss.overrides.Apply(tx, &overrides.Save{AniListID: 154587, Body: body, Now: at}); err != nil {
		return err
	}
	_, err := ss.feedKeys.Create(tx, &feedkeys.New{Name: "sonarr", Prefix: "sxs_", Suffix: "a1b2", Hash: []byte("golden-hash")}, at)
	return err
}

// writeAlertsFixture gates the baseline judged copy writeViewFixture wrote,
// which forfeits, and a Radarr copy judged after the baseline, which exports
// with labels read from its library item and the Security part's public URL.
func writeAlertsFixture(tx *store.Tx, ss *storeSchema) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	item := library.Item{Arr: library.ArrRadarr, ArrID: 9, Title: "Kimi no Na wa", HasFile: true, ArrURL: "https://radarr.example.com/movie/9"}
	if err := ss.inputs.ReplaceLibrary(tx, library.ArrRadarr, []library.Item{item}); err != nil {
		return err
	}
	kimi := view.Key{Arr: library.ArrRadarr, AniListID: 21519}
	c := view.Copy{Shape: view.ShapeJudged, Title: "Kimi no Na wa", Year: 2016, Item: 9, Judged: view.Judged{
		Verdict: "have_alt", Action: "better_release", Tier: "best", Finding: "f2", ReleaseKey: "rk2", Monitored: true,
		Offers: []view.Offer{
			{Group: "Alpha", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Pos: 0, Best: true},
			{Group: "Alpha", Tracker: "AnimeBytes", URL: "https://animebytes.tv/torrent/1", Pos: 1, Best: true},
		},
		Releases: []view.FeedRelease{{Release: "d4", Best: true}, {Release: "a1", Item: "nyaa:1", Best: true}},
	}}
	if _, err := ss.view.Put(tx, kimi, &c, view.PutOptions{Now: at}); err != nil {
		return err
	}
	frieren := view.Key{Arr: library.ArrSonarr, AniListID: 154587}
	return ss.alerts.Gate(tx, alerting.Scope{Now: at, Copies: []view.Key{frieren, kimi}})
}

// goldenOwner is the fixture account whose seen mark the golden file holds.
const goldenOwner = "owner"

// writeTriageFixture dismisses the judged Sonarr copy writeViewFixture wrote
// and sets the owner's first seen mark.
func writeTriageFixture(tx *store.Tx, tr *triage.Tables) error {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := tr.Dismiss(tx, view.Key{Arr: library.ArrSonarr, AniListID: 154587}, "rk1", at); err != nil {
		return err
	}
	return tr.InitSeen(tx, goldenOwner, at)
}

const durablePath = "testdata/store-durable.db"

// TestDurableNamespacesStayReadable opens the committed durable file, whose
// rows each durable table's first schema wrote, with today's schema. A task
// that declares a durable table adds its row with UPDATE_DURABLE=1, which
// writes only into namespaces the file holds no row of.
func TestDurableNamespacesStayReadable(t *testing.T) {
	t.Run("the committed file opens with today's schema", func(t *testing.T) {
		if os.Getenv("UPDATE_DURABLE") == "1" {
			addDurableRows(t, durablePath)
		}
		if _, err := os.Stat(durablePath); err != nil {
			t.Fatalf("%v; write it with UPDATE_DURABLE=1 go test -run '^TestDurableNamespacesStayReadable$' .", err)
		}
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		copyFile(t, durablePath, path)
		s, err := productionSchema()
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(path, s, store.Options{})
		if msg := durableChange(s, err); msg != "" {
			t.Fatal(msg)
		}
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		for _, tb := range rowlessTables(dumpFile(t, path), durableNamespaces(s)) {
			t.Errorf("the durable file holds no row of table %s; add it with UPDATE_DURABLE=1", tb)
		}
	})

	reopenWith := func(t *testing.T, class store.NamespaceClass, version uint32) string {
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		for _, v := range []uint32{1, version} {
			s, err := productionSchema()
			if err != nil {
				t.Fatal(err)
			}
			spec := store.TableSpec{Namespace: store.NamespaceSpec{Name: "probe_ns", Class: class}, Name: "rows", Prefix: 0xD3}
			tbl, err := store.Define[uint64, harnessRow](s, spec, bolttable.Uint64Key{}, v)
			if err != nil {
				t.Fatal(err)
			}
			st, err := store.Open(path, s, store.Options{})
			if v == version && version != 1 {
				if err == nil {
					_ = st.Close()
				}
				return durableChange(s, err)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error { return tbl.Put(tx.Tx, 1, &harnessRow{N: 1}) }); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
		}
		return ""
	}
	t.Run("a durable namespace whose format changed is named", func(t *testing.T) {
		want := "durable namespace probe_ns changed: declare a new namespace"
		if got := reopenWith(t, store.Durable, 2); got != want {
			t.Errorf("durableChange = %q, want %q", got, want)
		}
	})
	t.Run("a derived namespace whose format changed is allowed", func(t *testing.T) {
		if got := reopenWith(t, store.Derived, 2); got != "" {
			t.Errorf("durableChange = %q, want none", got)
		}
	})
}

// durableChange names the first durable namespace of s that err's format
// mismatch lists, or "" when there is none.
func durableChange(s *store.Schema, err error) string {
	var fe *bolttable.FormatError
	if !errors.As(err, &fe) {
		return ""
	}
	durable := durableNamespaces(s)
	for _, d := range fe.Namespaces {
		if slices.Contains(durable, d.Name) {
			return fmt.Sprintf("durable namespace %s changed: declare a new namespace", d.Name)
		}
	}
	return ""
}

func durableNamespaces(s *store.Schema) []string {
	var out []string
	for _, ns := range s.Declared() {
		if ns.Class == store.Durable {
			out = append(out, ns.Name)
		}
	}
	return out
}

// rowlessTables names, as namespace/prefix, every table bucket of the
// namespaces ns that a dumpFile listing holds no row of.
func rowlessTables(dump []byte, ns []string) []string {
	var out []string
	table, rows := "", 0
	flush := func() {
		if table != "" && rows == 0 {
			out = append(out, table)
		}
	}
	for line := range strings.Lines(string(dump)) {
		if name, ok := strings.CutPrefix(line, "bucket "); ok {
			flush()
			name = strings.TrimSuffix(name, "\n")
			table, rows = "", 0
			if n, prefix, ok := strings.Cut(name, "/"); ok && len(prefix) == 2 && slices.Contains(ns, n) {
				table = name
			}
			continue
		}
		if strings.HasPrefix(line, "  ") {
			rows++
		}
	}
	flush()
	return out
}

// durableWriter writes the rows of its durable tables.
type durableWriter struct {
	write  func(*testing.T, *store.Store, storeSchema) error
	tables []store.TableSpec
}

var durableRows = []durableWriter{
	{tables: []store.TableSpec{store.MetaStore, store.MetaSeq}, write: func(t *testing.T, st *store.Store, _ storeSchema) error {
		return st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			_, err := tx.Seq()
			return err
		})
	}},
	{tables: []store.TableSpec{store.LedgerFeed}, write: func(t *testing.T, st *store.Store, ss storeSchema) error {
		publishFeed(t, st, ss, []seadex.Entry{feedRelease(21519, "2")}, indexer.FeedInfo{})
		return nil
	}},
	{tables: []store.TableSpec{store.LedgerAlerts}, write: func(t *testing.T, st *store.Store, ss storeSchema) error {
		return st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			if _, err := tx.Seq(); err != nil {
				return err
			}
			return writeAlertsFixture(tx, &ss)
		})
	}},
	{
		tables: []store.TableSpec{
			store.AccountUsers, store.AccountSessions, store.AccountPasskeys, store.AccountKeys,
			store.AccountKeyAttributions, store.AccountTokens, store.AccountAuthFailures, store.AccountSecrets,
		},
		write: func(t *testing.T, st *store.Store, ss storeSchema) error {
			if _, err := writeAccountsFixture(t.Context(), accounts.New(st, ss.accounts, ss.triage.InitSeen)); err != nil {
				return err
			}
			return st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error { return ss.accounts.EnsureSecrets(tx, sealed.NewEphemeral()) })
		},
	},
	{tables: []store.TableSpec{store.AccountTOTP, store.AccountRecoveryCodes, store.AccountTempPasswords, store.AccountSSOMode}, write: func(t *testing.T, st *store.Store, ss storeSchema) error {
		acc := accounts.New(st, ss.accounts, ss.triage.InitSeen)
		owner, found, err := acc.UserByUsername(t.Context(), goldenOwner)
		if err != nil || !found {
			return fmt.Errorf("the durable file's owner: found %t, %w", found, err)
		}
		_, err = writeMethodsFixture(t.Context(), acc, owner.ID)
		return err
	}},
	{tables: []store.TableSpec{store.SecurityLog, store.SecurityLogClasses}, write: func(t *testing.T, st *store.Store, ss storeSchema) error {
		_, err := writeSecurityLogFixture(t.Context(), accounts.New(st, ss.accounts, ss.triage.InitSeen))
		return err
	}},
	{tables: []store.TableSpec{store.GrabsLog, store.GrabsCursors}, write: func(t *testing.T, st *store.Store, ss storeSchema) error {
		return st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			if err := writeGrabFixture(tx, ss.grabs, ss.batches); err != nil {
				return err
			}
			return writeWatchFixture(tx, ss.watch)
		})
	}},
	{tables: []store.TableSpec{store.UpstreamDisables}, write: writeDisableFixture},
	// A dismissal is read only while its copy holds its finding, so the
	// derived copy rows are written with it.
	{tables: []store.TableSpec{store.Settings, store.Overrides, store.Dismissals, store.Seen, store.FeedKeys}, write: func(t *testing.T, st *store.Store, ss storeSchema) error {
		return st.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error {
			if _, err := tx.Seq(); err != nil {
				return err
			}
			if err := writeViewFixture(tx, ss.view); err != nil {
				return err
			}
			if err := writeUserFixture(tx, &ss); err != nil {
				return err
			}
			return writeTriageFixture(tx, ss.triage)
		})
	}},
}

// writeDisableFixture stores the Sonarr gate's disable of harnessKeys'
// Sonarr key, refused by an attributed 401 at a walk.
func writeDisableFixture(t *testing.T, st *store.Store, ss storeSchema) error {
	routes := sonarr4Routes()
	routes["/api/v3/series"] = arrRoute{code: http.StatusUnauthorized, version: routes["/api"].version}
	conn := settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: newFakeArr(t, routes).URL}}
	gs, err := gates.New(&gates.Options{Store: st, Tables: ss.gates, URLs: gateURLs(&conn, &settings.Indexer{}), Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	a := newArrSet(t.Context(), &conn, arrTags{}, harnessKeys.arrKeys(), gs, nil, time.Now)
	defer a.close()
	if _, failures, err := a.walker.WalkSides(t.Context(), nil); err != nil || len(failures) != 1 {
		return fmt.Errorf("the walk over a 401 = %v, %w; want sonarr's side failed", failures, err)
	}
	if s := gs.State(gates.Sonarr); s.Code != callgate.StateCredentialDisabled {
		return fmt.Errorf("sonarr's gate after an attributed 401 = %+v, want credential_disabled", s)
	}
	return nil
}

func tableBucket(tb store.TableSpec) string {
	return tb.Namespace.Name + "/" + hex.EncodeToString([]byte{tb.Prefix})
}

// addDurableRows writes, at path, under today's schema, the rows of each
// durableRows entry none of whose tables holds a row; rows already there stay
// as their first schema wrote them. A rowless table no entry writes, or one
// beside a written table of its entry, needs an entry of its own.
func addDurableRows(t *testing.T, path string) {
	t.Helper()
	ss, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, ss.schema, store.Options{Build: "durable-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	rowless := rowlessTables(dumpFile(t, path), durableNamespaces(ss.schema))
	if st, err = store.Open(path, ss.schema, store.Options{Build: "durable-fixture"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range durableRows {
		var missing []string
		for _, tb := range r.tables {
			if b := tableBucket(tb); slices.Contains(rowless, b) {
				missing = append(missing, b)
			}
		}
		rowless = slices.DeleteFunc(rowless, func(b string) bool { return slices.Contains(missing, b) })
		switch {
		case len(missing) == 0:
			continue
		case len(missing) < len(r.tables):
			t.Fatalf("durable tables %v have no row beside written tables of their durableRows entry; give them an entry of their own", missing)
		}
		if err := r.write(t, st, ss); err != nil {
			t.Fatal(err)
		}
	}
	if len(rowless) > 0 {
		t.Fatalf("durable tables %v have no fixture row in durableRows", rowless)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	compactFixture(t, path)
	_ = os.Remove(path + ".lock")
}

// compactFixture rewrites path through bbolt.Compact into a file opened
// with bbolt's defaults: bolttable's 1 GiB initial mapping makes bbolt grow
// every file it writes to at least its 16 MiB AllocSize
// (https://github.com/etcd-io/bbolt/blob/v1.5.0/db.go#L1263).
func compactFixture(t *testing.T, path string) {
	t.Helper()
	src, err := bbolt.Open(path, 0o600, &bbolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	tmp := path + ".compact"
	dst, err := bbolt.Open(tmp, 0o600, nil)
	if err != nil {
		_ = src.Close()
		t.Fatal(err)
	}
	cerr := bbolt.Compact(dst, src, 0)
	if err := errors.Join(cerr, dst.Close(), src.Close()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// dumpFile lists, from the closed file opened read-only, every namespace
// bucket's keys and values and its nested buckets, in byte order. The
// library's own bucket holds its change log and layout, not ours.
func dumpFile(t *testing.T, path string) []byte {
	t.Helper()
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var buf bytes.Buffer
	err = db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(name []byte, b *bbolt.Bucket) error {
			if string(name) == "bolttable" {
				return nil
			}
			dumpBucket(&buf, string(name), b)
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// dumpRow decodes into v the JSON value stored under key in tb's bucket of a
// dumpFile listing.
func dumpRow(t *testing.T, dump []byte, tb store.TableSpec, key []byte, v any) {
	t.Helper()
	header := fmt.Sprintf("bucket %s/%s", tb.Namespace.Name, hex.EncodeToString([]byte{tb.Prefix}))
	at := "  " + hex.EncodeToString(key) + " = "
	lines := strings.Split(string(dump), "\n")
	i := slices.Index(lines, header)
	if i < 0 {
		t.Fatalf("the dump has no %s", header)
	}
	for _, l := range lines[i+1:] {
		if strings.HasPrefix(l, "bucket ") {
			break
		}
		if h, ok := strings.CutPrefix(l, at); ok {
			raw, err := hex.DecodeString(h)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, v); err != nil {
				t.Fatalf("%s.%s row %x: %v", tb.Namespace.Name, tb.Name, key, err)
			}
			return
		}
	}
	t.Fatalf("the dump has no %s.%s row %x", tb.Namespace.Name, tb.Name, key)
}

// alertRow is one ledger.alerts row of a dumpFile listing, with the copy its
// key names.
type alertRow struct {
	Labels      map[string]string `json:"labels"`
	Arr         string            `json:"-"`
	AniListID   uint64            `json:"-"`
	AnnouncedAt int64             `json:"announced_at"`
	ResolvedAt  int64             `json:"resolved_at"`
	GoneAt      int64             `json:"gone_at"`
	Forfeited   bool              `json:"forfeited"`
}

// alertRows decodes every ledger.alerts row of a dumpFile listing. A key is
// the AniList id big-endian, the arr length-prefixed, then the finding's
// SHA-256: the layout TestFormatGolden pins.
func alertRows(t *testing.T, dump []byte) []alertRow {
	t.Helper()
	header := "bucket " + bucketOf(store.LedgerAlerts) + "\n"
	var out []alertRow
	in := false
	for line := range strings.Lines(string(dump)) {
		if strings.HasPrefix(line, "bucket ") {
			in = line == header
			continue
		}
		k, v, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if !in || !ok {
			continue
		}
		key, kerr := hex.DecodeString(k)
		raw, verr := hex.DecodeString(v)
		if err := errors.Join(kerr, verr); err != nil {
			t.Fatal(err)
		}
		if len(key) < 9 || len(key) != 9+int(key[8])+32 {
			t.Fatalf("ledger.alerts key %x is not an id, an arr and a digest", key)
		}
		var r alertRow
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("ledger.alerts row %x: %v", key, err)
		}
		r.AniListID, r.Arr = binary.BigEndian.Uint64(key), string(key[9:9+int(key[8])])
		out = append(out, r)
	}
	return out
}

// dumpBucket lists b's own keys before its sub-buckets, so every key line
// sits under the header of the bucket that holds it (rowlessTables reads
// that).
func dumpBucket(buf *bytes.Buffer, at string, b *bbolt.Bucket) {
	fmt.Fprintf(buf, "bucket %s\n", at)
	var subs [][]byte
	_ = b.ForEach(func(k, v []byte) error {
		if v == nil {
			subs = append(subs, k)
			return nil
		}
		fmt.Fprintf(buf, "  %s = %s\n", hex.EncodeToString(k), hex.EncodeToString(v))
		return nil
	})
	for _, k := range subs {
		dumpBucket(buf, at+"/"+hex.EncodeToString(k), b.Bucket(k))
	}
}

// declarations lists every namespace s declares and every table
// prefixes.go assigns.
func declarations(s *store.Schema) []byte {
	var buf bytes.Buffer
	for _, ns := range s.Declared() {
		fmt.Fprintf(&buf, "namespace %s class %d\n", ns.Name, ns.Class)
	}
	for _, tb := range store.Tables() {
		dropped := ""
		if tb.Dropped {
			dropped = " dropped"
		}
		fmt.Fprintf(&buf, "table %#02x %s.%s silent=%t%s\n", tb.Prefix, tb.Namespace.Name, tb.Name, tb.Silent, dropped)
	}
	return buf.Bytes()
}

// lineDiff names the first differing line of two dumps.
func lineDiff(want, got []byte) string {
	w, g := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
	for i := range max(len(w), len(g)) {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("line %d:\n  want %s\n  got  %s", i+1, wl, gl)
		}
	}
	return ""
}

// restoreSteps are TestRestore's restore steps: the durable test rows from
// crashSession up stand for the session records, and the derived rows for
// the keys, each named by its key and created at its stamp.
type restoreSteps struct {
	h        *harness
	sessions int
}

func (c *restoreSteps) steps() store.RestoreSteps {
	return store.RestoreSteps{
		DeleteSessions: func(tx *store.Tx) error {
			c.sessions++
			var ids []uint64
			err := c.h.durable.Scan(tx.Read(), bolttable.Range{}, func(k uint64, _ *harnessRow) (bool, error) {
				if k >= crashSession {
					ids = append(ids, k)
				}
				return true, nil
			})
			for _, k := range ids {
				if _, derr := c.h.durable.Delete(tx.Tx, k); derr != nil {
					return derr
				}
			}
			return err
		},
		Keys: []func(tx *store.Tx) ([]store.RestoredKey, error){
			func(tx *store.Tx) ([]store.RestoredKey, error) {
				var out []store.RestoredKey
				err := c.h.derived.Scan(tx.Read(), bolttable.Range{}, func(k uint64, v *harnessRow) (bool, error) {
					out = append(out, store.RestoredKey{Kind: "test", Name: fmt.Sprint(k), CreatedAt: time.UnixMilli(int64(v.Seq)).UTC()})
					return true, nil
				})
				return out, err
			},
		},
	}
}

func seqHead(t *testing.T, h *harness) uint64 {
	t.Helper()
	var head uint64
	err := h.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		head, err = h.st.SeqHead(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return head
}

func putSession(t *testing.T, h *harness, id uint64) {
	t.Helper()
	err := h.st.Write(t.Context(), opTestAction, func(tx *store.Tx) error {
		return h.durable.Put(tx.Tx, id, &harnessRow{N: int(id)})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func writeSeen(t *testing.T, h *harness, write func(tx *store.Tx) error) {
	t.Helper()
	if err := h.st.Write(t.Context(), opTestAction, write); err != nil {
		t.Fatalf("moving the seen mark: %v", err)
	}
}

func seenMark(t *testing.T, h *harness) triage.Mark {
	t.Helper()
	var m triage.Mark
	var found bool
	err := h.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		m, found, err = h.app.triage.Seen(r, seenUser)
		return err
	})
	if err != nil || !found {
		t.Fatalf("reading the seen mark: found %t, %v", found, err)
	}
	return m
}

func TestRestore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seadex-scout.db")
	h := openHarness(t, path, harnessOptions{backupDir: filepath.Join(dir, "backups")})
	seqs, err := h.write(t.Context(), opTestPublish, 1, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	putSession(t, h, crashSession)
	sent := applyGrabs(t, h.st, h.app.grabs, grablog.Request{Copy: view.Key{Arr: library.ArrSonarr, AniListID: 1}, GUID: "before"})[0]
	head := seqHead(t, h)
	markedAt := time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC)
	writeSeen(t, h, func(tx *store.Tx) error { return h.app.triage.InitSeen(tx, seenUser, markedAt) })
	takenAt := time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)
	backup, err := h.st.Backup(t.Context(), takenAt)
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if _, err := h.write(t.Context(), opTestPublish, 4, 5); err != nil {
		t.Fatal(err)
	}
	putSession(t, h, crashSession+1)
	applyGrabs(t, h.st, h.app.grabs, grablog.Answered{ID: sent, Answer: grablog.Answer{Code: grablog.AnswerGrabbed}})
	later := applyGrabs(t, h.st, h.app.grabs, grablog.Request{Copy: view.Key{Arr: library.ArrSonarr, AniListID: 2}, GUID: "after"})[0]
	writeSeen(t, h, func(tx *store.Tx) error {
		_, err := h.app.triage.MarkSeen(tx, seenUser, math.MaxUint64, takenAt.Add(time.Hour))
		return err
	})
	if moved := seenMark(t, h); moved.Seq <= head {
		t.Fatalf("the seen mark after the backup = %+v, want it moved above the backup's head %d", moved, head)
	}
	h.close(t)

	if code := storeCommand(storeArgs{cmd: storeRestore, backup: backup}, path, mustHarnessSchema(t)); code != 0 {
		t.Fatalf("store restore exit = %d, want 0", code)
	}

	h = openHarness(t, path, harnessOptions{})
	if got := seqHead(t, h); got != head {
		t.Errorf("seq head after the restore = %d, want the backup's %d", got, head)
	}
	if got := derivedSeqs(t, h); len(got) != 1 || got[seqs[0]] != 3 {
		t.Errorf("derived rows by seq = %v, want the backup's 3 at %d", got, seqs[0])
	}
	if got := seenMark(t, h); got.Seq != head || !got.At.Equal(markedAt) {
		t.Errorf("seen mark after the restore = %+v, want the backup's {%d %v}, with the backup's head", got, head, markedAt)
	}
	c := &restoreSteps{h: h}
	if err := h.st.Start(t.Context(), c.steps()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	for _, id := range []uint64{crashSession, crashSession + 1} {
		if _, ok := durableKey(t, h, id); ok {
			t.Errorf("session row %d survived the start after the restore", id)
		}
	}
	rec, found := lastRestore(t, h)
	created := time.UnixMilli(int64(seqs[0])).UTC()
	wantKeys := []store.RestoredKey{
		{Kind: "test", Name: "1", CreatedAt: created},
		{Kind: "test", Name: "2", CreatedAt: created},
		{Kind: "test", Name: "3", CreatedAt: created},
	}
	if !found || rec.Backup != backup || !rec.BackupAt.Equal(takenAt) || !slices.Equal(rec.Keys, wantKeys) {
		t.Errorf("restore record = %+v, %t; want the backup %s taken at %v with keys %v", rec, found, backup, takenAt, wantKeys)
	}

	if err := h.st.Start(t.Context(), c.steps()); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if c.sessions != 1 {
		t.Errorf("session deletes = %d over two starts, want 1: the marker outlived the first start", c.sessions)
	}
	if again, _ := lastRestore(t, h); !again.At.Equal(rec.At) {
		t.Errorf("restore record At = %v after a second start, want %v unchanged", again.At, rec.At)
	}

	if got, found := grabRecord(t, h.st, h.app.grabs, sent); !found || grablog.StateOf(&got) != grablog.Sending {
		t.Errorf("grab record %d after the restore = %+v (found %t), want the backup's sending attempt", sent, got, found)
	}
	if got, found := grabRecord(t, h.st, h.app.grabs, later); found {
		t.Errorf("grab record %d after the restore = %+v, want the request made after the backup gone", later, got)
	}
	if err := startTransaction(t.Context(), h.st, &h.app); err != nil {
		t.Fatalf("the daemon's start transaction: %v", err)
	}
	if got, _ := grabRecord(t, h.st, h.app.grabs, sent); grablog.StateOf(&got) != grablog.Unconfirmed || got.Answer.Code != grablog.AnswerInterrupted {
		t.Errorf("grab record %d after the daemon's start = %s answered %q, want unconfirmed by %q: its call died with the process that made it",
			sent, grablog.StateOf(&got), got.Answer.Code, grablog.AnswerInterrupted)
	}

	t.Run("a session created", testRestoreSessions)
	t.Run("a key revoked", testRestoreRevokedKey)
}

// testRestoreRevokedKey backs up a store holding a feed key, revokes the key,
// and restores: after the daemon's start transaction the key reads the feed
// again and the restore record names it.
func testRestoreRevokedKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seadex-scout.db")
	h := openHarness(t, path, harnessOptions{backupDir: filepath.Join(dir, "backups")})
	ctx := t.Context()
	at := time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC)
	var id uint64
	err := h.st.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) (err error) {
		id, err = h.app.feedKeys.Create(tx, &feedkeys.New{Name: "Sonarr", Hash: []byte(access.APIKeyHash("restored-feed-key").Reveal())}, at)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := h.st.Backup(ctx, at.Add(time.Hour))
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if err := h.st.Write(ctx, feedkeys.OpWrite, func(tx *store.Tx) error { return h.app.revokeFeedKey(tx, id, at.Add(2*time.Hour)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := h.app.feedKeys.Verifier(h.st, "").Verify(ctx, "restored-feed-key"); err == nil {
		t.Fatal("the revoked key still reads the feed before the restore")
	}
	h.close(t)

	if code := storeCommand(storeArgs{cmd: storeRestore, backup: backup}, path, mustHarnessSchema(t)); code != 0 {
		t.Fatalf("store restore exit = %d, want 0", code)
	}
	h = openHarness(t, path, harnessOptions{})
	if err := startTransaction(ctx, h.st, &h.app); err != nil {
		t.Fatalf("the daemon's start transaction: %v", err)
	}
	if got, err := h.app.feedKeys.Verifier(h.st, "").Verify(ctx, "restored-feed-key"); err != nil || got != (telemetry.Key{ID: id}) {
		t.Errorf("Verify(the key revoked after the backup) = %+v, %v; want key %d back", got, err, id)
	}
	rec, found := lastRestore(t, h)
	want := []store.RestoredKey{{Kind: "feed", Name: "Sonarr", CreatedAt: at}}
	if !found || !slices.Equal(rec.Keys, want) {
		t.Errorf("restore record keys = %v (found %t), want %v", rec.Keys, found, want)
	}
}

// testRestoreSessions backs up a store holding the owner, an API key and a
// session, creates a second session, and restores: the daemon's start
// transaction deletes every session and lists the backup's key.
func testRestoreSessions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seadex-scout.db")
	h := openHarness(t, path, harnessOptions{backupDir: filepath.Join(dir, "backups")})
	ctx := t.Context()
	acc := accounts.New(h.st, h.app.accounts, h.app.triage.InitSeen)
	at := time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC)
	owner := access.User{CreatedAt: at, UpdatedAt: at, Username: "owner", Role: access.RoleAdmin, Enabled: true, PasswordHash: access.NewHash("$argon2id$o")}
	if err := acc.CreateInitialUser(ctx, &owner); err != nil {
		t.Fatal(err)
	}
	key := access.Key{CreatedAt: at, KeyHash: access.NewHash("restore-key"), Label: "script", Scopes: []string{"read"}, UserID: owner.ID}
	if err := acc.CreateAPIKey(ctx, &key); err != nil {
		t.Fatal(err)
	}
	session := func(id string) *access.Session {
		return &access.Session{CreatedAt: at, LastActivity: at, AuthTime: at, ID: id, TokenHash: access.NewHash("hash-" + id), UserID: owner.ID, MultiFactor: true}
	}
	if err := acc.CreateSession(ctx, session("before-backup")); err != nil {
		t.Fatal(err)
	}
	backup, err := h.st.Backup(ctx, at.Add(time.Hour))
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if err := acc.CreateSession(ctx, session("after-backup")); err != nil {
		t.Fatal(err)
	}
	h.close(t)

	if code := storeCommand(storeArgs{cmd: storeRestore, backup: backup}, path, mustHarnessSchema(t)); code != 0 {
		t.Fatalf("store restore exit = %d, want 0", code)
	}
	h = openHarness(t, path, harnessOptions{})
	acc = accounts.New(h.st, h.app.accounts, h.app.triage.InitSeen)
	if got, err := acc.SessionsByUserID(ctx, owner.ID); err != nil || len(got) != 1 || got[0].ID != "before-backup" {
		t.Fatalf("sessions before the first start = %v, %v; want the backup's one", got, err)
	}
	if err := startTransaction(ctx, h.st, &h.app); err != nil {
		t.Fatalf("the daemon's start transaction: %v", err)
	}
	if got, err := acc.SessionsByUserID(ctx, owner.ID); err != nil || len(got) != 0 {
		t.Errorf("sessions after the start = %d, %v; want none: a restored session must sign in again", len(got), err)
	}
	if n, err := acc.UserCount(ctx); err != nil || n != 1 {
		t.Errorf("users after the start = %d, %v; want the owner kept", n, err)
	}
	rec, found := lastRestore(t, h)
	want := []store.RestoredKey{{Kind: "api", Name: "script", CreatedAt: at}}
	if !found || !slices.Equal(rec.Keys, want) {
		t.Errorf("restore record keys = %v (found %t), want %v", rec.Keys, found, want)
	}
}

var opTestGrab = store.Op{Name: "test.grab", Kind: store.KindAction}

// applyGrabs applies ds to the grab log in one write and returns the id each
// G1 created, 0 for every other delta.
func applyGrabs(t harnessT, st *store.Store, g *grablog.Tables, ds ...grablog.Delta) []uint64 {
	t.Helper()
	ids, err := tryApplyGrabs(t.Context(), st, opTestGrab, g, ds...)
	if err != nil {
		t.Fatalf("applying %T: %v", ds, err)
	}
	return ids
}

func tryApplyGrabs(ctx context.Context, st *store.Store, op store.Op, g *grablog.Tables, ds ...grablog.Delta) ([]uint64, error) {
	var ids []uint64
	err := st.Write(ctx, op, func(tx *store.Tx) error {
		ids = ids[:0]
		for _, d := range ds {
			id, err := g.Apply(tx, d)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	return ids, err
}

func grabRecord(t harnessT, st *store.Store, g *grablog.Tables, id uint64) (grablog.Record, bool) {
	t.Helper()
	var rec grablog.Record
	var found bool
	err := st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		rec, found, err = g.Record(r, id)
		return err
	})
	if err != nil {
		t.Fatalf("reading grab record %d: %v", id, err)
	}
	return rec, found
}

func grabBatch(t harnessT, st *store.Store, b *arrcmd.Tables, id uint64) (arrcmd.Batch, bool) {
	t.Helper()
	var batch arrcmd.Batch
	var found bool
	err := st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		batch, found, err = b.Batch(r, id)
		return err
	})
	if err != nil {
		t.Fatalf("reading grab batch %d: %v", id, err)
	}
	return batch, found
}

// TestGrabRetention runs the care schedules over a grab record and an ended
// batch: the daily run removes the batch BatchesKept after it ended and the
// record Kept after it was created, and the hourly run removes neither.
func TestGrabRetention(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	k := view.Key{Arr: library.ArrSonarr, AniListID: 1}
	start := time.Now()
	rec := applyGrabs(t, h.st, h.app.grabs, grablog.Request{Copy: k, GUID: "kept"})[0]
	var batch uint64
	err := h.st.Write(t.Context(), opTestGrab, func(tx *store.Tx) (err error) {
		batch, err = h.app.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{k})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.Write(t.Context(), opTestGrab, h.app.batches.CloseInterrupted); err != nil {
		t.Fatal(err)
	}
	end := time.Now()
	want := func(when string, wantRec, wantBatch bool) {
		t.Helper()
		if _, found := grabRecord(t, h.st, h.app.grabs, rec); found != wantRec {
			t.Errorf("%s: grab record kept %t, want %t", when, found, wantRec)
		}
		if _, found := grabBatch(t, h.st, h.app.batches, batch); found != wantBatch {
			t.Errorf("%s: grab batch kept %t, want %t", when, found, wantBatch)
		}
	}
	h.st.RunCare(t.Context(), store.Hourly, end.Add(grablog.Kept+time.Minute), func() {})
	want("after the hourly care", true, true)
	h.st.RunCare(t.Context(), store.Daily, start.Add(arrcmd.BatchesKept-time.Minute), func() {})
	want("before the batch's 7 days", true, true)
	h.st.RunCare(t.Context(), store.Daily, end.Add(arrcmd.BatchesKept+time.Minute), func() {})
	want("after the batch's 7 days", true, false)
	h.st.RunCare(t.Context(), store.Daily, end.Add(grablog.Kept+time.Minute), func() {})
	want("after the record's 365 days", false, false)
}

// TestBackfillRetention runs the daemon's daily care over an arr's first
// read: the one run whose G12 prune removes the read's last record also
// empties its backfill summary, because the trim is registered after the
// prune.
func TestBackfillRetention(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	start := time.Now()
	rd := arrwatch.Reads{Start: start, History: []arrwatch.HistoryRecord{{
		Date: start.Add(-time.Hour), GUID: "https://nyaa.si/view/9", DownloadID: "D9", Title: "[Group] Show - 01",
		Event: arrwatch.EventGrabbed, ID: 1, Item: 5, Episode: 50,
	}}}
	err := h.st.Write(t.Context(), arrwatch.OpTick, func(tx *store.Tx) error { return h.app.watch.Commit(tx, library.ArrSonarr, &rd) })
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now()
	backfill := func() arrwatch.Backfill {
		t.Helper()
		var b arrwatch.Backfill
		err := h.st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
			b, _, err = h.app.watch.Backfill(r, library.ArrSonarr)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	read := backfill()
	if read.Count != 1 {
		t.Fatalf("the first read's summary counts %d records, want 1", read.Count)
	}
	h.st.RunCare(t.Context(), store.Daily, start.Add(grablog.Kept-time.Minute), func() {})
	if got := backfill(); got != read {
		t.Errorf("before the record's 365 days the summary is %+v, want %+v", got, read)
	}
	h.st.RunCare(t.Context(), store.Daily, end.Add(grablog.Kept+time.Minute), func() {})
	if got := backfill(); got != (arrwatch.Backfill{ReadAt: read.ReadAt}) {
		t.Errorf("after the care that pruned the read's record the summary is %+v, want only its read_at %s", got, read.ReadAt)
	}
}

// TestDeadlineFromRunsLatest: after a restart the deadline counts from the
// finish runs_latest holds, every minute, and a finish whose commit fails
// neither moves it nor beats the pass executor's health loop; after the
// restart that failure brings, the next finish that commits does both. The
// scan-deadline series reads the same Deadline.
func TestDeadlineFromRunsLatest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture.Default(t)
		path := filepath.Join(t.TempDir(), "seadex-scout.db")
		ss, err := newStoreSchema(time.Now)
		if err != nil {
			t.Fatal(err)
		}
		var failFinish atomic.Bool
		opts := store.Options{Build: "test", CommitFault: func(ctx context.Context) error {
			if op, _ := store.OpOf(ctx); failFinish.Load() && op == passes.OpRunFinish.Name {
				return errors.New("disk full")
			}
			return nil
		}}
		boot := time.Now()
		lastFull := boot.Add(-20 * time.Hour)
		db, err := openStore(t.Context(), &ss, path, opts)
		if err != nil {
			t.Fatal(err)
		}
		err = db.db.Write(t.Context(), passes.OpRunFinish, func(tx *store.Tx) error {
			rec := startedRun(passes.KindFull, passes.SourceTimer, lastFull.Add(-time.Hour))
			return finishedRun(tx, ss.runs, rec, &passes.Finish{At: lastFull, Result: passes.ResultOK})
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.db.Close(); err != nil {
			t.Fatal(err)
		}
		db, err = openStore(t.Context(), &ss, path, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.db.Close() }()

		var beats atomic.Int64
		var ex *passes.Executor
		var stop func()
		start := func() {
			ex = passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome {
				return passes.Outcome{OK: true}
			}, db.db, db.runs, passes.WithBeat(func() { beats.Add(1) }))
			ctx, cancel := context.WithCancel(t.Context())
			ran := make(chan struct{})
			go func() {
				defer close(ran)
				ex.Run(ctx)
			}()
			stop = func() {
				cancel()
				ex.Close()
				<-ran
				synctest.Wait()
			}
		}
		start()
		cadence := passes.NewCadenceSource(passes.TriggerOnly(), time.Time{})

		want := lastFull.Add(passes.FullCheckInterval + 3*time.Hour)
		failFinish.Store(true)
		for minute := 1; minute <= 8*60; minute++ {
			if minute == 60 {
				if _, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI}); err != nil {
					t.Fatal(err)
				}
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := ex.Deadline(cadence); !got.Equal(want) {
				t.Fatalf("minute %d: Deadline = %v, want %v, the stored full check + 27h", minute, got, want)
			}
		}
		if n := beats.Load(); n != 0 {
			t.Errorf("beats after a full check whose finish did not commit = %d, want 0", n)
		}
		failFinish.Store(false)
		stop()
		if err := db.db.Close(); err != nil {
			t.Fatal(err)
		}
		if db, err = openStore(t.Context(), &ss, path, opts); err != nil {
			t.Fatal(err)
		}
		start()
		if got := ex.Deadline(cadence); !got.Equal(want) {
			t.Errorf("Deadline after the restart = %v, want %v, the stored full check + 27h", got, want)
		}
		if _, err := ex.Submit(passes.Request{Kind: passes.KindFull, Source: passes.SourceUI}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := beats.Load(); n != 1 {
			t.Errorf("beats after a full check whose finish committed = %d, want 1", n)
		}
		if got, want := ex.Deadline(cadence), ex.LastFullFinished().Add(passes.FullCheckInterval+3*time.Hour); !got.Equal(want) || !got.After(lastFull.Add(passes.FullCheckInterval+3*time.Hour)) {
			t.Errorf("Deadline after a committed full check = %v, want %v, that finish + 27h", got, want)
		}
		stop()
	})
}

// clientKey names one row a client holds: its kind, its key, and the
// AniList id of the entry it belongs to (0 for none).
type clientKey struct {
	kind  string
	id    string
	entry int
}

func copyClientKey(kind string, k view.Key) clientKey {
	return clientKey{kind: kind, id: k.Arr, entry: k.AniListID}
}

func idClientKey(kind string, id uint64) clientKey {
	return clientKey{kind: kind, id: strconv.FormatUint(id, 10)}
}

// seenUser is the user whose mark TestChangeSequence and TestRestore move
// through the triage tables.
const seenUser = "owner"

// clientRows reads, as a full GET does, every row of the kinds the store
// serves today: copies, dismissals, finished runs, problem episodes, the
// owner account's seen mark, the saved settings parts and the overrides.
func (p *passHarness) clientRows(r *bolttable.ReadTx) (map[clientKey]any, error) {
	s := p.deps.schema
	out := map[clientKey]any{}
	err := s.view.Each(r, func(k view.Key, c *view.Copy) bool {
		out[copyClientKey("copies", k)] = *c
		return true
	})
	if err != nil {
		return nil, err
	}
	ds, err := s.triage.Dismissals(r)
	if err != nil {
		return nil, err
	}
	for k, d := range ds {
		out[copyClientKey("dismissals", k)] = d
	}
	err = s.runs.BySeq(r, &bolttable.Range{}, func(rec *passes.Record) (bool, error) {
		out[idClientKey("runs", rec.ID)] = *rec
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	err = s.health.BySeq(r, &bolttable.Range{}, func(e *healthstate.Episode) (bool, error) {
		out[idClientKey("problems", e.ID)] = *e
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if p.ownerUser != nil {
		user := accounts.UserKey(p.ownerUser.ID)
		m, found, err := s.triage.Seen(r, user)
		if found {
			out[clientKey{kind: "seen", id: user}] = m
		}
		if err != nil {
			return nil, err
		}
	}
	for _, name := range settings.Parts() {
		row, found, err := settingsRow(r, s.settings, name)
		if err != nil {
			return nil, err
		}
		if found {
			out[clientKey{kind: "settings", id: string(name)}] = row
		}
	}
	ovs, err := s.overrides.List(r)
	for _, o := range ovs {
		out[idClientKey("overrides", uint64(o.Record.AniListID))] = o
	}
	return out, err
}

// settingsPart is a saved part as a client holds it.
type settingsPart struct {
	part settings.Part
	meta settings.Meta
}

// settingsRow reads part name with its meta, found once it was saved.
func settingsRow(r *bolttable.ReadTx, s *settings.Tables, name settings.PartName) (row settingsPart, found bool, err error) {
	if row.meta, err = s.Meta(r, name); err != nil || row.meta.Version == 0 {
		return settingsPart{}, false, err
	}
	switch name {
	case settings.PartConnections:
		v, err := s.Connections(r)
		row.part = &v
		return row, true, err
	case settings.PartChecks:
		v, err := s.Checks(r)
		row.part = &v
		return row, true, err
	case settings.PartFilters:
		v, err := s.Filters(r)
		row.part = &v
		return row, true, err
	case settings.PartDisplay:
		v, err := s.Display(r)
		row.part = &v
		return row, true, err
	case settings.PartIndexer:
		v, err := s.Indexer(r)
		row.part = &v
		return row, true, err
	case settings.PartSecurity:
		v, err := s.Security(r)
		row.part = &v
		return row, true, err
	}
	return settingsPart{}, false, fmt.Errorf("no settings part %q", name)
}

// routedAway reports whether id's stored override routes the movie to a
// TMDB movie no fixture library lists, so the movie has no copy.
func (p *passHarness) routedAway(t harnessT, id int) bool {
	o, found := p.storedOverride(t, id)
	return found && slices.Contains(o.Record.TmdbMovies, movedTMDB(id))
}

// drawSave draws a filters or an override save, or an override removal,
// and makes it through the composed daemon, answering its re-judge.
func (p *passHarness) drawSave(t *rapid.T, label string) overrides.Rejudged {
	if rapid.Bool().Draw(t, label+" filters") {
		saved := p.saveSettings(t, &settings.Filters{
			Ignore:           rapid.SliceOfN(rapid.SampledFrom([]int{1, 2, 1001}), 0, 2).Draw(t, label+" ignore"),
			RequireDualAudio: rapid.Bool().Draw(t, label+" require dual audio"),
		})
		return overrides.Rejudged(saved.Rejudged)
	}
	id := rapid.SampledFrom([]int{1001, 1002, 1003}).Draw(t, label+" movie")
	if _, found := p.storedOverride(t, id); found && rapid.Bool().Draw(t, label+" remove") {
		return p.removeOverride(t, id)
	}
	tmdb := rapid.SampledFrom([]int{id * 10, movedTMDB(id)}).Draw(t, label+" tmdb")
	return p.saveOverride(t, id, movieOverride(id, tmdb)).Rejudged
}

// heldRows is what a client read at one revision.
type heldRows struct {
	rows map[clientKey]any
	rev  uint64
}

// rowKind is the change kind under which a client row's view refetches: a
// frame of a commit that moves the row must name it.
var rowKind = map[string]wire.ChangeKind{
	"copies":     wire.KindCopy,
	"dismissals": wire.KindDismissal,
	"runs":       wire.KindRuns,
	"problems":   wire.KindProblems,
	"seen":       wire.KindLastSeen,
	"settings":   wire.KindSettings,
	"overrides":  wire.KindOverrides,
}

// frameLog is every changed frame one stream sent, in the order it sent them.
type frameLog struct {
	got    chan struct{}
	err    error
	frames []wire.Changed
	mu     sync.Mutex
}

// collectFrames reads every changed frame s sends from now on.
func collectFrames(s *harnessStream) *frameLog {
	l := &frameLog{got: make(chan struct{}, 1)}
	go func() {
		for f := range s.frames {
			if f.Event != wirespec.EventChanged {
				continue
			}
			var c wire.Changed
			err := json.Unmarshal([]byte(f.Data), &c)
			l.mu.Lock()
			if err != nil && l.err == nil {
				l.err = fmt.Errorf("changed frame %q: %w", f.Data, err)
			}
			l.frames = append(l.frames, c)
			l.mu.Unlock()
			select {
			case l.got <- struct{}{}:
			default:
			}
		}
	}()
	return l
}

// through is every frame sent, once one of revision rev or later arrived
// within d.
func (l *frameLog) through(t harnessT, rev uint64, d time.Duration) []wire.Changed {
	t.Helper()
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		l.mu.Lock()
		out, err := slices.Clone(l.frames), l.err
		l.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(out, func(c wire.Changed) bool { return uint64(c.Rev) >= rev }) {
			return out
		}
		select {
		case <-l.got:
		case <-timer.C:
			t.Fatalf("no changed frame of revision %d or later within %v", rev, d)
		}
	}
}

// TestFramesNameEveryChange runs random commits (full and quick checks,
// dismissals, Show again and seen marks through their routes, entry open
// checks, run finishes, arr observations, settings and override saves) and
// checks that every row a full read answers differently after a step is
// named by a changed frame of one of the step's revisions, under the kind
// its view refetches on: a view reads nothing but its own full GET, so a
// row no frame names would stay stale.
func TestFramesNameEveryChange(t *testing.T) {
	base := t.TempDir()
	ids := []int{1, 2, 3, 4, 1001, 1002, 1003}
	rapid.Check(t, func(rt *rapid.T) {
		dir, err := os.MkdirTemp(base, "run")
		if err != nil {
			rt.Fatal(err)
		}
		up := newUpstreamFakes(rt)
		up.setMapping(rt, fixtureDocument(ids))
		p := openPassHarness(rt, dir, up, harnessOptions{})
		ctx := rt.Context()
		read := func() heldRows {
			var h heldRows
			err := p.c.db.db.View(ctx, func(r *bolttable.ReadTx) (err error) {
				if h.rev, err = r.Rev(); err != nil {
					return err
				}
				h.rows, err = p.clientRows(r)
				return err
			})
			if err != nil {
				rt.Fatal(err)
			}
			return h
		}
		p.owner(rt)
		frames := collectFrames(p.openStream(rt, p.ownerSession(rt, time.Now())))
		held := []heldRows{read()}
		for i := range rapid.IntRange(1, 10).Draw(rt, "steps") {
			p.clock.advance(time.Hour)
			now := p.clock.now()
			label := fmt.Sprintf("step %d", i)
			step := rapid.SampledFrom([]string{"full", "quick", "dismiss", "show again", "dismiss then show again", "verify", "finish", "observe", "seen", "filters", "override"}).Draw(rt, label)
			switch step {
			case "filters", "override":
				p.drawSave(rt, label)
			case "full":
				f := drawFixture(rt, label)
				updated := map[int]time.Time{}
				for id := range f.entries {
					updated[id] = now.Add(-72 * time.Hour)
				}
				up.setEntries(f.entries, updated)
				up.setLibrary(f.copies)
				p.run(ctx, passes.KindFull)
			case "quick":
				p.run(ctx, passes.KindQuick)
			case "dismiss", "show again":
				p.triageThroughRoutes(rt, label, step == "dismiss")
			case "dismiss then show again":
				p.triageThroughRoutes(rt, label, true)
				held = append(held, read())
				p.triageThroughRoutes(rt, label+" again", false)
			case "verify":
				id := rapid.SampledFrom(ids).Draw(rt, label+" entry")
				if _, err := p.c.scout.VerifyEntry(ctx, p.c.db.state, id); err != nil {
					rt.Fatalf("%s: VerifyEntry(%d): %v", label, id, err)
				}
			case "finish":
				p.finishRun(rt)
			case "observe":
				p.observeRadarr(rt)
			case "seen":
				p.markSeenThroughRoutes(rt, label)
			}
			held = append(held, read())
		}
		// A settings save always commits and names settings, so its frame
		// closes the log: every earlier revision's frame was sent before it.
		p.saveSettings(rt, &settings.Display{ShortcutsOff: true})
		sent := frames.through(rt, read().rev, 10*time.Second)

		for i := 1; i < len(held); i++ {
			before, after := held[i-1], held[i]
			named := map[wire.ChangeKind]bool{}
			for _, c := range sent {
				if uint64(c.Rev) > before.rev && uint64(c.Rev) <= after.rev {
					for _, k := range c.Kinds {
						named[k] = true
					}
				}
			}
			keys := map[clientKey]bool{}
			for k := range before.rows {
				keys[k] = true
			}
			for k := range after.rows {
				keys[k] = true
			}
			for _, k := range slices.SortedFunc(maps.Keys(keys), compareClientKeys) {
				if reflect.DeepEqual(before.rows[k], after.rows[k]) {
					continue
				}
				if want := rowKind[k.kind]; !named[want] {
					rt.Errorf("revisions %d to %d moved %+v, and no frame of theirs names %s (named %v)", before.rev, after.rev, k, want, slices.Sorted(maps.Keys(named)))
				}
			}
		}
	})
}

// triageThroughRoutes dismisses, or shows again, a drawn set of copies
// through the dismissal routes, one copy per call or in one bulk call.
func (p *passHarness) triageThroughRoutes(t *rapid.T, label string, dismiss bool) {
	owner := p.ownerSession(t, time.Now())
	copies, ds := p.copies(t), p.dismissals(t)
	var items []string
	var keys []view.Key
	for _, k := range slices.SortedFunc(maps.Keys(copies), compareCopyKeys) {
		c := copies[k]
		_, dismissed := ds[k]
		eligible := dismissed
		if dismiss {
			eligible = !dismissed && c.Judged.Finding != "" && c.Shape != view.ShapeHidden
		}
		if !eligible || !rapid.Bool().Draw(t, fmt.Sprintf("%s %v", label, k)) {
			continue
		}
		keys = append(keys, k)
		if dismiss {
			items = append(items, fmt.Sprintf(`{"al_id":%d,"arr":%q,"release_key":%q}`, k.AniListID, k.Arr, c.ReleaseKey()))
		} else {
			items = append(items, fmt.Sprintf(`{"al_id":%d,"arr":%q}`, k.AniListID, k.Arr))
		}
	}
	if len(keys) == 0 {
		return
	}
	if rapid.Bool().Draw(t, label+" bulk") {
		target := map[bool]string{true: "/api/v1/triage/dismissals", false: "/api/v1/triage/dismissals/restore"}[dismiss]
		res := decodeAnswer[wire.DismissalBulkResult](t, label+" POST "+target,
			p.call(t, owner, http.MethodPost, target, []byte(`{"items":[`+strings.Join(items, ",")+`]}`)), http.StatusOK)
		want := map[bool]wire.DismissalOutcome{true: wire.OutcomeDismissed, false: wire.OutcomeRestored}[dismiss]
		for _, it := range res.Items {
			if it.Outcome != want {
				t.Fatalf("%s: bulk outcome %+v, want %s for every copy", label, it, want)
			}
		}
	} else {
		for i, k := range keys {
			if dismiss {
				c := copies[k]
				decodeAnswer[wire.Dismissal](t, label+" PUT", p.dismiss(t, owner, k, c.ReleaseKey()), http.StatusOK)
			} else if w := p.call(t, owner, http.MethodDelete, dismissalPath(k), nil); w.Code != http.StatusNoContent {
				t.Fatalf("%s: Show again of item %d %v = %d %s, want 204", label, i, k, w.Code, w.Body)
			}
		}
	}
	after := p.dismissals(t)
	for _, k := range keys {
		if _, ok := after[k]; ok != dismiss {
			t.Fatalf("%s: after the route, %v dismissed %t, want %t", label, k, ok, dismiss)
		}
	}
}

// markSeenThroughRoutes moves the owner's mark with Mark all seen to a drawn
// cursor, or with Undo of the stored mark.
func (p *passHarness) markSeenThroughRoutes(t *rapid.T, label string) {
	owner := p.ownerSession(t, time.Now())
	if rapid.Bool().Draw(t, label+" undo") {
		m := p.bootstrapMark(t, owner)
		w := p.call(t, owner, http.MethodPost, "/api/v1/me/last-seen/undo", fmt.Appendf(nil, `{"undo_of":%d}`, m.Seq))
		if w.Code != http.StatusOK && w.Code != http.StatusPreconditionFailed {
			t.Fatalf("%s: Undo of %d = %d %s, want 200 or 412", label, m.Seq, w.Code, w.Body)
		}
		return
	}
	cursor := rapid.Uint64Range(0, p.seqHead(t)+2).Draw(t, label+" mark")
	decodeAnswer[wire.LastSeen](t, label+" mark", p.call(t, owner, http.MethodPut, "/api/v1/me/last-seen", fmt.Appendf(nil, `{"seq":%d}`, cursor)), http.StatusOK)
}

func compareClientKeys(a, b clientKey) int {
	return cmp.Or(strings.Compare(a.kind, b.kind), cmp.Compare(a.entry, b.entry), strings.Compare(a.id, b.id))
}

// TestFullGetPosition: every full GET answers the open store's epoch and the
// revision it read at, which is the store's head while nothing commits
// beside it, and its body shows that revision: a dismissal committed at
// revision R is in the library answered at R.
func TestFullGetPosition(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{feed: true})
	owner := p.ownerSession(t, time.Now())
	get := func(t *testing.T, target string, v any) {
		t.Helper()
		w := p.call(t, owner, http.MethodGet, target, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", target, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatalf("GET %s: %v", target, err)
		}
	}
	head := func(t *testing.T) uint64 {
		t.Helper()
		var rev uint64
		if err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { rev, err = r.Rev(); return err }); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	p.clock.advance(time.Hour)
	f := libraryFixture{entries: map[int]int64{1: gib, 2: gib, 1001: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 2, Group: otherGroup, Size: gib}}}
	f.serve(t, p.up, p.clock.now())
	p.runExecuted(t, passes.KindFull)

	t.Run("every full GET answers the store's head", func(t *testing.T) {
		for _, target := range []string{"/api/v1/bootstrap", "/api/v1/library", "/api/v1/health", "/api/v1/activity", "/api/v1/releases", "/api/v1/feed", "/api/v1/tags"} {
			var env wire.Envelope
			get(t, target, &env)
			if rev := head(t); env.StoreEpoch != wire.StoreEpoch(p.c.db.db.Epoch()) || uint64(env.Rev) != rev || env.Seq == 0 || env.Wire != wire.Version || env.Build == "" {
				t.Errorf("GET %s envelope %+v, want the open store's epoch, rev %d, a seq, wire %d and the build", target, env, rev, wire.Version)
			}
		}
	})

	t.Run("the body shows the answer's revision", func(t *testing.T) {
		var k view.Key
		var release string
		for key, c := range p.copies(t) {
			if c.Judged.Finding != "" && c.Shape != view.ShapeHidden {
				k, release = key, c.ReleaseKey()
				break
			}
		}
		if release == "" {
			t.Fatal("the fixture judged no copy with a finding to dismiss")
		}
		decodeAnswer[wire.Dismissal](t, "dismiss", p.dismiss(t, owner, k, release), http.StatusOK)
		rev := head(t)
		var lib wire.Library
		get(t, "/api/v1/library?dismissed=1&limit=200", &lib)
		id := fmt.Sprintf("%d:%s", k.AniListID, k.Arr)
		if uint64(lib.Rev) != rev || !slices.ContainsFunc(lib.Items, func(c wire.LibraryCopy) bool { return c.ID == id && c.Dismissal != nil }) {
			t.Errorf("library at rev %d with dismissed copies %+v, want rev %d holding %s", lib.Rev, lib.Items, rev, id)
		}
	})
}

// TestFramesNameKinds: a commit's changed frame names the kinds of the
// tables it wrote and carries no rows, and an input row speaks for entry
// whether or not the view holds a copy of its id.
func TestFramesNameKinds(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	s := p.openStream(t, p.ownerSession(t, time.Now()))
	golden := goldenKeys(t)
	at := p.clock.now()
	held := view.Key{Arr: library.ArrSonarr, AniListID: 21}
	commit := func(t *testing.T, body func(*store.Tx) error) (wire.Changed, json.RawMessage) {
		t.Helper()
		if err := p.c.db.db.Write(t.Context(), opTestInputs, body); err != nil {
			t.Fatal(err)
		}
		return s.nextChanged(t, 5*time.Second)
	}
	entries := func(id int) func(*store.Tx) error {
		return func(tx *store.Tx) error {
			_, err := p.deps.schema.inputs.PutEntries(tx, []seadex.Entry{{AniListID: id, Notes: "n"}})
			return err
		}
	}

	t.Run("a copy write names copy and carries no rows", func(t *testing.T) {
		c, raw := commit(t, func(tx *store.Tx) error {
			cp := judgedCopy(1)
			_, err := p.deps.schema.view.Put(tx, held, &cp, view.PutOptions{Now: at})
			return err
		})
		if !slices.Contains(c.Kinds, wire.KindCopy) {
			t.Errorf("kinds %v, want copy among them", c.Kinds)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(fields)); !slices.Equal(got, golden) {
			t.Errorf("frame fields %v, want only the changed golden's %v", got, golden)
		}
	})
	for _, c := range []struct {
		name string
		id   int
	}{{"a catalogue row of an id the view holds no copy of names entry", 9999}, {"a catalogue row of a held copy's id names entry", held.AniListID}} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := commit(t, entries(c.id)); !slices.Equal(got.Kinds, []wire.ChangeKind{wire.KindEntry}) {
				t.Errorf("kinds %v, want [entry]", got.Kinds)
			}
		})
	}
}

var errBatchCall = errors.New("the failing call of its group")

// TestBatchBodiesAreIdempotent runs rounds of concurrent grouped writes
// with one test call failing per round, so bbolt reruns the rest of the
// group (R 2.3 item 9): what a rerun body committed appears exactly once,
// and the failing call's never.
func TestBatchBodiesAreIdempotent(t *testing.T) {
	t.Run("test bodies in one batch", testBatchTestBodies)
	t.Run("bulk dismissal routes", testBatchBulkRoutes)
}

// testBatchTestBodies groups test bodies that each write a row, queue a
// diagnostics line and register an after-commit function.
func testBatchTestBodies(t *testing.T) {
	rec := capture.Default(t)
	h := newHarness(t, harnessOptions{})
	const rounds, calls = 20, 8
	reran := false
	for round := range rounds {
		fail := (round * 3) % calls
		var runs, after [calls]atomic.Int32
		errs := make([]error, calls)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range calls {
			key := uint64(round*calls + i + 1)
			wg.Go(func() {
				<-start
				errs[i] = h.st.Write(t.Context(), opTestObserve, func(tx *store.Tx) error {
					runs[i].Add(1)
					if err := h.derived.Put(tx.Tx, key, &harnessRow{N: i}); err != nil {
						return err
					}
					tx.AfterCommit(func() { after[i].Add(1) })
					tx.Line(slog.LevelInfo, "batch body committed", "call", key)
					if i == fail {
						return errBatchCall
					}
					return nil
				})
			})
		}
		close(start)
		wg.Wait()
		lines := map[string]int{}
		for _, v := range rec.AttrValuesExact("batch body committed", "call") {
			lines[v]++
		}
		err := h.st.View(t.Context(), func(r *bolttable.ReadTx) error {
			for i := range calls {
				key := uint64(round*calls + i + 1)
				_, found, err := h.derived.Get(r, key)
				if err != nil {
					return err
				}
				committed := i != fail
				if runs[i].Load() > 1 {
					reran = true
				}
				switch {
				case committed && errs[i] != nil:
					t.Errorf("round %d call %d: %v, want a commit", round, i, errs[i])
				case !committed && !errors.Is(errs[i], errBatchCall):
					t.Errorf("round %d call %d: %v, want its own error", round, i, errs[i])
				}
				want := map[bool]int32{true: 1}[committed]
				if found != committed || after[i].Load() != want || int32(lines[strconv.FormatUint(key, 10)]) != want {
					t.Errorf("round %d call %d (ran %d times, committed %t): row %t, after-commit ran %d times, line written %d times; want %d of each",
						round, i, runs[i].Load(), committed, found, after[i].Load(), lines[strconv.FormatUint(key, 10)], want)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !reran {
		t.Fatalf("no round grouped a call with the failing one, so no body ran twice")
	}
}

// testBatchBulkRoutes groups concurrent bulk dismiss, then bulk Show again,
// calls with test bodies, one of which fails: each call answers every copy
// done, its copies' dismissals are set or gone, and it logs one line.
func testBatchBulkRoutes(t *testing.T) {
	rec := capture.Default(t)
	const routes, perCall, bodies, rounds = 4, 2, 4, 10
	f := libraryFixture{entries: map[int]int64{}}
	for i := range routes * perCall {
		id := 1 + i/2 + 1000*(i%2)
		f.copies = append(f.copies, fixtureCopy{ID: id, Group: otherGroup, Size: gib})
		f.entries[id] = gib
	}
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{testTables: true})
	copies := firstFullCheck(t, p, &f)
	owner := p.ownerSession(t, time.Now())
	reran := false
	for round := range rounds {
		dismiss := round%2 == 0
		target, done, msg := "/api/v1/triage/dismissals/restore", wire.OutcomeRestored, "shown again"
		if dismiss {
			target, done, msg = "/api/v1/triage/dismissals", wire.OutcomeDismissed, "dismissed"
		}
		type routeCall struct {
			r  *http.Request
			ap access.Principal
			w  *httptest.ResponseRecorder
		}
		calls := make([]routeCall, routes)
		for i := range calls {
			var items []string
			for _, fc := range f.copies[i*perCall : (i+1)*perCall] {
				k := fc.key()
				it := fmt.Sprintf(`{"al_id":%d,"arr":%q}`, k.AniListID, k.Arr)
				if dismiss {
					c := copies[k]
					it = fmt.Sprintf(`{"al_id":%d,"arr":%q,"release_key":%q}`, k.AniListID, k.Arr, c.ReleaseKey())
				}
				items = append(items, it)
			}
			calls[i].r = p.request(t, owner, http.MethodPost, target, []byte(`{"items":[`+strings.Join(items, ",")+`]}`))
		}
		var runs [bodies]atomic.Int32
		errs := make([]error, bodies)
		lines := len(rec.Records())
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range calls {
			wg.Go(func() {
				<-start
				calls[i].w = p.serveDaemon(calls[i].r)
			})
		}
		for i := range bodies {
			key := uint64(round*bodies + i + 1)
			wg.Go(func() {
				<-start
				errs[i] = p.c.db.db.Write(t.Context(), opTestObserve, func(tx *store.Tx) error {
					runs[i].Add(1)
					if err := p.h.derived.Put(tx.Tx, key, &harnessRow{N: i}); err != nil {
						return err
					}
					if i == 0 {
						return errBatchCall
					}
					return nil
				})
			})
		}
		close(start)
		wg.Wait()
		for i := range bodies {
			if runs[i].Load() > 1 {
				reran = true
			}
			if want := map[bool]error{true: errBatchCall}[i == 0]; !errors.Is(errs[i], want) || (want == nil && errs[i] != nil) {
				t.Errorf("round %d test body %d: %v, want %v", round, i, errs[i], want)
			}
		}
		for i, c := range calls {
			res := decodeAnswer[wire.DismissalBulkResult](t, fmt.Sprintf("round %d call %d", round, i), c.w, http.StatusOK)
			if len(res.Items) != perCall || res.Skipped != 0 {
				t.Errorf("round %d call %d answered %+v, want %d copies %s and none skipped", round, i, res, perCall, done)
			}
			for _, it := range res.Items {
				if it.Outcome != done {
					t.Errorf("round %d call %d: %+v, want %s", round, i, it, done)
				}
			}
		}
		want := map[bool]int{true: len(f.copies)}[dismiss]
		if ds := p.dismissals(t); len(ds) != want {
			t.Errorf("round %d: %d dismissals after every copy was %s, want %d", round, len(ds), done, want)
		}
		logged := 0
		for _, r := range rec.Records()[lines:] {
			if r.Message == msg {
				logged++
			}
		}
		if logged != routes {
			t.Errorf("round %d: %q logged %d times, want once per call (%d)", round, msg, logged, routes)
		}
	}
	if !reran {
		t.Fatalf("no round grouped a call with the failing one, so no body ran twice")
	}
}

// startKeys settles the key file over db with the key file at dir/keys, as
// compose does. The caller calls stop, which closes the key file, before the
// next start opens it.
func startKeys(t *testing.T, db *store.Store, ss *storeSchema, dir string) (keys *sealed.Sealer, stop func()) {
	t.Helper()
	path := filepath.Join(dir, "keys", "seadex-scout.key")
	kf, err := sealed.OpenKeyFile(t.Context(), path)
	return settleKeys(t.Context(), db, ss, path, kf, err), func() { closeKeyFile(kf) }
}

// TestAccountsSecrets is the accounts half of a store reset: the reset file
// holds no key pair, the daemon's first start creates one under the key
// file, and the next start keeps it.
func TestAccountsSecrets(t *testing.T) {
	dir := t.TempDir()
	path := garbageStore(t, dir)
	if code := runStoreCommand([]string{"reset"}, path); code != 0 {
		t.Fatalf("store reset exit = %d, want 0", code)
	}
	ss, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	read := func(st *store.Store, keys *sealed.Sealer) (accounts.Secrets, bool, string) {
		var sec accounts.Secrets
		var found bool
		var origin string
		err := st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
			if sec, found, err = ss.accounts.Secrets(r, keys); err != nil {
				return err
			}
			origin, err = st.Origin(r)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return sec, found, origin
	}
	st, err := store.Open(path, ss.schema, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var held bool
	if err := st.View(t.Context(), func(r *bolttable.ReadTx) (err error) { held, err = ss.accounts.HasSecrets(r); return err }); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if held {
		t.Fatal("the reset file holds a key pair before any start")
	}
	start := func() (accounts.Secrets, bool, string) {
		db, err := openStore(t.Context(), &ss, path, store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := db.db.Close(); err != nil {
				t.Error(err)
			}
		}()
		keys, stop := startKeys(t, db.db, &ss, dir)
		defer stop()
		return read(db.db, keys)
	}
	first, found, origin := start()
	if !found || len(first.FailureKey) != access.SealerKeySize || len(first.DeviceKey) != access.SealerKeySize {
		t.Fatalf("after the first start the key pair is %d and %d bytes (found %t), want %d each", len(first.FailureKey), len(first.DeviceKey), found, access.SealerKeySize)
	}
	if origin != store.OriginReset {
		t.Errorf("origin after the first start = %q, want %s", origin, store.OriginReset)
	}
	if again, _, _ := start(); !bytes.Equal(again.FailureKey, first.FailureKey) || !bytes.Equal(again.DeviceKey, first.DeviceKey) {
		t.Error("the second start rewrote the key pair")
	}
}

var opTestStart = store.Op{Name: "test.start", Kind: store.KindProgress}

// TestStartOutlivesASecretsFault: a key pair that does not decode fails only
// the accounts step; the start transaction still closes an interrupted run,
// and the start logs one ERROR naming the restore and the stop it needs.
func TestStartOutlivesASecretsFault(t *testing.T) {
	rec := capture.Default(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "seadex-scout.db")
	kf, err := sealed.OpenKeyFile(t.Context(), filepath.Join(dir, "keys", "seadex-scout.key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := kf.Create(t.Context()); err != nil {
		t.Fatal(err)
	}
	keys := kf.Sealer()
	ss, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path, ss.schema, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var id uint64
	err = st.Write(t.Context(), opTestStart, func(tx *store.Tx) error {
		if err := ss.accounts.EnsureSecrets(tx, keys); err != nil {
			return err
		}
		rec := startedRun(passes.KindFull, passes.SourcePoll, time.Now())
		id = rec.ID
		return ss.runs.Begin(tx, rec)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	corruptLiveRow(t, path, `"device_generation":`)
	if err := kf.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := openStore(t.Context(), &ss, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.db.Close()
	keys, stop := startKeys(t, db.db, &ss, dir)
	defer stop()
	var run passes.Record
	var secretsErr error
	err = db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		_, _, secretsErr = ss.accounts.Secrets(r, keys)
		run, _, err = ss.runs.Run(r, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(secretsErr, bolttable.ErrCorrupt) {
		t.Fatalf("the key pair reads %v, want ErrCorrupt: the fixture did not corrupt it", secretsErr)
	}
	if run.Result != passes.ResultInterrupted {
		t.Errorf("the run left started reads %q after the start, want %q", run.Result, passes.ResultInterrupted)
	}
	if n := rec.CountLevel(slog.LevelError, "accounts key pair"); n != 1 || rec.CountLevel(slog.LevelError, "store restore") != 1 {
		t.Errorf("ERROR lines naming the key pair = %d, want 1 naming store restore: %v", n, rec.Messages())
	}
	if n := rec.CountLevel(slog.LevelError, "stop the container"); n != 1 {
		t.Errorf("ERROR lines saying to stop the container = %d, want 1: restore refuses while the daemon holds the lock: %v", n, rec.Messages())
	}
	if v, _ := rec.AttrValue("accounts key pair", "error"); !strings.Contains(v, "accounts.secrets") {
		t.Errorf("the key pair line's error = %q, want it naming accounts.secrets", v)
	}
}

// TestStartLogsAFailedSecretsWrite: a key pair write that fails to commit
// logs one ERROR and names no restore, because the file holds no pair to
// replace.
func TestStartLogsAFailedSecretsWrite(t *testing.T) {
	rec := capture.Default(t)
	ss, err := newStoreSchema(time.Now)
	if err != nil {
		t.Fatal(err)
	}
	errFault := errors.New("injected commit fault")
	dir := t.TempDir()
	db, err := openStore(t.Context(), &ss, filepath.Join(dir, "seadex-scout.db"), store.Options{CommitFault: func(ctx context.Context) error {
		if op, _ := store.OpOf(ctx); op == accounts.OpSecrets.Name {
			return errFault
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer db.db.Close()
	_, stop := startKeys(t, db.db, &ss, dir)
	defer stop()
	var found bool
	err = db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		found, err = ss.accounts.HasSecrets(r)
		return err
	})
	if err != nil || found {
		t.Fatalf("after the failed write the key pair reads found %t, %v; want none", found, err)
	}
	if n := rec.CountLevel(slog.LevelError, "accounts key pair"); n != 1 || rec.Count("store restore") != 0 {
		t.Errorf("ERROR lines naming the key pair = %d, want 1 naming no store restore: %v", n, rec.Messages())
	}
	if v, _ := rec.AttrValue("accounts key pair", "error"); !strings.Contains(v, errFault.Error()) {
		t.Errorf("the key pair line's error = %q, want the commit fault", v)
	}
}

// TestAccountsSeenMark: the composed creation hook writes the new owner's
// first seen mark through triage, at the sequence head just after the
// creation, at the account's creation time.
func TestAccountsSeenMark(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	for range 2 {
		if err := p.c.db.db.Write(t.Context(), opGoldenSeq, func(tx *store.Tx) error { _, err := tx.Seq(); return err }); err != nil {
			t.Fatal(err)
		}
	}
	owner, found, err := p.c.accounts.UserByID(t.Context(), p.owner(t).ID)
	if err != nil || !found {
		t.Fatalf("UserByID(owner) = found %v, %v", found, err)
	}
	if mark := p.creationMark(t, owner.ID); mark.Seq != 2 || !mark.At.Equal(owner.CreatedAt) {
		t.Errorf("the owner's seen mark = %+v, want the head 2 at the account's creation %v", mark, owner.CreatedAt)
	}
}
