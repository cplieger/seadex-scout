package indexer

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// waitForReal gives a test the wait before a search is sent again.
func waitForReal(t *testing.T) {
	was := againWait
	againWait = httpclient.SleepCtx
	t.Cleanup(func() { againWait = was })
}

// answer is h's response to r, without a server.
func answer(r *http.Request, h http.HandlerFunc) *http.Response {
	w := httptest.NewRecorder()
	h(w, r)
	resp := w.Result()
	resp.Request = r
	return resp
}

func stalled(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// TestAFailedSearchIsSentAgain: Sonarr counts every failed search towards turning the
// indexer off, so one that can pass by itself is sent up to three times, each time a call
// of its own at the scope's gate. A pause Prowlarr asks for is kept, and waited out when
// it is short.
func TestAFailedSearchIsSentAgain(t *testing.T) {
	waitForReal(t)
	status := func(code int, retryAfter string) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			return answer(r, func(w http.ResponseWriter, _ *http.Request) {
				if retryAfter != "" {
					w.Header().Set("Retry-After", retryAfter)
				}
				w.WriteHeader(code)
			}), nil
		}
	}
	body := func(text string) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			return answer(r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, text) }), nil
		}
	}
	document := func(code string) roundTripFunc { return body(`<error code="` + code + `" description="no"/>`) }
	const backoff = -1
	for name, tc := range map[string]struct {
		fails roundTripFunc
		sends int
		wait  time.Duration // before the second send, or backoff
	}{
		"408":                             {status(http.StatusRequestTimeout, ""), searchTries, backoff},
		"500":                             {status(http.StatusInternalServerError, ""), searchTries, backoff},
		"502":                             {status(http.StatusBadGateway, ""), searchTries, backoff},
		"503":                             {status(http.StatusServiceUnavailable, ""), searchTries, backoff},
		"503 for three seconds":           {status(http.StatusServiceUnavailable, "3"), searchTries, 3 * time.Second},
		"503 for an hour":                 {status(http.StatusServiceUnavailable, "3600"), 1, 0},
		"429":                             {status(http.StatusTooManyRequests, ""), 1, 0},
		"429 for two seconds":             {status(http.StatusTooManyRequests, "2"), searchTries, 2 * time.Second},
		"429 for an hour":                 {status(http.StatusTooManyRequests, "3600"), 1, 0},
		"401":                             {status(http.StatusUnauthorized, ""), 1, 0},
		"404":                             {status(http.StatusNotFound, ""), 1, 0},
		"a refused connection":            {func(*http.Request) (*http.Response, error) { return nil, syscall.ECONNREFUSED }, searchTries, backoff},
		"no answer":                       {stalled, 1, 0},
		"a body that is no feed":          {body("<rss><channel><item><title>trunc"), searchTries, backoff},
		"a document that refuses it":      {document("201"), 1, 0},
		"a document that refuses the key": {document("100"), 1, 0},
		"another document":                {document("900"), searchTries, backoff},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var sent []time.Time
				var ended time.Time
				rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					sent = append(sent, time.Now())
					resp, err := tc.fails(r)
					if len(sent) == 1 {
						ended = time.Now()
					}
					return resp, err
				})
				const address, key = "http://prowlarr.test/1/api", "sentinel-key"
				calls := 0
				gate := observedGate(t, address, 0, key, callgate.Observer{Call: func(string, callgate.Class, string, time.Duration) { calls++ }})
				log, _ := capture.New()
				ups := on(UpstreamConfig{NyaaTorznabURL: address, ProwlarrAPIKey: key, Gates: map[string]ScopeGate{upstreamNyaa: gate}})
				u := newWiring(&http.Client{Transport: rt}, log, time.Now, &ups, callgate.Person).upstream(ups.Live(), upstreamNyaa)
				if _, _, err := u.searchAgain(t.Context(), url.Values{"t": {"search"}, "q": {"Frieren"}}); err == nil {
					t.Fatal("the search succeeded")
				}
				if len(sent) != tc.sends {
					t.Fatalf("sent %d times, want %d", len(sent), tc.sends)
				}
				if calls != tc.sends {
					t.Errorf("the gate heard %d calls, want one for each of %d sends", calls, tc.sends)
				}
				if tc.sends == 1 {
					return
				}
				wait := sent[1].Sub(ended)
				if tc.wait == backoff && (wait <= 0 || wait > 2*time.Second) || tc.wait != backoff && wait != tc.wait {
					t.Errorf("sent again after %v, want %v (-1ns is up to two seconds)", wait, tc.wait)
				}
			})
		})
	}
}

// TestASearchSentAgainAnswers: the second answer is the search's.
func TestASearchSentAgainAnswers(t *testing.T) {
	waitForReal(t)
	synctest.Test(t, func(t *testing.T) {
		var sent atomic.Int32
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return answer(r, func(w http.ResponseWriter, r *http.Request) {
				if sent.Add(1) == 1 {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				_, _ = io.WriteString(w, strings.ReplaceAll(sampleFeed, "http://prowlarr:9696", "http://"+r.Host))
			}), nil
		})
		log, rec := capture.New()
		ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr.test/1/api"})}, log, &http.Client{Transport: rt})
		body, _ := serveRaw(ix, "/nyaa", "t=tvsearch&q=Frieren&cat=5070")
		if sent.Load() != 2 || strings.Contains(body, "<error") || rec.CountExact("upstream query failed") != 0 {
			t.Errorf("sent %d times, answered %s, logged %q; want the second answer and no warning", sent.Load(), body, rec.Messages())
		}
	})
}

// TestASearchEndsWithinItsTime: Sonarr waits 100 seconds, for the search sent again and
// for the one without the season together.
func TestASearchEndsWithinItsTime(t *testing.T) {
	waitForReal(t)
	for name, tc := range map[string]struct {
		season  roundTripFunc
		sends   []string
		took    time.Duration
		answers bool
	}{
		"Prowlarr never answers": {season: stalled, sends: []string{"season"}, took: upstreamAttemptTimeout},
		"only the season is answered": {
			season: func(r *http.Request) (*http.Response, error) {
				time.Sleep(20 * time.Second)
				return answer(r, packUnder(searchSeasonPick, searchPackURL)), nil
			},
			sends: []string{"season", "all"}, took: 20*time.Second + upstreamAttemptTimeout, answers: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var sends []string
				rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Query().Has("season") {
						sends = append(sends, "season")
						return tc.season(r)
					}
					sends = append(sends, "all")
					return stalled(r)
				})
				log, _ := capture.New()
				ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr.test/1/api"})}, log, &http.Client{Transport: rt})
				began := time.Now()
				body, _ := serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
				if took := time.Since(began); took != tc.took {
					t.Errorf("answered after %v, want %v", took, tc.took)
				}
				if !slices.Equal(sends, tc.sends) || strings.Contains(body, "<error") == tc.answers {
					t.Errorf("sent %v and answered %s, want %v and an error %t", sends, body, tc.sends, !tc.answers)
				}
			})
		})
	}
}

// TestASearchPassesTheGatesPause: Prowlarr takes some 20 seconds to start again, in which
// Sonarr asks for two shows. Their sends are six failures, and five begin a pause of a
// minute at the gate, which holds up the title harvest and no search.
func TestASearchPassesTheGatesPause(t *testing.T) {
	waitForReal(t)
	synctest.Test(t, func(t *testing.T) {
		const address, key = "http://prowlarr.test/1/api", "sentinel-key"
		starting := true
		rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if starting {
				return nil, syscall.ECONNREFUSED
			}
			return answer(r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, emptyTorznab()) }), nil
		})
		log, _ := capture.New()
		ups := on(UpstreamConfig{NyaaTorznabURL: address, ProwlarrAPIKey: key, Gates: map[string]ScopeGate{upstreamNyaa: observedGate(t, address, 0, key, callgate.Observer{})}})
		u := newWiring(&http.Client{Transport: rt}, log, time.Now, &ups, callgate.Person).upstream(ups.Live(), upstreamNyaa)
		search := func() error {
			_, _, err := u.searchAgain(t.Context(), url.Values{"t": {"search"}, "q": {"Frieren"}})
			return err
		}
		for range 2 {
			if search() == nil {
				t.Fatal("a search of a Prowlarr that is away succeeded")
			}
		}
		if got := ups.Live().Gates[upstreamNyaa].Gate.State(); got.Code != callgate.StateUnreachable {
			t.Fatalf("the gate is %+v, want it to pause", got)
		}
		starting = false
		if err := search(); err != nil {
			t.Errorf("the search after the start = %v, want it sent and answered", err)
		}
	})
}

// TestTheSearchWithoutTheSeasonIsSentAgain: one failure of the second query left out the
// packs that name no season.
func TestTheSearchWithoutTheSeasonIsSentAgain(t *testing.T) {
	var all atomic.Int32
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !r.URL.Query().Has("season") && all.Add(1) == 1 {
			return nil, syscall.ECONNRESET
		}
		return answer(r, packUnder(searchPackTitle, searchPackURL)), nil
	})
	log, rec := capture.New()
	ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr.test/1/api"})}, log, &http.Client{Transport: rt})
	serveRaw(ix, "/nyaa", "t=tvsearch&q=Michiko+and+Hatchin&season=1&cat=5070")
	if n := rec.CountExact("search without the season failed"); all.Load() != 2 || n != 0 {
		t.Errorf("sent %d times with %d warnings, want the second one to answer", all.Load(), n)
	}
}

// TestAFailedHarvestIsSentAgain: one failure does not leave a tracker's titles for a day.
func TestAFailedHarvestIsSentAgain(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sent.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, strings.ReplaceAll(torznabBody(torznabItem("Show S01 1080p WEB-DL [G]", "https://nyaa.si/view/500")), "http://prowlarr:9696", "http://"+r.Host))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "feed")
	seedLedgerWithCursor(t, path, "")
	w := NewFeedWriter(onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: srv.URL, ProwlarrAPIKey: "k"})}), nil, srv.Client())
	info := func(int) EntryInfo { return EntryInfo{TvdbID: routedTvdbID, Title: "Show"} }
	if err := w.rebuild(t.Context(), []seadex.Entry{nyaaEntry(1000, 500, true, "Show - S01E07 [G].mkv")}, FeedInfo{Entry: info}); err != nil {
		t.Fatal(err)
	}
	if got := readSnapshotFile(t, path).Titles["nyaa:500"]; got != "Show S01 1080p WEB-DL [G]" || sent.Load() != 2 {
		t.Errorf("sent %d times and kept the title %q, want the second answer's", sent.Load(), got)
	}
}

// TestASlowAnswerIsNamed: each answer that took more than ten seconds is one WARN with the
// tracker and the time, and a quicker one none.
func TestASlowAnswerIsNamed(t *testing.T) {
	for took, slow := range map[time.Duration]bool{9 * time.Second: false, 12 * time.Second: true} {
		t.Run(took.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				answers := 0
				rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					answers++
					time.Sleep(took)
					return answer(r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, emptyTorznab()) }), nil
				})
				log, rec := capture.New()
				ix := New(&Config{Feed: servedEmpty(), Keys: envKey("k"), Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr.test/1/api"})}, log, &http.Client{Transport: rt})
				serveRaw(ix, "/nyaa", "t=tvsearch&q=Frieren&cat=5070")
				if n := rec.CountLevel(slog.LevelWarn, "httpclient.response.slow"); answers == 0 || n != 0 && !slow || n != answers && slow {
					t.Errorf("%d lines about %d answers after %v, want one for each: %t", n, answers, took, slow)
				}
				if slow && (!rec.HasAttr("httpclient.response.slow", "upstream", "nyaa") || !rec.HasAttr("httpclient.response.slow", "duration", "12s")) {
					t.Errorf("the line does not name the tracker and the 12 seconds: %v", rec.Records())
				}
			})
		})
	}
}
