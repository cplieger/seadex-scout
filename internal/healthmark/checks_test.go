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

// openClasses are the hold state's classes, each with its own sentence.
var openClasses = []healthmark.OpenClass{healthmark.ClassUnreadable, healthmark.ClassFormat, healthmark.ClassUpdateFailed}

func unavailableSentence(c healthmark.OpenClass) string {
	return "the store cannot be opened (" + string(c) + "); stop the container and run " +
		"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"
}

// otherSentence is listed for a class outside openClasses.
const otherSentence = "the store cannot be opened; stop the container and run " +
	"seadex-scout store restore <backup> or seadex-scout store reset seadex-scout"

// loopSentences is each work loop's one fixed plain sentence.
var loopSentences = map[healthmark.LoopID]string{
	healthmark.LoopPasses:    "the pass executor has stopped finishing passes",
	healthmark.LoopArrWatch:  "the arr watch loop has stopped",
	healthmark.LoopFeed:      "the feed watch loop has stopped",
	healthmark.LoopStoreCare: "the store care loop has stopped",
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

func TestReasonCodes(t *testing.T) {
	for c, code := range map[healthmark.OpenClass]string{
		healthmark.ClassUnreadable:   "store_unreadable",
		healthmark.ClassFormat:       "store_format",
		healthmark.ClassUpdateFailed: "store_update_failed",
	} {
		if string(c) != code {
			t.Errorf("open class %q, want %q", c, code)
		}
	}
}

// A loop's id is logged as loop_id by health.loop.stalled, which an alert
// may key on.
func TestLoopIDs(t *testing.T) {
	want := map[healthmark.LoopID]string{
		healthmark.LoopPasses:    "passes",
		healthmark.LoopArrWatch:  "arr_watch",
		healthmark.LoopFeed:      "feed",
		healthmark.LoopStoreCare: "store_care",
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
		s := running(t)
		if code, b := healthz(t, s); code != http.StatusOK || b.Status != "ok" || len(b.Reasons) != 0 {
			t.Fatalf("with no reason: %d %+v, want 200 {status: ok}", code, b)
		}
		s.SetStoreUnavailable(healthmark.ClassFormat)
		s.Close()
		_, b := healthz(t, s)
		if want := []string{statusSentence, unavailableSentence(healthmark.ClassFormat)}; !slices.Equal(b.Reasons, want) {
			t.Errorf("two reasons: %v, want %v in check order", b.Reasons, want)
		}
	})
}

// Checks is the phase's check, the owner's, one per loop, one per open
// class, then one for any other class, each a fixed sentence. An unknown
// commit has no check: the process exits.
func TestChecksCarryNoCode(t *testing.T) {
	s := healthmark.New()
	checks := s.Checks()
	if want := 3 + len(loopSentences) + len(openClasses); len(checks) != want {
		t.Fatalf("%d checks, want the phase's, the owner's, one per loop and open class, and the other class's (%d)", len(checks), want)
	}
	if checks[0].Reason != statusSentence || checks[1].Reason != ownerSentence {
		t.Errorf("first checks' sentences %q, %q, want %q, %q", checks[0].Reason, checks[1].Reason, statusSentence, ownerSentence)
	}
	for _, c := range checks {
		if strings.Contains(c.Reason, "commit") || strings.Contains(c.Reason, "unwritable") {
			t.Errorf("a check names write health: %q", c.Reason)
		}
		for _, c2 := range openClasses {
			if c.Reason == string(c2) {
				t.Errorf("a check's sentence is the code %q", c2)
			}
		}
		if strings.Contains(c.Reason, "/config") {
			t.Errorf("a check's sentence %q names a path", c.Reason)
		}
		for id := range loopSentences {
			if c.Reason == string(id) {
				t.Errorf("a check's sentence is the loop id %q", id)
			}
		}
	}
}

// While the store cannot open, /healthz names store_unavailable through one
// fixed sentence per open class, naming the class and both commands and
// never the file's path.
func TestStoreUnavailableNamesTheClassAndTheCommands(t *testing.T) {
	for _, class := range openClasses {
		t.Run(string(class), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := running(t)
				s.SetStoreUnavailable(class)
				advance(tick)
				want := unavailableSentence(class)
				code, b := healthz(t, s)
				if code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{want}) {
					t.Errorf("/healthz = %d %v, want 503 [%q]", code, b.Reasons, want)
				}
				if healthmark.Verdict(s) {
					t.Error("the verdict stayed healthy")
				}
			})
		})
	}
}

// A class outside the open classes still fails /healthz, with the one
// catch-all sentence, so a store reason healthmark does not list never leaves
// a held daemon reading healthy.
func TestStoreUnavailableOtherClassFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := running(t)
		s.SetStoreUnavailable("store_other")
		advance(tick)
		code, b := healthz(t, s)
		if code != http.StatusServiceUnavailable || !slices.Equal(b.Reasons, []string{otherSentence}) {
			t.Errorf("/healthz = %d %v, want 503 [%q]", code, b.Reasons, otherSentence)
		}
		if healthmark.Verdict(s) {
			t.Error("the verdict stayed healthy")
		}
	})
}
