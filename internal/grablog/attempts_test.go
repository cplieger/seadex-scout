package grablog_test

import (
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
)

// TestAttemptState: an attempt the arr shows no grab of, at its request,
// inside the call's window, and past it with the arr read and not.
func TestAttemptState(t *testing.T) {
	mayNotHaveRun := doubt
	mayNotHaveRun.Failure.MayHaveRun = false
	for name, tc := range map[string]struct {
		answer *grablog.Answer
		state  grablog.State
		after  grablog.State
		open   bool
	}{
		"no answer yet":                       {state: grablog.Sending, after: grablog.NotSeen, open: true},
		"accepted":                            {answer: &accepted, state: grablog.Grabbed, after: grablog.NotSeen, open: true},
		"an error it may have grabbed before": {answer: &doubt, state: grablog.Unconfirmed, after: grablog.NotSeen, open: true},
		"an answer nobody could read":         {answer: &grablog.Answer{Code: grablog.AnswerUnknown}, state: grablog.Unconfirmed, after: grablog.NotSeen, open: true},
		"refused":                             {answer: &refusal, state: grablog.Refused, after: grablog.Refused},
		"an error before it could grab":       {answer: &mayNotHaveRun, state: grablog.Refused, after: grablog.Refused},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			id := f.request(sonarr1, "g1")
			if tc.answer != nil {
				f.now = t0.Add(time.Minute)
				f.answer(id, *tc.answer)
			}
			g := f.want(sonarr1, tc.state, tc.open)
			if g.Source != grablog.SourceUI || !g.At.Equal(f.now) || g.Attempt == nil || g.Attempt.ID != id || g.Title != "[Group] Show - g1" {
				t.Errorf("grab = %+v, want attempt %d's, from the web UI at %v", g, id, f.now)
			}
			f.hear("sonarr", nil)
			f.now = t0.Add(grablog.CallWindow - time.Second)
			f.want(sonarr1, tc.state, tc.open)
			f.now = t0.Add(grablog.CallWindow)
			f.want(sonarr1, tc.after, false)
			f.log.Heard("sonarr", nil)
			f.want(sonarr1, tc.state, false)
		})
	}
}

// TestInterrupt: a restart answers what the last process left open, keeps
// every other answer, and the doubt still guards for the rest of its window.
func TestInterrupt(t *testing.T) {
	f := newFixture(t)
	open := f.request(sonarr1, "g1")
	f.answer(f.request(sonarr2, "g2"), refusal)
	f.now = t0.Add(time.Minute)
	f.restart(func(s string) string { return s })
	storetest.Write(t, f.st, f.log.Interrupt)
	g := f.want(sonarr1, grablog.Unconfirmed, true)
	if g.Attempt.ID != open || g.Attempt.Answer.Code != grablog.AnswerInterrupted || !g.Attempt.AnsweredAt.Equal(f.now) || !g.Attempt.RequestedAt.Equal(t0) {
		t.Errorf("attempt = %+v, answer %+v; want it interrupted now", g.Attempt, g.Attempt.Answer)
	}
	f.want(sonarr2, grablog.Refused, false)
	f.hear("sonarr", nil)
	f.now = t0.Add(grablog.CallWindow)
	f.want(sonarr1, grablog.NotSeen, false)
}

func TestAnAttemptAndItsGrabAreOneRow(t *testing.T) {
	// The arr's clock may lag: a grab up to two minutes older than its request
	// is the request's all the same.
	for name, tc := range map[string]struct {
		grabbed time.Duration
		joined  bool
	}{
		"a grab after the request":                {grabbed: time.Minute, joined: true},
		"a grab at the end of the window":         {grabbed: 25 * time.Minute, joined: true},
		"a grab an arr's slow clock dates before": {grabbed: -119 * time.Second, joined: true},
		"a grab of before the request":            {grabbed: -2 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			id := f.requestAs(&grablog.Attempt{Copy: sonarr1, GUID: "g-H1", FeedItem: "nyaa:1", Release: "release-1", Tier: "best"})
			f.now = t0.Add(26 * time.Minute)
			f.hear("sonarr", []grablog.HistoryRecord{grabbed(1, t0.Add(tc.grabbed), "H1", 1)}, queued("H1", "downloading"))
			if !tc.joined {
				f.want(sonarr1, grablog.Sending, true)
				if n := len(f.read().Since(time.Time{})); n != 2 {
					t.Errorf("%d grabs, want the attempt and the older grab", n)
				}
				return
			}
			g := f.want(sonarr1, grablog.Downloading, true)
			if g.ID != "sonarr-1" || g.Source != grablog.SourceUI || g.FeedItem != "nyaa:1" || g.Release != "release-1" || g.Tier != "best" || g.Attempt.ID != id {
				t.Errorf("grab = %+v, want H1 with the attempt's copy and release", g)
			}
			f.answer(id, accepted)
			if g := f.want(sonarr1, grablog.Downloading, true); g.Attempt.Answer == nil {
				t.Error("the answer that came after the grab is not on it")
			}
		})
	}

	t.Run("a refused attempt is never joined by its retry's grab", func(t *testing.T) {
		f := newFixture(t)
		first := f.request(sonarr1, "g-H1")
		f.answer(first, refusal)
		f.now = t0.Add(time.Second)
		retry := f.request(sonarr1, "g-H1")
		f.answer(retry, accepted)
		f.now = t0.Add(time.Minute)
		f.hear("sonarr", []grablog.HistoryRecord{grabbed(1, t0.Add(2*time.Second), "H1", 1)}, queued("H1", "downloading"))
		of := f.read().OfCopy(sonarr1)
		if len(of) != 2 || of[0].Attempt.ID != retry || of[0].State != grablog.Downloading || of[1].Attempt.ID != first || of[1].State != grablog.Refused {
			t.Errorf("grabs = %+v, want the retry downloading above the refused attempt", of)
		}
	})

	t.Run("a grab of a refused attempt's release is the feed's own", func(t *testing.T) {
		f := newFixture(t)
		f.answer(f.request(sonarr1, "g-H1"), refusal)
		ds := grablog.Downloads(f.now, []grablog.HistoryRecord{grabbed(1, t0.Add(time.Second), "H1", 1), grabbed(2, t0.Add(-time.Hour), "H2", 1)}, nil)
		ds[0].Copy, ds[0].FeedItem = sonarr1, "nyaa:1"
		f.log.Heard("sonarr", ds)
		all := f.read().Since(time.Time{})
		if len(all) != 3 || all[0].Source != grablog.SourceFeed || all[0].Attempt != nil || all[1].State != grablog.Refused || all[2].Source != grablog.SourceArr {
			t.Errorf("grabs = %+v, want the feed's, the refused attempt and the arr's own", all)
		}
	})

	t.Run("each of two attempts at one release has the grab it asked for", func(t *testing.T) {
		f := newFixture(t)
		first := f.request(sonarr1, "guid")
		f.now = t0.Add(time.Hour)
		second := f.request(sonarr1, "guid")
		f.now = t0.Add(2 * time.Hour)
		one, two := grabbed(1, t0.Add(time.Minute), "H1", 1), grabbed(3, t0.Add(61*time.Minute), "H2", 1)
		one.GUID, two.GUID = "guid", "guid"
		f.hear("sonarr", []grablog.HistoryRecord{one, ended(2, t0.Add(2*time.Minute), "H1", grablog.EventFailed, 1), two}, queued("H2", "downloading"))
		of := f.read().OfCopy(sonarr1)
		if len(of) != 2 || of[0].DownloadID != "H2" || of[0].Attempt.ID != second || of[1].DownloadID != "H1" || of[1].Attempt.ID != first {
			t.Errorf("grabs = %+v, want H2 for attempt %d and H1 for attempt %d", of, second, first)
		}
	})

	// The same torrent grabbed again keeps its download id, so both attempts
	// became one download: the newer has it, the older shows what it shows.
	t.Run("an older attempt at a download a newer one took is not in progress", func(t *testing.T) {
		f := newFixture(t)
		older := f.request(sonarr1, "g-H1")
		f.answer(older, accepted)
		f.now = t0.Add(5 * time.Minute)
		newer := f.request(sonarr1, "g-H1")
		f.answer(newer, accepted)
		f.now = t0.Add(6 * time.Minute)
		history := []grablog.HistoryRecord{
			grabbed(1, t0.Add(time.Second), "H1", 1), ended(2, t0.Add(time.Minute), "H1", grablog.EventFailed, 1), grabbed(3, t0.Add(5*time.Minute), "H1", 1),
		}
		want := func(state grablog.State, inProgress bool) {
			t.Helper()
			of := f.read().OfCopy(sonarr1)
			if len(of) != 2 || of[0].Attempt.ID != newer || of[1].Attempt.ID != older || of[0].ID == of[1].ID ||
				of[0].State != state || of[1].State != state || of[0].InProgress != inProgress || of[1].InProgress {
				t.Errorf("grabs = %+v, want attempt %d's above %d's, both %s and only the first in progress %t", of, newer, older, state, inProgress)
			}
		}
		f.hear("sonarr", history, queued("H1", "downloading"))
		want(grablog.Downloading, true)
		f.hear("sonarr", append(history, ended(4, t0.Add(6*time.Minute), "H1", grablog.EventImported, 1)))
		want(grablog.Imported, false)
		if got := f.guard(sonarr1); got != "" {
			t.Errorf("Guard refuses with %q after the import", got)
		}
		f.now = t0.Add(time.Hour)
		want(grablog.Imported, false)
	})

	t.Run("two copies' attempts of one release: the newer holds its grab", func(t *testing.T) {
		f := newFixture(t)
		f.answer(f.requestAs(&grablog.Attempt{Copy: sonarr1, GUID: "g-H1", FeedItem: "nyaa:1"}), doubt)
		f.answer(f.request(sonarr2, "g-H1"), doubt)
		f.now = t0.Add(time.Minute)
		f.hear("sonarr", []grablog.HistoryRecord{grabbed(1, t0.Add(time.Second), "H1", 1)}, queued("H1", "downloading"))
		f.want(sonarr2, grablog.Downloading, true)
		if g := f.want(sonarr1, grablog.Downloading, false); g.FeedItem != "nyaa:1" {
			t.Errorf("the older copy's grab = %+v, want its own feed item", g)
		}
	})

	t.Run("another arr's grab of the same guid is not it", func(t *testing.T) {
		f := newFixture(t)
		f.answer(f.request(radarr3, "g-H1"), accepted)
		f.now = t0.Add(time.Minute)
		f.hear("radarr", nil)
		f.hear("sonarr", []grablog.HistoryRecord{grabbed(1, t0.Add(time.Second), "H1", 1)})
		f.want(radarr3, grablog.Grabbed, true)
	})
}

func TestAnswerWakesTheWatch(t *testing.T) {
	f := newFixture(t)
	woken := func() bool {
		select {
		case <-f.log.Answered():
			return true
		default:
			return false
		}
	}
	a := f.request(sonarr1, "g1")
	if woken() {
		t.Error("a request woke the watch")
	}
	f.answer(a, accepted)
	if !woken() {
		t.Error("an answer did not wake the watch")
	}
	f.answer(a, refusal)
	if woken() {
		t.Error("a second answer of one attempt, which changes nothing, woke the watch")
	}
	f.want(sonarr1, grablog.Grabbed, true)
	f.answer(f.request(sonarr2, "g2"), refusal)
	f.answer(f.request(radarr3, "g3"), doubt)
	if !woken() || woken() {
		t.Error("two answers left no wake-up or two, want one pending")
	}
	d := f.request(radarr3, "g4")
	rollback := errors.New("rolled back")
	err := f.st.Write(t.Context(), store.Op{Name: "test"}, func(tx *store.Tx) error {
		return errors.Join(f.log.Answer(tx, d, accepted), rollback)
	})
	if !errors.Is(err, rollback) || woken() {
		t.Errorf("an answer whose write ended with %v woke the watch, or was stored", err)
	}
}

// TestARequestLogsOneLine: a grab about to be sent is one INFO line naming
// its copy and release, the arr's own words cut to a line's bound.
func TestARequestLogsOneLine(t *testing.T) {
	f := newFixture(t)
	rec := capture.Default(t)
	long := strings.Repeat("x", 2*logattr.MaxBytes)
	id := f.requestAs(&grablog.Attempt{Copy: sonarr1, GUID: "g1", Title: long, Indexer: long, Item: 100})
	const msg = "grab requested"
	if n := rec.CountLevel(slog.LevelInfo, msg); n != 1 {
		t.Fatalf("%d INFO lines, want 1: %v", n, rec.Messages())
	}
	for key, want := range map[capture.AttrName]string{"attempt": strconv.FormatUint(id, 10), "arr": "sonarr", "al_id": "1"} {
		if got, _ := rec.AttrValueExact(msg, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	for _, key := range []capture.AttrName{"title", "indexer"} {
		if got, _ := rec.AttrValueExact(msg, key); len(got) > logattr.MaxBytes+len(logattr.TruncMarker) || !strings.HasSuffix(got, logattr.TruncMarker) {
			t.Errorf("%s = %d bytes, want it cut and marked", key, len(got))
		}
	}
}

func TestAnswerLines(t *testing.T) {
	f := newFixture(t)
	rec := capture.Default(t)
	refused := f.request(sonarr1, "g1")
	f.answer(refused, refusal)
	if n := rec.CountLevel(slog.LevelWarn, "grab answered"); n != 1 {
		t.Errorf("WARN lines after a refusal = %d, want 1: %v", n, rec.Messages())
	}
	f.answer(f.request(sonarr2, "g2"), accepted)
	f.answer(f.request(radarr3, "g3"), doubt)
	f.answer(refused, refusal)
	if w, i := rec.CountLevel(slog.LevelWarn, "grab answered"), rec.CountLevel(slog.LevelInfo, "grab answered"); w != 1 || i != 2 {
		t.Errorf("%d WARN and %d INFO lines, want the one refusal and the accepted and the doubtful answer: %v", w, i, rec.Messages())
	}
}

// TestStoredAttemptsKeepTheRulesText: no word of the arr reaches the file
// but through the arr text rule, and a release's guid only as its fingerprint.
func TestStoredAttemptsKeepTheRulesText(t *testing.T) {
	const secret = "sentinel-passkey-5b19"
	f := newFixture(t)
	f.restart(func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") })
	quote := "Couldn't download https://tracker.example/torrent/1/download/" + secret
	hidden := strings.ReplaceAll(quote, secret, "[redacted]")
	sent := &grablog.Attempt{Copy: sonarr1, GUID: "https://tracker.example/dl?passkey=" + secret, Rejections: []string{quote}}
	f.answer(f.requestAs(sent), grablog.Answer{Code: "arr_refused", Failure: arrwalk.ArrFailure{
		Code: arrwalk.FailureStatus, Status: 500, Detail: quote, App: secret, Version: secret, Current: secret,
	}})
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		a, _, err := f.log.LastAttempt(r, sonarr1)
		if !slices.Equal(a.Rejections, []string{hidden}) || a.Answer.Failure.Detail != hidden || a.Answer.Failure.App != "[redacted]" {
			t.Errorf("attempt = %+v, answer %+v; want its rejection and failure through the rule", a, a.Answer)
		}
		return err
	})
	if n := storetest.Count(t, f.st, "grab_attempts", "body || answer like ?", "%"+secret+"%"); n != 0 {
		t.Error("the store holds the secret an arr quoted")
	}
	if sent.Rejections[0] != quote {
		t.Error("Request changed its caller's attempt")
	}
}

func TestLastAttempt(t *testing.T) {
	f := newFixture(t)
	f.request(sonarr1, "old")
	want := grablog.Attempt{
		Copy: sonarr1, GUID: "new", Title: "Show", Indexer: "Nyaa", FeedItem: "nyaa:1", Release: "r", Tier: "best", Item: 100,
		Verdict: "rejected", Rejections: []string{"b", "a"}, BatchID: 7, GrabAnyway: true,
	}
	want.ID = f.requestAs(&want)
	want.RequestedAt = t0
	f.request(sonarr2, "other")
	last := func(k view.Key) (a grablog.Attempt, found bool) {
		t.Helper()
		storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
			a, found, err = f.log.LastAttempt(r, k)
			return err
		})
		return a, found
	}
	got, _ := last(sonarr1)
	if !slices.Equal(got.Rejections, want.Rejections) {
		t.Errorf("rejections = %q, want them as the arr sent them, %q", got.Rejections, want.Rejections)
	}
	got.Rejections, want.Rejections = nil, nil
	if got.GUID != "" || got.ID != want.ID || got.BatchID != 7 || !got.GrabAnyway || got.Verdict != "rejected" || !got.RequestedAt.Equal(t0) || got.Answer != nil || got.Item != 100 {
		t.Errorf("attempt = %+v, want %+v", got, want)
	}
	if a, found := last(radarr3); found {
		t.Errorf("a copy with no attempt answers %+v", a)
	}
}

func TestPrune(t *testing.T) {
	f := newFixture(t)
	f.request(sonarr1, "week")
	f.now = t0.Add(time.Millisecond)
	f.answer(f.request(sonarr2, "newer"), accepted)
	left := func(now time.Time) int {
		t.Helper()
		storetest.Write(t, f.st, func(tx *store.Tx) error {
			more, err := grablog.Prune(tx, now)
			if more {
				t.Error("the prune reports more")
			}
			return err
		})
		return storetest.Count(t, f.st, "grab_attempts", "")
	}
	week := t0.Add(7 * 24 * time.Hour)
	for i, want := range []int{2, 1, 0} {
		if got := left(week.Add(time.Duration(i) * time.Millisecond)); got != want {
			t.Errorf("a week and %d ms on, %d attempts are left, want %d", i, got, want)
		}
	}
}

// TestGuardWhileAnArrIsUnread: before the first answer of an arr and during
// its outage nobody knows what it downloads, so no grab goes out.
func TestGuardWhileAnArrIsUnread(t *testing.T) {
	f := newFixture(t)
	for _, step := range []struct {
		hear func()
		name string
		want grablog.State
	}{
		{name: "before the first tick", want: unread, hear: func() {}},
		{name: "after an answer with no grab", hear: func() { f.hear("sonarr", nil) }},
		{name: "after a failed tick", want: unread, hear: func() { f.log.Heard("sonarr", nil) }},
		{name: "after another arr's answer", want: unread, hear: func() { f.hear("radarr", nil) }},
	} {
		step.hear()
		if got := f.guard(sonarr1); got != step.want {
			t.Errorf("%s: Guard refuses with %q, want %q", step.name, got, step.want)
		}
	}
}

func TestLapsed(t *testing.T) {
	f := newFixture(t)
	f.request(sonarr1, "g1")
	end := t0.Add(grablog.CallWindow)
	for name, tc := range map[string]struct {
		from, to time.Time
		want     bool
	}{
		"before the window ends": {from: t0, to: end.Add(-time.Millisecond)},
		"as it ends":             {from: end.Add(-time.Minute), to: end, want: true},
		"across its end":         {from: end.Add(-time.Second), to: end.Add(time.Minute), want: true},
		"after it":               {from: end, to: end.Add(time.Minute)},
	} {
		storetest.Read(t, f.st, func(r *store.ReadTx) error {
			got, err := f.log.Lapsed(r, tc.from, tc.to)
			if got != tc.want {
				t.Errorf("%s: lapsed = %t, want %t", name, got, tc.want)
			}
			return err
		})
	}
}

// A whole history takes the place of its item's week, leaves every other
// item's, and an attempt still becomes one row with its download.
func TestReadWithAWholeHistory(t *testing.T) {
	f := newFixture(t)
	f.answer(f.request(sonarr1, "asked"), accepted)
	download := func(record, item int, guid string, at time.Time) grablog.Download {
		return grablog.Download{RecordID: record, Item: item, GUID: guid, DownloadID: guid, Copy: sonarr1, State: grablog.Imported, At: at, GrabbedAt: at}
	}
	asked := download(3, 7, "asked", t0.Add(time.Minute))
	f.log.Heard("sonarr", []grablog.Download{asked, download(2, 7, "week", t0), download(9, 8, "other", t0.Add(-time.Hour))})
	whole := map[string]grablog.ItemHistory{"sonarr": {Item: 7, Downloads: []grablog.Download{asked, download(2, 7, "week", t0), download(1, 7, "old", t0.Add(-720*time.Hour))}}}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		g, err := f.log.ReadWith(r, whole)
		if err != nil {
			return err
		}
		var got []string
		for _, x := range g.OfCopy(sonarr1) {
			got = append(got, x.ID+" "+string(x.Source))
		}
		if want := []string{"sonarr-3 ui", "sonarr-2 arr", "sonarr-9 arr", "sonarr-1 arr"}; !slices.Equal(got, want) {
			t.Errorf("the grabs = %q, want %q", got, want)
		}
		return nil
	})
}

// An answer stands though the arr's tick failed since: it is merged for itself
// and changes nothing the log keeps.
func TestReadWithAnAnswerOfAnArrLostSince(t *testing.T) {
	f := newFixture(t)
	f.log.Heard("sonarr", nil)
	old := grablog.Download{RecordID: 1, Item: 7, DownloadID: "old", Copy: sonarr1, State: grablog.Imported, At: t0, GrabbedAt: t0}
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		g, err := f.log.ReadWith(r, map[string]grablog.ItemHistory{"sonarr": {Item: 7, Downloads: []grablog.Download{old}}})
		if err != nil {
			return err
		}
		if got := g.OfCopy(sonarr1); len(got) != 1 || got[0].ID != "sonarr-1" {
			t.Errorf("the grabs = %+v, want the answered one", got)
		}
		week, err := f.log.Read(r)
		if err == nil && (week.Heard("sonarr") || len(week.OfCopy(sonarr1)) != 0) {
			t.Error("the week's grabs took over the answer of one item")
		}
		return err
	})
}
