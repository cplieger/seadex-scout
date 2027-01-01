package healthmark_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthmark"
)

type healthBody struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons"`
}

func healthz(t *testing.T, s *healthmark.Status) (int, healthBody) {
	t.Helper()
	rec := httptest.NewRecorder()
	health.CheckHandler(s.Checks()...).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	var b healthBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, b
}

// failing lists the sentences of s's failing checks, in Checks order.
func failing(s *healthmark.Status) []string {
	var out []string
	for _, c := range s.Checks() {
		if !c.Signal.Healthy() {
			out = append(out, c.Reason)
		}
	}
	return out
}

// statusSentence is listed while the daemon is not ready or is draining.
const statusSentence = "seadex-scout is starting or stopping"

// ownerSentence is listed while the owner of the verdict has stopped setting it.
const ownerSentence = "seadex-scout's health check has stopped updating"

// loopSentences is each work loop's one fixed plain sentence.
var loopSentences = map[healthmark.LoopID]string{
	healthmark.LoopPasses:    "the pass executor has stopped finishing passes",
	healthmark.LoopArrWatch:  "the arr watch loop has stopped",
	healthmark.LoopFeed:      "the feed watch loop has stopped",
	healthmark.LoopStoreCare: "the store care loop has stopped",
	healthmark.LoopHold:      "the loop that looks after the closed store has stopped",
}

// tick is how often the owner sets the verdict.
const tick = 5 * time.Second

// start runs s's owner until the test ends and lets its first set land.
func start(t *testing.T, s *healthmark.Status) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	synctest.Wait()
	return cancel
}

// advance moves the bubble's clock by d and lets every goroutine settle.
func advance(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// running is a ready Status whose owner runs, read after its next set.
func running(t *testing.T) *healthmark.Status {
	t.Helper()
	s := healthmark.New()
	start(t, s)
	s.Ready()
	advance(tick)
	return s
}

// A loop's id is logged as loop_id by health.loop.stalled, which an alert
// may key on.
func TestLoopIDs(t *testing.T) {
	want := map[healthmark.LoopID]string{
		healthmark.LoopPasses:    "passes",
		healthmark.LoopArrWatch:  "arr_watch",
		healthmark.LoopFeed:      "feed",
		healthmark.LoopStoreCare: "store_care",
		healthmark.LoopHold:      "hold",
	}
	for id, code := range want {
		if string(id) != code {
			t.Errorf("loop %q, want the id %q", id, code)
		}
	}
}

// Two failing checks answer in check order.
func TestChecksAnswerInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := healthmark.New()
		mustLoop(t, s, healthmark.LoopHold, health.Lease{Interval: time.Minute, Cycles: 3})
		start(t, s)
		s.Ready()
		advance(tick)
		if code, b := healthz(t, s); code != http.StatusOK || b.Status != "ok" || len(b.Reasons) != 0 {
			t.Fatalf("with no reason: %d %+v, want 200 {status: ok}", code, b)
		}
		advance(4 * time.Minute)
		s.Close()
		_, b := healthz(t, s)
		if want := []string{statusSentence, loopSentences[healthmark.LoopHold]}; !slices.Equal(b.Reasons, want) {
			t.Errorf("two reasons: %v, want %v in check order", b.Reasons, want)
		}
	})
}

// Checks is the phase's check, the owner's and one per loop, each a fixed
// sentence. An unknown commit has no check: the process exits.
func TestChecksCarryNoCode(t *testing.T) {
	checks := healthmark.New().Checks()
	if want := 2 + len(loopSentences); len(checks) != want {
		t.Fatalf("%d checks, want the phase's, the owner's and one per loop (%d)", len(checks), want)
	}
	if checks[0].Reason != statusSentence || checks[1].Reason != ownerSentence {
		t.Errorf("first checks' sentences %q, %q, want %q, %q", checks[0].Reason, checks[1].Reason, statusSentence, ownerSentence)
	}
	for _, c := range checks {
		if strings.Contains(c.Reason, "/") {
			t.Errorf("a check's sentence %q names a path", c.Reason)
		}
		for id := range loopSentences {
			if c.Reason == string(id) {
				t.Errorf("a check's sentence is the loop id %q", id)
			}
		}
	}
}
