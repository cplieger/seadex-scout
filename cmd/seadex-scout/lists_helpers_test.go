package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sse/v3/ssetest"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// harnessStream is one line of the live lists, read over a real TLS
// connection so each word arrives as it is flushed.
type harnessStream struct {
	resp *http.Response
	// at is where the lists were at the last word read.
	at map[string]httpwire.ListVersion
	// words carries each word and closes at the line's end.
	words <-chan map[string]httpwire.ListVersion
	// ended closes when the handler returns.
	ended  chan struct{}
	cancel context.CancelFunc
}

// kindsQuery names lists as the calls of the live lists take them.
func kindsQuery(lists []string) string { return "?" + url.Values{"kind": lists}.Encode() }

// openStream opens a line for lists as c, the store's health for none, and
// returns once it said where they are.
func (p *passHarness) openStream(t harnessT, c credential, lists ...string) *harnessStream {
	t.Helper()
	if len(lists) == 0 {
		lists = []string{wirespec.ListStoreHealth}
	}
	ended := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(ended)
		https, _ := p.ports(t)
		https.ServeHTTP(w, r)
	}))
	srv.StartTLS()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		srv.Close()
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/lists/live"+kindsQuery(lists), http.NoBody)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Host = "192.0.2.10:29300"
	c.apply(p, req)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/lists/live: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/lists/live = %d", resp.StatusCode)
	}
	words := make(chan map[string]httpwire.ListVersion, 64)
	go func() {
		defer close(words)
		fr := ssetest.NewFrameReader(resp.Body)
		for {
			got, err := fr.Read(1)
			if err != nil {
				return
			}
			var word httpwire.ListsWord
			if json.Unmarshal([]byte(got[0].Data), &word) == nil {
				words <- word.At
			}
		}
	}()
	s := &harnessStream{resp: resp, words: words, ended: ended, cancel: cancel}
	select {
	case s.at = <-words:
	case <-time.After(5 * time.Second):
		t.Fatalf("the line said nothing when it opened")
	}
	return s
}

// endedWithin reports whether the line's handler returned within d.
func (s *harnessStream) endedWithin(d time.Duration) bool {
	select {
	case <-s.ended:
		return true
	case <-time.After(d):
		return false
	}
}

// moves reports whether list is said at another version within d.
func (s *harnessStream) moves(list string, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case at, ok := <-s.words:
			if !ok {
				return false
			}
			before := s.at
			s.at = at
			if at[list] != before[list] {
				return true
			}
		case <-timer.C:
			return false
		}
	}
}

// storeHealthWithin is how soon a change of the store component must reach
// an open page.
const storeHealthWithin = 2 * time.Second

func (s *harnessStream) wantStoreHealth(t testing.TB, what string) {
	t.Helper()
	if !s.moves(wirespec.ListStoreHealth, storeHealthWithin) {
		t.Errorf("%s: an open page did not hear of the store's health within %v", what, storeHealthWithin)
	}
}

func (s *harnessStream) noStoreHealth(t testing.TB, what string) {
	t.Helper()
	if s.moves(wirespec.ListStoreHealth, storeHealthWithin) {
		t.Errorf("%s: an open page heard of the store's health", what)
	}
}

// listsNow is where lists are for c.
func (p *passHarness) listsNow(t harnessT, c credential, lists []string) map[string]httpwire.ListVersion {
	t.Helper()
	return decodeAnswer[httpwire.ListsWord](t, "GET /api/lists/now", p.call(t, c, http.MethodGet, "/api/lists/now"+kindsQuery(lists), nil), http.StatusOK).At
}

// unmoved are those of lists that are still where they were at before, a
// moment after what may have moved them: the store tells of a write on a
// goroutine of its own.
func (p *passHarness) unmoved(t harnessT, c credential, before map[string]httpwire.ListVersion, lists []string) []string {
	t.Helper()
	if len(lists) == 0 {
		return nil
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		now := p.listsNow(t, c, lists)
		var still []string
		for _, l := range lists {
			if now[l] == before[l] {
				still = append(still, l)
			}
		}
		if len(still) == 0 || time.Now().After(deadline) {
			return still
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// theTable is the derived table of the whole API. Deriving it opens a store of its own.
var theTable = sync.OnceValues(func() (*httpwire.Table, error) {
	dir, err := os.MkdirTemp("", "api-table")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return wirespec.Product(context.Background(), dir)
})

func apiTable(t testing.TB) *httpwire.Table {
	t.Helper()
	table, err := theTable()
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// everyList is each list some read shows.
func everyList(t testing.TB) []string {
	t.Helper()
	table := apiTable(t)
	lists := map[string]bool{}
	for i := range table.Endpoints {
		for _, l := range table.Endpoints[i].Changes {
			lists[l] = true
		}
	}
	out := make([]string, 0, len(lists))
	for l := range maps.Keys(lists) {
		out = append(out, l)
	}
	return out
}

// listsShownBy are the lists the read name shows.
func listsShownBy(t testing.TB, name string) []string {
	t.Helper()
	table := apiTable(t)
	for i := range table.Endpoints {
		if table.Endpoints[i].Name == name {
			return table.Endpoints[i].Changes
		}
	}
	t.Fatalf("there is no read %s", name)
	return nil
}
