package arrwalk

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
)

// probeGate is an arr gate over GateAnswer whose one destination is base's
// subtree, as internal/gates builds it from a saved URL.
func probeGate(t *testing.T, base string) *callgate.Gate {
	t.Helper()
	dests, refused := callgate.ParseDestinations([]string{base + "/"})
	if refused != nil {
		t.Fatalf("ParseDestinations(%s) refused %v", base, refused)
	}
	g, err := callgate.New(callgate.Config{
		Service: "sonarr", Classify: GateAnswer, Disables: &memDisables{}, Destinations: dests,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("callgate.New: %v", err)
	}
	return g
}

func checkKey() masked.Secret { return masked.NewSecret("test-key") }

// testBudget is the budget of a check no test runs to its end.
const testBudget = time.Minute

// checkSonarrAt runs CheckSonarr at base through its own probe gate.
func checkSonarrAt(t *testing.T, base string, hc *http.Client) (Connection, *callgate.Gate) {
	t.Helper()
	g := probeGate(t, base)
	c, err := CheckSonarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(hc.Transport)}, testBudget)
	if err != nil {
		t.Fatalf("CheckSonarr: %v", err)
	}
	return c, g
}

func plainClient() *http.Client {
	return &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
}

// sonarrClientAt is a walk's Sonarr client at base, sending through g.
func sonarrClientAt(t *testing.T, base string, g *callgate.Gate) *sonarr.Client {
	t.Helper()
	c, err := sonarr.New(base, checkKey(), sonarr.WithMaxAttempts(1), sonarr.WithHTTPClient(&http.Client{Transport: g.Wrap(plainClient().Transport)}))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	return c
}

const checkedSeries = `[{"id":1,"title":"A","tvdbId":1},{"id":2,"title":"B","tvdbId":2}]`

func TestCheckSonarrPasses(t *testing.T) {
	fake := sonarr4Fake(map[string]arrAnswer{"GET /api/v3/series": ok200(checkedSeries)})
	c, _ := checkSonarrAt(t, serve(t, fake), plainClient())
	if c.Failure != nil || c.ListFailure != nil || c.Version != sonarr4Version || c.API != arrapi.APIv3 || c.Items != 2 {
		t.Errorf("check = %+v, want version %s, API v3 and 2 series", c, sonarr4Version)
	}
}

func TestCheckRadarrPasses(t *testing.T) {
	fake := radarrFake(map[string]arrAnswer{"GET /api/v3/movie": ok200(`[{"id":1,"title":"A","tmdbId":1}]`)})
	base := serve(t, fake)
	g := probeGate(t, base)
	c, err := CheckRadarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, testBudget)
	if err != nil || c.Failure != nil || c.ListFailure != nil || c.Version != radarrVersion || c.Items != 1 {
		t.Errorf("check = %+v, %v; want version %s and 1 movie", c, err, radarrVersion)
	}
}

// heldAt is fake, except that a request for path waits until its client
// gives up.
func heldAt(fake http.Handler, path string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == path {
			<-r.Context().Done()
			return
		}
		fake.ServeHTTP(w, r)
	})
}

// TestCheckBudgetCutsTheList: a list still running when the budget ends
// fails as arr_timeout naming the budget, and the passed detection stays.
func TestCheckBudgetCutsTheList(t *testing.T) {
	base := serve(t, heldAt(sonarr4Fake(nil), "/api/v3/series"))
	g := probeGate(t, base)
	c, err := CheckSonarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, 300*time.Millisecond)
	if err != nil || c.Failure != nil || c.Version != sonarr4Version {
		t.Fatalf("check = %+v, %v; want the detection passed", c, err)
	}
	if c.ListFailure == nil || c.ListFailure.Code != FailureTimeout || c.ListFailure.DeadlineMS != 300 || c.Items != 0 {
		t.Errorf("list failure = %+v, items %d; want arr_timeout after 300 ms and no count", c.ListFailure, c.Items)
	}
}

// TestCheckBudgetCutsTheDetection: a detection still running when the
// budget ends fails as arr_timeout naming the budget, and no list runs.
func TestCheckBudgetCutsTheDetection(t *testing.T) {
	fake := sonarr4Fake(nil)
	base := serve(t, heldAt(fake, "/api"))
	g := probeGate(t, base)
	start := time.Now()
	c, err := CheckSonarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, 300*time.Millisecond)
	if err != nil || c.Failure == nil || c.Failure.Code != FailureTimeout || c.Failure.DeadlineMS != 300 {
		t.Fatalf("check = %+v (failure %+v), %v; want arr_timeout after 300 ms", c, c.Failure, err)
	}
	if took := time.Since(start); took > 300*time.Millisecond+ClearReserve {
		t.Errorf("the check took %s, want at most its budget plus ClearReserve", took)
	}
	if fake.count("GET /api/v3/series") != 0 {
		t.Error("the list ran after a cut detection")
	}
}

// TestCheckUnderAnEarlierDeadline: a caller's own deadline, sooner than the
// budget, does not shorten the budget.
func TestCheckUnderAnEarlierDeadline(t *testing.T) {
	base := serve(t, sonarr4Fake(map[string]arrAnswer{"GET /api/v3/series": ok200(checkedSeries)}))
	g := probeGate(t, base)
	ctx, cancel := context.WithTimeout(t.Context(), ClearReserve)
	defer cancel()
	c, err := CheckSonarr(ctx, g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, testBudget)
	if err != nil || c.Failure != nil || c.Items != 2 {
		t.Errorf("check = %+v (failure %+v), %v; want a pass with 2 series", c, c.Failure, err)
	}
}

func TestCheckListFailureKeepsTheDetection(t *testing.T) {
	fake := sonarr4Fake(map[string]arrAnswer{"GET /api/v3/series": {status: http.StatusInternalServerError, body: `{"message":"boom"}`}})
	c, _ := checkSonarrAt(t, serve(t, fake), plainClient())
	if c.Failure != nil || c.Version != sonarr4Version || c.ListFailure == nil || c.ListFailure.Code != FailureStatus || c.ListFailure.Status != 500 {
		t.Errorf("check = %+v (list %+v), want the version kept and the list's arr_status 500", c, c.ListFailure)
	}
}

func TestCheckFailedDetection(t *testing.T) {
	status := func(code int) map[string]arrAnswer {
		return map[string]arrAnswer{"GET /api": {status: code, body: `{"message":"no"}`}}
	}
	cases := []struct {
		fake       *arrFake
		name       string
		wantCode   FailureCode
		wantReason arrapi.CheckReason
		wantStatus int
	}{
		{name: "401 names the key", fake: sonarr4Fake(status(http.StatusUnauthorized)), wantCode: FailureUnauthorized, wantReason: arrapi.CheckKey, wantStatus: 401},
		{name: "403 names the key", fake: sonarr4Fake(status(http.StatusForbidden)), wantCode: FailureUnauthorized, wantReason: arrapi.CheckKey, wantStatus: 403},
		{name: "404 names the base path", fake: &arrFake{version: sonarr4Version}, wantCode: FailureStatus, wantReason: arrapi.CheckBasePath, wantStatus: 404},
		{name: "an old Sonarr is unsupported", fake: &arrFake{version: "3.0.10.1567", routes: map[string]arrAnswer{
			"GET /api":                  ok200(`{"current":"v3","deprecated":[]}`),
			"GET /api/v3/system/status": ok200(`{"appName":"Sonarr","version":"3.0.10.1567"}`),
		}}, wantCode: FailureUnsupported, wantReason: arrapi.CheckUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := checkSonarrAt(t, serve(t, tc.fake), plainClient())
			if c.Failure == nil || c.Failure.Code != tc.wantCode || c.Failure.Status != tc.wantStatus || c.Reason != tc.wantReason {
				t.Fatalf("check = %+v (failure %+v), want %s status %d reason %d", c, c.Failure, tc.wantCode, tc.wantStatus, tc.wantReason)
			}
			if c.Version != "" || c.Items != 0 || c.ListFailure != nil || tc.fake.count("GET /api/v3/series") != 0 {
				t.Errorf("check = %+v after a failed detection; want no version and the list not run", c)
			}
		})
	}
}

func TestCheckUnreachableNamesTheURL(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(sonarr4Fake(nil))
	t.Cleanup(tlsSrv.Close)
	cases := []struct {
		name, base, cause string
	}{
		{name: "a refused dial", base: closedURL(t), cause: "refused"},
		{name: "an unknown host", base: "http://sonarr.invalid", cause: "dns"},
		{name: "a certificate the client does not trust", base: tlsSrv.URL, cause: "tls"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := checkSonarrAt(t, tc.base, plainClient())
			if c.Failure == nil || c.Failure.Code != FailureUnreachable || c.Failure.Cause != tc.cause || c.Reason != arrapi.CheckURL {
				t.Errorf("check = %+v (failure %+v), want arr_unreachable %s naming the URL", c, c.Failure, tc.cause)
			}
		})
	}
}

// TestClassifyReachesUnderTheCheckError pins that the classifier reads the
// failure a connection check's *arrapi.CheckError wraps.
func TestClassifyReachesUnderTheCheckError(t *testing.T) {
	inner := &arrapi.StatusError{Code: http.StatusUnauthorized, Attributed: true}
	err := error(&arrapi.CheckError{Err: inner, Reason: arrapi.CheckKey})
	if f, ok := Classify(err); !ok || f.Code != FailureUnauthorized || f.Status != 401 {
		t.Errorf("Classify(CheckError{401}) = %+v, %t; want arr_unauthorized 401", f, ok)
	}
	if se, ok := errors.AsType[*arrapi.StatusError](err); !ok || se != inner {
		t.Errorf("errors.As through the CheckError = %v, %t; want the wrapped StatusError", se, ok)
	}
	if !errors.Is(err, inner) {
		t.Error("errors.Is through the CheckError is false")
	}
}

// disabledKeyGate is a probe gate over fake whose key a walk's attributed
// 401 has turned off.
func disabledKeyGate(t *testing.T, base string) *callgate.Gate {
	t.Helper()
	g := probeGate(t, base)
	b := g.Bind(t.Context(), checkKey())
	walk := sonarrClientAt(t, base, g)
	err := b.Call(t.Context(), callgate.Background, func(ctx context.Context) error {
		_, err := walk.Series(ctx)
		return err
	})
	if f, _ := Classify(err); f.Code != FailureUnauthorized {
		t.Fatalf("the walk's list = %v, want an attributed 401", err)
	}
	if s := g.State(); s.Code != callgate.StateCredentialDisabled {
		t.Fatalf("gate state after the attributed 401 = %+v, want credential_disabled", s)
	}
	return g
}

func TestPassingCheckTurnsTheKeyBackOn(t *testing.T) {
	fake := sonarr4Fake(map[string]arrAnswer{"GET /api/v3/series": {status: http.StatusUnauthorized, body: `{"message":"Unauthorized"}`}})
	base := serve(t, fake)
	g := disabledKeyGate(t, base)
	fake.mu.Lock()
	fake.routes["GET /api/v3/series"] = ok200(checkedSeries)
	fake.mu.Unlock()

	c, err := CheckSonarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, testBudget)
	if err != nil || c.Failure != nil || c.Items != 2 {
		t.Fatalf("check of the turned-off key = %+v, %v; want a pass with 2 series", c, err)
	}
	if s := g.State(); s.Code != "" {
		t.Errorf("gate state after the passing check = %+v, want the key accepted", s)
	}
	before := fake.count("GET /api/v3/series")
	walk := sonarrClientAt(t, base, g)
	err = g.Bind(t.Context(), checkKey()).Call(t.Context(), callgate.Background, func(ctx context.Context) error {
		_, err := walk.Series(ctx)
		return err
	})
	if err != nil || fake.count("GET /api/v3/series") != before+1 {
		t.Errorf("the next walk's list = %v with %d requests at the fake, want it sent", err, fake.count("GET /api/v3/series")-before)
	}
}

// TestRefusedListKeepsTheKeyOff: a detection that passes while the list
// still has the key refused is no pass, so a turned-off key stays off.
func TestRefusedListKeepsTheKeyOff(t *testing.T) {
	fake := sonarr4Fake(map[string]arrAnswer{"GET /api/v3/series": {status: http.StatusUnauthorized, body: `{"message":"Unauthorized"}`}})
	base := serve(t, fake)
	g := disabledKeyGate(t, base)
	c, err := CheckSonarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, testBudget)
	if err != nil || c.Failure != nil || c.Version != sonarr4Version || c.ListFailure == nil || c.ListFailure.Code != FailureUnauthorized {
		t.Fatalf("check = %+v (list %+v), %v; want the detection passed and the list's arr_unauthorized", c, c.ListFailure, err)
	}
	if s := g.State(); s.Code != callgate.StateCredentialDisabled {
		t.Errorf("gate state after the refused list = %+v, want the key still credential_disabled", s)
	}
}

func TestFailingChecksCountNothingOnTheKey(t *testing.T) {
	fake := sonarr4Fake(map[string]arrAnswer{"GET /api": {status: http.StatusUnauthorized, body: `{"message":"Unauthorized"}`}})
	base := serve(t, fake)
	g := probeGate(t, base)
	g.Bind(t.Context(), checkKey()) // State names only a bound key's trouble
	for range 3 {
		c, err := CheckSonarr(t.Context(), g, base, checkKey(), &http.Client{Transport: g.Wrap(plainClient().Transport)}, testBudget)
		if err != nil || c.Failure == nil || c.Failure.Code != FailureUnauthorized {
			t.Fatalf("check = %+v, %v; want the key refused", c, err)
		}
	}
	if s := g.State(); s.Code != "" {
		t.Errorf("gate state after three refused checks = %+v, want the key untouched", s)
	}
}

func TestCheckEndsWithItsContext(t *testing.T) {
	fake := sonarr4Fake(nil)
	base := serve(t, fake)
	g := probeGate(t, base)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckSonarr(ctx, g, base, checkKey(), plainClient(), testBudget); !errors.Is(err, context.Canceled) {
		t.Errorf("CheckSonarr on an ended context = %v, want context.Canceled", err)
	}
}
