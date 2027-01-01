package gates

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

const arrVersion = "4.0.20.3014"

// fakeArr is a Sonarr 4 under base: its detection probes always answer, and
// every other request is counted and answered by answer.
type fakeArr struct {
	answer   answerFunc
	paths    []string
	base     string
	mu       sync.Mutex
	requests atomic.Int32
}

func (f *fakeArr) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Path {
	case f.base + "/api":
		return reply(r, http.StatusOK, arrVersion, `{"current":"v3","deprecated":[]}`), nil
	case f.base + "/api/v3/system/status":
		return reply(r, http.StatusOK, arrVersion, `{"appName":"Sonarr","version":"`+arrVersion+`"}`), nil
	}
	f.requests.Add(1)
	f.mu.Lock()
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	answer := f.answer
	f.mu.Unlock()
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
	}
	if answer == nil {
		return reply(r, http.StatusOK, arrVersion, `[]`), nil
	}
	return answer(r), nil
}

func (f *fakeArr) set(answer answerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

func (f *fakeArr) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.paths)
}

// answerFunc answers a fake arr request the detection probes leave.
type answerFunc func(r *http.Request) *http.Response

func status(code int, version string, header ...string) answerFunc {
	return func(r *http.Request) *http.Response {
		resp := reply(r, code, version, "")
		for i := 0; i+1 < len(header); i += 2 {
			resp.Header.Set(header[i], header[i+1])
		}
		return resp
	}
}

func reply(r *http.Request, code int, version, body string) *http.Response {
	h := http.Header{"Content-Type": {"application/json"}}
	if version != "" {
		h.Set("X-Application-Version", version)
	}
	return &http.Response{
		StatusCode: code, Status: strconv.Itoa(code) + " " + http.StatusText(code), Header: h,
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
	}
}

type fixture struct {
	st *store.Store
	gs *Gates
}

func newFixture(t *testing.T, urls URLs, opts ...func(*Options)) *fixture {
	t.Helper()
	f := &fixture{st: storetest.Open(t)}
	f.build(t, urls, opts...)
	return f
}

// build makes the gates over f's store, as each start of the app does.
func (f *fixture) build(t *testing.T, urls URLs, opts ...func(*Options)) {
	t.Helper()
	o := Options{Store: f.st, URLs: urls, Bases: liveBases, Logger: slog.New(slog.DiscardHandler)}
	for _, opt := range opts {
		opt(&o)
	}
	gs, err := New(&o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	f.gs = gs
}

// records is the stored disable rows of gate.
func (f *fixture) records(t *testing.T, gate string) int {
	t.Helper()
	recs, err := f.gs.disables.Disables(t.Context(), gate)
	if err != nil {
		t.Fatalf("Disables: %v", err)
	}
	return len(recs)
}

var sonarrURLs = URLs{Sonarr: "http://sonarr.test/sonarr"}

// liveBases are the fixed upstreams' own bases, as build.go passes them
// outside a test build.
var liveBases = Bases{
	SeaDex: seadex.DefaultBaseURL, AniList: anilist.DefaultURL,
	AnimapReleases: "https://github.com/" + mapping.DefaultRepo + "/releases/",
	AnimapRecords:  "https://api.github.com/repos/" + mapping.DefaultRepo + "/releases/tags/",
}

func sonarrClient(t *testing.T, g *callgate.Gate, f *fakeArr, key masked.Secret) *sonarr.Client {
	t.Helper()
	c, err := sonarr.New("http://sonarr.test"+f.base, key, sonarr.WithHTTPClient(&http.Client{Transport: g.Wrap(f)}),
		sonarr.WithMaxAttempts(1), sonarr.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("sonarr.New: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func walk(ctx context.Context, b *callgate.Binding, c *sonarr.Client) error {
	return b.Call(ctx, callgate.Background, func(ctx context.Context) error {
		_, err := c.Series(ctx)
		return err
	})
}

func wantNotSent(t *testing.T, err, sentinel error, reason string) {
	t.Helper()
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want %v", err, sentinel)
	}
	if got, _ := arrwalk.Classify(err); got.Code != arrwalk.FailureNotSent || got.Reason != reason {
		t.Errorf("Classify = %+v, want arr_not_sent %s", got, reason)
	}
}

func TestSevenGates(t *testing.T) {
	f := newFixture(t, URLs{})
	for _, name := range []string{Sonarr, Radarr, ProwlarrNyaa, ProwlarrAB, SeaDex, AniList, GitHub} {
		if f.gs.Gate(name) == nil {
			t.Errorf("Gate(%q) = nil", name)
		}
		if s := f.gs.State(name); s.Health != callgate.HealthOK {
			t.Errorf("State(%q) = %+v, want ok", name, s)
		}
	}
	if f.gs.Gate("lidarr") != nil {
		t.Error(`Gate("lidarr") != nil`)
	}
}

// TestARefusedKeyWaitsAndThenGoesOff: also where Sonarr itself has refused it, the key gets
// three tries, and once it is off nothing is sent with it, across a restart too.
func TestARefusedKeyWaitsAndThenGoesOff(t *testing.T) {
	for name, version := range map[string]string{"by Sonarr": arrVersion, "by a proxy before it": ""} {
		t.Run(name, func(t *testing.T) { synctest.Test(t, func(t *testing.T) { refusedToTheEnd(t, version) }) })
	}
}

func refusedToTheEnd(t *testing.T, version string) {
	log, rec := capture.New()
	fixture := newFixture(t, sonarrURLs, func(o *Options) { o.Logger = log })
	fake := &fakeArr{base: "/sonarr", answer: status(http.StatusUnauthorized, version)}
	key := masked.NewSecret("test-key")
	g := fixture.gs.Gate(Sonarr)
	c := sonarrClient(t, g, fake, key)
	b := g.Bind(t.Context(), key)
	for i, wait := range []time.Duration{5 * time.Minute, 30 * time.Minute} {
		start := time.Now()
		_ = walk(t.Context(), b, c)
		s := fixture.gs.State(Sonarr)
		if s.Code != callgate.StateCredentialWait || !s.Until.Equal(start.Add(wait)) {
			t.Fatalf("401 #%d: State = %+v, want credential_wait until %v", i+1, s, start.Add(wait))
		}
		before := fake.requests.Load()
		wantNotSent(t, walk(t.Context(), b, c), callgate.ErrCredentialWait, "upstream_credential_wait")
		if n := fake.requests.Load(); n != before {
			t.Errorf("401 #%d: a call inside the wait sent %d requests", i+1, n-before)
		}
		time.Sleep(wait)
	}
	_ = walk(t.Context(), b, c)
	if s := fixture.gs.State(Sonarr); s.Code != callgate.StateCredentialDisabled {
		t.Fatalf("third 401: State = %+v, want credential_disabled", s)
	}
	if n := rec.CountLevel(slog.LevelError, "callgate.credential.disabled"); n != 1 {
		t.Errorf("%d lines say that the key went off, want one: %v", n, rec.Messages())
	}
	fake.requests.Store(0)
	wantNotSent(t, walk(t.Context(), b, c), callgate.ErrCredentialDisabled, "upstream_credential_disabled")
	if n := fixture.records(t, Sonarr); n != 1 {
		t.Errorf("stored disables = %d, want 1", n)
	}
	if at, err := fixture.gs.DisabledAt(t.Context(), Sonarr, key); err != nil || !at.Equal(time.Now()) {
		t.Errorf("DisabledAt = %v, %v, want the stored record's time, now", at, err)
	}
	if at, err := fixture.gs.DisabledAt(t.Context(), Sonarr, masked.NewSecret("test-key-2")); err != nil || !at.IsZero() {
		t.Errorf("DisabledAt of a key never turned off = %v, %v, want zero", at, err)
	}
	if at, err := fixture.gs.DisabledAt(t.Context(), Radarr, key); err != nil || !at.IsZero() {
		t.Errorf("DisabledAt on another gate = %v, %v, want zero: a record is its gate's", at, err)
	}

	fixture.build(t, sonarrURLs)
	g = fixture.gs.Gate(Sonarr)
	b = g.Bind(t.Context(), key)
	if s := fixture.gs.State(Sonarr); s.Code != callgate.StateCredentialDisabled {
		t.Fatalf("State after a restart, before any call = %+v, want credential_disabled", s)
	}
	c = sonarrClient(t, g, fake, key)
	wantNotSent(t, walk(t.Context(), b, c), callgate.ErrCredentialDisabled, "upstream_credential_disabled")
	if n := fake.requests.Load(); n != 0 {
		t.Errorf("%d requests with the key that is off, want 0", n)
	}

	fake.set(nil)
	if cleared, err := g.Probe(t.Context(), key, func(ctx context.Context) error { _, err := c.Series(ctx); return err }); err != nil || !cleared || fixture.gs.State(Sonarr).Health != callgate.HealthOK || fixture.records(t, Sonarr) != 0 {
		t.Fatalf("a test that passes: cleared %t, %v, State %+v; want the key on again and no record", cleared, err, fixture.gs.State(Sonarr))
	}

	fake.requests.Store(0)
	fresh := masked.NewSecret("test-key-2")
	nb := g.Bind(t.Context(), fresh)
	if err := g.Forget(t.Context(), key); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	fake.set(nil)
	if err := walk(t.Context(), nb, sonarrClient(t, g, fake, fresh)); err != nil {
		t.Fatalf("walk with the new key: %v", err)
	}
	if n := fake.requests.Load(); n != 1 {
		t.Errorf("requests with the new key = %d, want 1", n)
	}
	if s := fixture.gs.State(Sonarr); s.Health != callgate.HealthOK {
		t.Errorf("State with the new key = %+v, want ok", s)
	}
	if n := fixture.records(t, Sonarr); n != 0 {
		t.Errorf("stored disables after the replace = %d, want 0", n)
	}
}

// TestProwlarrKeyLaddersOnItsScope: a refusal of the Prowlarr key, a 401 or
// a Torznab code 100 to 199, makes the key wait on that scope's gate only.
func TestProwlarrKeyLaddersOnItsScope(t *testing.T) {
	fixture := newFixture(t, URLs{NyaaTorznab: "http://prowlarr:9696/1/api", ABTorznab: "http://prowlarr:9696/2/api"})
	key := masked.NewSecret("test-key")
	refusal := &httpclient.StatusError{Code: http.StatusUnauthorized}
	err := fixture.gs.Gate(ProwlarrNyaa).Bind(t.Context(), key).Call(t.Context(), callgate.Background,
		func(context.Context) error { return refusal })
	if !errors.Is(err, refusal) {
		t.Fatalf("Call = %v, want the 401", err)
	}
	if s := fixture.gs.State(ProwlarrNyaa); s.Code != callgate.StateCredentialWait {
		t.Errorf("prowlarr_nyaa State = %+v, want credential_wait", s)
	}
	if s := fixture.gs.State(ProwlarrAB); s.Health != callgate.HealthOK {
		t.Errorf("prowlarr_ab State = %+v, want ok: the other scope's gate is untouched", s)
	}
}

func TestKeyUntouchedBy403And502(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusBadGateway} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			fixture := newFixture(t, sonarrURLs)
			fake := &fakeArr{base: "/sonarr", answer: status(code, "")}
			key := masked.NewSecret("test-key")
			g := fixture.gs.Gate(Sonarr)
			_ = walk(t.Context(), g.Bind(t.Context(), key), sonarrClient(t, g, fake, key))
			if s := fixture.gs.State(Sonarr); s.Code == callgate.StateCredentialWait || s.Code == callgate.StateCredentialDisabled {
				t.Errorf("State after a %d = %+v, want the key untouched", code, s)
			}
			if n := fixture.records(t, Sonarr); n != 0 {
				t.Errorf("stored disables = %d, want 0", n)
			}
		})
	}
}

func TestHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var states []callgate.State
		fixture := newFixture(t, sonarrURLs, func(o *Options) {
			o.OnState = func(gate string, s callgate.State) {
				if gate == Sonarr {
					mu.Lock()
					states = append(states, s)
					mu.Unlock()
				}
			}
		})
		fake := &fakeArr{base: "/sonarr", answer: status(http.StatusTooManyRequests, arrVersion, "Retry-After", "120")}
		key := masked.NewSecret("test-key")
		g := fixture.gs.Gate(Sonarr)
		c := sonarrClient(t, g, fake, key)
		b := g.Bind(t.Context(), key)
		start := time.Now()
		_ = walk(t.Context(), b, c)
		until := start.Add(120 * time.Second)
		before := fake.requests.Load()
		err := walk(t.Context(), b, c)
		wantNotSent(t, err, callgate.ErrHeld, "upstream_held")
		if got, _ := arrwalk.Classify(err); !got.Until.Equal(until) {
			t.Errorf("until = %v, want %v", got.Until, until)
		}
		if n := fake.requests.Load(); n != before {
			t.Errorf("a held call sent %d requests", n-before)
		}
		if s := fixture.gs.State(Sonarr); s.Code != callgate.StateSlowed || !s.Until.Equal(until) {
			t.Errorf("State = %+v, want the whole gate held until %v", s, until)
		}
		mu.Lock()
		states = nil
		mu.Unlock()
		time.Sleep(120 * time.Second)
		synctest.Wait()
		mu.Lock()
		defer mu.Unlock()
		if len(states) == 0 || states[len(states)-1].Health != callgate.HealthOK {
			t.Errorf("states published as the hold ended = %+v, want one reading ok", states)
		}
	})
}

func TestDestinations(t *testing.T) {
	fixture := newFixture(t, URLs{Sonarr: "http://sonarr.test/sonarr", NyaaTorznab: "http://prowlarr:9696/1/api"})
	fake := &fakeArr{base: "/sonarr"}
	fake.set(func(r *http.Request) *http.Response {
		if r.URL.Path == "/sonarr/away" {
			resp := reply(r, http.StatusFound, "", "")
			resp.Header.Set("Location", "/other/x")
			return resp
		}
		return reply(r, http.StatusOK, "", "")
	})
	get := func(name, url string) error {
		g := fixture.gs.Gate(name)
		hc := &http.Client{Transport: g.Wrap(fake)}
		return g.Bind(t.Context(), masked.NewSecret("k")).Call(t.Context(), callgate.Person, func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
			if err != nil {
				return err
			}
			resp, err := hc.Do(req)
			if err != nil {
				return err
			}
			return resp.Body.Close()
		})
	}
	for _, tc := range []struct {
		gate, url string
		admit     bool
	}{
		{Sonarr, "http://sonarr.test/sonarr/ping", true},
		{Sonarr, "http://sonarr.test/sonarr/api/v3/series", true},
		{Sonarr, "http://sonarr.test/sonarrx/ping", false},
		{Sonarr, "http://sonarr.test/other/x", false},
		{Sonarr, "http://elsewhere.test/sonarr/ping", false},
		{ProwlarrNyaa, "http://prowlarr:9696/1/api?t=search", true},
		{ProwlarrNyaa, "http://prowlarr:9696/2/api", false},
		{ProwlarrAB, "http://prowlarr:9696/1/api", false},
		{SeaDex, "https://seadex.moe/api/collections/entries/records", true},
		{SeaDex, "https://seadex.moe/other", false},
		{AniList, "https://graphql.anilist.co/", true},
		{GitHub, "https://github.com/cplieger/animap/releases/latest", true},
		{GitHub, "https://release-assets.githubusercontent.com/x", true},
		{GitHub, "https://objects.githubusercontent.com/x", true},
		{GitHub, "https://github.com/cplieger/other/releases/latest", false},
		{GitHub, "https://api.github.com/repos/cplieger/animap/releases/tags/v2026.10.17", true},
		{GitHub, "https://api.github.com/repos/cplieger/other/releases/tags/v2026.10.17", false},
		{GitHub, "https://api.github.com/user", false},
	} {
		err := get(tc.gate, tc.url)
		if tc.admit && err != nil {
			t.Errorf("%s %s: %v, want admitted", tc.gate, tc.url, err)
		}
		if !tc.admit && !errors.Is(err, callgate.ErrDestinationRefused) {
			t.Errorf("%s %s: %v, want destination_refused", tc.gate, tc.url, err)
		}
	}
	before := fake.seen()
	if err := get(Sonarr, "http://sonarr.test/sonarr/away"); !errors.Is(err, callgate.ErrDestinationRefused) {
		t.Errorf("redirect to /other/: %v, want destination_refused", err)
	}
	if got := fake.seen()[len(before):]; !slices.Equal(got, []string{"GET /sonarr/away"}) {
		t.Errorf("requests for the redirect = %v, want only the first hop", got)
	}
}

// TestASavedAddressReachesItsServer: the gate compares the address of each call with the
// saved one byte by byte, so a save keeps it in the form the calls go out in.
func TestASavedAddressReachesItsServer(t *testing.T) {
	for _, address := range []string{
		"http://sönarr", "http://sonarr:08989", "http://sonarr:", "http://sonarr.:8989", "http://[2001:DB8::10]:8989",
		"HTTP://Sonarr:80/", "http://nas/tv shows/sonarr", "http://nas/fernsehen für mich", "http://nas/a|b", "http://nas/a//sonarr/",
	} {
		t.Run(strings.ReplaceAll(address, "/", " "), func(t *testing.T) {
			var typed settings.Address
			if err := typed.UnmarshalText([]byte(address)); err != nil {
				t.Fatal(err)
			}
			saved := string(typed)
			f := newFixture(t, URLs{Sonarr: saved})
			g := f.gs.Gate(Sonarr)
			arr := &fakeArr{}
			arr.set(status(http.StatusOK, "4.0.0.0"))
			key := masked.NewSecret("sentinel-key")
			c, err := sonarr.New(saved, key, sonarr.WithMaxAttempts(1), sonarr.WithHTTPClient(&http.Client{Transport: g.Wrap(arr)}))
			if err != nil {
				t.Fatal(err)
			}
			_ = walk(t.Context(), g.Bind(t.Context(), key), c)
			if len(arr.seen()) == 0 {
				t.Errorf("nothing was sent to %s, saved as %s", address, saved)
			}
		})
	}
}

// TestRefusedURLKeepsStartRunning: a URL that is refused fails no start, and the log names it.
func TestRefusedURLKeepsStartRunning(t *testing.T) {
	log, rec := capture.New()
	refused, sound := URLs{Sonarr: "http://user:secret@sonarr.test/", Radarr: "http://radarr.test/"}, URLs{Radarr: "http://radarr.test/"}
	newFixture(t, refused, func(o *Options) { o.Logger = log })
	if n := rec.CountLevel(slog.LevelError, "connection.address.refused"); n != 1 || rec.Contains("secret") {
		t.Errorf("the log = %v, want one line that tells of it and not what was typed", rec.Messages())
	}
	newFixture(t, sound, func(o *Options) { o.Logger, o.Bases = log, Bases{} })
	if n := rec.Count("connection.address.refused"); n != 1 {
		t.Errorf("%d lines once every address somebody enters is sound, want the one of before", n)
	}
}

// refusals counts what the check of a section refuses.
type refusals int

func (n *refusals) Refuse(string, errcode.Code, ...string)       { *n++ }
func (n *refusals) RefuseRange(string, errcode.Range, ...string) { *n++ }

// TestTheGateTakesWhatASaveTakes: each address that a save takes is one that the gate sends to.
// Where the two rules differ, a connection is saved without a word and nothing ever goes there.
func TestTheGateTakesWhatASaveTakes(t *testing.T) {
	var typed []string
	for _, scheme := range []string{"http://", "HTTPS://", "ftp://", "//", ""} {
		for _, user := range []string{"", "@", "user@", "user:secret@"} {
			for _, host := range []string{"", "nas", "sönarr", "NAS.", "10.0.0.1", "[2001:DB8::10]", "[fe80::1%25eth0]", "a b", "*"} {
				for _, port := range []string{"", ":", ":8989", ":08989", ":0", ":99999"} {
					typed = append(typed, scheme+user+host+port)
				}
			}
		}
	}
	for _, path := range []string{
		"", "/", "//", "/a/../b", "/..", "/./a", "/.", "/%2e%2e/a", "/.%2E", "/%252e%252e/", "/a%2f..%2fb", "/...", "/a..b",
		"/a;b/.;c", "/tv shows", "/ü", "/a@b", `/a\b`, "/%", "/%zz", "/1/api",
	} {
		for _, rest := range []string{"", "?", "?t=caps", "?x=/../y", "#", "#a", "?a#b"} {
			typed = append(typed, "http://nas"+path+rest)
		}
	}
	gs, ss, taken := newFixture(t, URLs{}).gs, settings.New(sealed.NewEphemeral()), 0
	for _, text := range typed {
		var arr settings.ArrConnection
		var ix settings.Indexer
		if err := errors.Join(arr.URL.UnmarshalText([]byte(text)), ix.NyaaTorznabURL.UnmarshalText([]byte(text))); err != nil {
			t.Fatal(err)
		}
		var u URLs
		var no refusals
		if ss.Sonarr.Check(&no, arr); no == 0 {
			u.Sonarr = string(arr.URL)
			taken++
		}
		no = 0
		if ss.Indexer.Check(&no, ix); no == 0 {
			u.NyaaTorznab = string(ix.NyaaTorznabURL)
			taken++
		}
		if _, refused := gs.configs(&u); len(refused) > 0 {
			t.Errorf("%q is saved as %+v, and the gate of %v refuses it", text, u, refused)
		}
	}
	if taken < 100 {
		t.Errorf("a save takes %d of %d addresses, so this test shows little", taken, len(typed))
	}
}

func TestReconfigureKeepsTheHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newFixture(t, sonarrURLs)
		fake := &fakeArr{base: "/sonarr", answer: status(http.StatusTooManyRequests, arrVersion, "Retry-After", "60")}
		key := masked.NewSecret("test-key")
		g := fixture.gs.Gate(Sonarr)
		_ = walk(t.Context(), g.Bind(t.Context(), key), sonarrClient(t, g, fake, key))
		if err := fixture.gs.Reconfigure(URLs{Sonarr: "http://sonarr.test/arr2"}); err != nil {
			t.Fatalf("Reconfigure: %v", err)
		}
		if s := fixture.gs.State(Sonarr); s.Code != callgate.StateSlowed {
			t.Fatalf("State after Reconfigure = %+v, want the hold kept", s)
		}
		time.Sleep(time.Minute)
		moved := &fakeArr{base: "/arr2"}
		if err := walk(t.Context(), g.Bind(t.Context(), key), sonarrClient(t, g, moved, key)); err != nil {
			t.Errorf("walk at the new path: %v", err)
		}
	})
}

func TestWrites(t *testing.T) {
	fixture := newFixture(t, sonarrURLs)
	fake := &fakeArr{base: "/sonarr"}
	g := fixture.gs.Gate(Sonarr)
	hc := &http.Client{Transport: g.Wrap(fake)}
	send := func(ctx context.Context, method, url string) error {
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader("{}"))
		if err != nil {
			return err
		}
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	b := g.Bind(t.Context(), masked.NewSecret("k"))
	for _, tc := range []struct {
		method, path string
		refused      bool
	}{
		{http.MethodPut, "/sonarr/api/v3/series/1", true},
		{http.MethodDelete, "/sonarr/api/v3/queue/1", true},
		{http.MethodPost, "/sonarr/api/v3/command", false},
		{http.MethodPost, "/sonarr/api/v5/command", false},
		{http.MethodPost, "/sonarr/api/v3/release", false},
		{http.MethodPost, "/sonarr/api/v5/release", false},
	} {
		before := fake.requests.Load()
		res := b.Act(t.Context(), callgate.Person, func(ctx context.Context) error {
			return send(ctx, tc.method, "http://sonarr.test"+tc.path)
		})
		sent := fake.requests.Load() - before
		if tc.refused {
			if !errors.Is(res.Err, callgate.ErrWriteUnclassified) || sent != 0 {
				t.Errorf("%s %s: err %v, %d sent; want write_unclassified, none sent", tc.method, tc.path, res.Err, sent)
			}
			continue
		}
		if res.Err != nil || sent != 1 || res.Outcome != callgate.OutcomeOK {
			t.Errorf("%s %s: %+v, %d sent; want ok, one sent", tc.method, tc.path, res, sent)
		}
	}

	anilist := fixture.gs.Gate(AniList)
	aniFake := &fakeArr{}
	ahc := &http.Client{Transport: anilist.Wrap(aniFake)}
	err := anilist.Bind(t.Context(), masked.Secret{}).Call(t.Context(), callgate.Background, func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://graphql.anilist.co/", strings.NewReader(`{"query":"{}"}`))
		if err != nil {
			return err
		}
		resp, err := ahc.Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	})
	if err != nil || aniFake.requests.Load() != 1 {
		t.Errorf("AniList's GraphQL POST: %v, %d sent; want it sent", err, aniFake.requests.Load())
	}
}

func TestPacing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newFixture(t, URLs{}, func(o *Options) { o.SeaDexSpacing, o.AniListSpacing = 2*time.Second, 3*time.Second })
		starts := func(name string, c callgate.Class, n int) []time.Duration {
			b := fixture.gs.Gate(name).Bind(t.Context(), masked.Secret{})
			t0 := time.Now()
			var at []time.Duration
			for range n {
				if err := b.Call(t.Context(), c, func(context.Context) error {
					at = append(at, time.Since(t0))
					return nil
				}); err != nil {
					t.Fatalf("%s call: %v", name, err)
				}
			}
			return at
		}
		if got := starts(SeaDex, callgate.Background, 3); !slices.Equal(got, []time.Duration{0, 2 * time.Second, 4 * time.Second}) {
			t.Errorf("SeaDex page starts = %v, want 2 s apart", got)
		}
		if got := starts(AniList, callgate.Background, 3); !slices.Equal(got, []time.Duration{0, 3 * time.Second, 6 * time.Second}) {
			t.Errorf("AniList starts = %v, want 3 s apart", got)
		}
		if got := starts(AniList, callgate.Person, 3); !slices.Equal(got, []time.Duration{0, 0, 0}) {
			t.Errorf("AniList Person starts = %v, want none spaced", got)
		}
	})
}

func TestAniListBudget(t *testing.T) {
	reset := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	fixture := newFixture(t, URLs{}, func(o *Options) {
		o.AniListBudget = func() []callgate.Pool { return []callgate.Pool{{Remaining: 12, Limit: 90, Reset: reset}} }
	})
	s := fixture.gs.State(AniList)
	if len(s.Pools) != 1 || !s.Pools[0].Reported || s.Pools[0].Remaining != 12 || s.Pools[0].Limit != 90 || !s.Pools[0].Reset.Equal(reset) {
		t.Errorf("AniList pools = %+v, want remaining 12 of 90, reset %v", s.Pools, reset)
	}
	if s := fixture.gs.State(SeaDex); len(s.Pools) != 0 {
		t.Errorf("SeaDex pools = %+v, want none", s.Pools)
	}
}

func TestDisableStore(t *testing.T) {
	f := newFixture(t, URLs{})
	ds := f.gs.disables
	ctx := t.Context()
	key := masked.NewSecret("test-key")
	fp, err := ds.Hash(ctx, key)
	if err != nil || len(fp) != 64 || strings.Contains(fp, key.Reveal()) {
		t.Fatalf("Hash = %q, %v; want a 64-hex SHA-256 naming no key", fp, err)
	}
	for _, cred := range []struct {
		key  masked.Secret
		want bool
	}{{key, true}, {masked.NewSecret("other"), false}} {
		if ok, err := ds.Verify(ctx, fp, cred.key); err != nil || ok != cred.want {
			t.Errorf("Verify = %v, %v; want %v", ok, err, cred.want)
		}
	}
	at := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	for _, g := range []string{Sonarr, ProwlarrNyaa} {
		if err := ds.PutDisable(ctx, g, callgate.Record{At: at, Fingerprint: fp, Reason: callgate.DisableRepeated, Status: 401}); err != nil {
			t.Fatalf("PutDisable(%s): %v", g, err)
		}
	}
	got, err := ds.Disables(ctx, Sonarr)
	if err != nil || len(got) != 1 || got[0].Fingerprint != fp || got[0].Reason != callgate.DisableRepeated || got[0].Status != 401 || !got[0].At.Equal(at) {
		t.Fatalf("Disables(sonarr) = %+v, %v", got, err)
	}
	if err := ds.DeleteDisable(ctx, Sonarr, fp); err != nil {
		t.Fatalf("DeleteDisable: %v", err)
	}
	if n := f.records(t, Sonarr); n != 0 {
		t.Errorf("sonarr records after the delete = %d, want 0", n)
	}
	if n := f.records(t, ProwlarrNyaa); n != 1 {
		t.Errorf("prowlarr_nyaa records = %d, want 1: a delete reaches its own gate only", n)
	}
}

// TestAStoredDisableIsTold: a gate tells its state before the record is on the
// disk, and an open page reads there since when the key is off.
func TestAStoredDisableIsTold(t *testing.T) {
	var heard []string
	st := storetest.Open(t, func(o *store.Options) { o.OnSaved = func(topic string, _ []string) { heard = append(heard, topic) } })
	ds := &disableStore{st: st}
	if err := ds.PutDisable(t.Context(), Sonarr, callgate.Record{At: time.Now(), Fingerprint: "f", Reason: callgate.DisableRepeated, Status: 401}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(heard, []string{store.TopicHealth}) {
		t.Errorf("open pages heard of %v, want the health", heard)
	}
}
