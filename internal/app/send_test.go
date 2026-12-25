package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	outbound "github.com/cplieger/go/outbound/httpclient"
	"github.com/cplieger/go/process/job"
)

// shop is a library server that offers, fetches and remembers.
type shop struct {
	shelf   []offer
	queue   []string
	history []fetch
	answer  error // what it says to a grab
	arrives bool  // whether the grab went through all the same
	grabs   int
	away    error
}

func (s *shop) offers(context.Context, int, int) ([]offer, error) { return s.shelf, s.away }
func (s *shop) loading(context.Context) ([]string, error)         { return s.queue, s.away }
func (s *shop) fetched(context.Context, int) ([]fetch, error)     { return s.history, s.away }

func (s *shop) grab(_ context.Context, guid string, _ int) error {
	s.grabs++
	if s.arrives {
		s.history = append(s.history, fetch{guid: guid, page: guid, at: time.Now()})
	}
	return s.answer
}

// send sends SeaDex's release for Show 02 and waits for the end.
func (h *house) send(t *testing.T) (sending, string) {
	t.Helper()
	var ask sendAsk
	for _, x := range h.list(t, 50, "").Items {
		if x.Name == "Show 02" {
			ask.Body = sendOne{ID: x.ID, URL: x.Releases[0].URL}
		}
	}
	target, input, err := h.askToSend(t.Context(), ask)
	if err != nil {
		return sending{}, refusal(err)
	}
	first, _, err := h.runner.Start(t.Context(), jobSend, target, "test", input)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := h.runner.Start(t.Context(), jobSend, target, "test", input)
	if err != nil {
		t.Fatal(err)
	}
	ended, err := h.runner.Wait(t.Context(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID && ended.State == job.Waiting {
		t.Error("the job did not end")
	}
	if _, err := h.runner.Wait(t.Context(), second.ID); err != nil {
		t.Fatal(err)
	}
	s, err := h.sendingOf(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	return s, ended.Code
}

// run lets the app's jobs run, those somebody starts: the check that waits
// from the setup is done first, so that a test's own never meets it.
func (h *house) run(t *testing.T) {
	t.Helper()
	if err := errors.Join(h.runner.SetCadence(jobFullCheck, job.Cadence{}), h.runner.SetCadence(jobQuick, job.Cadence{})); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.runner.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	for _, j := range h.runner.List() {
		if j.Ended.IsZero() {
			if _, err := h.runner.Wait(t.Context(), j.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func newShop(t *testing.T) (*house, *shop) {
	t.Helper()
	h := newHouse(t)
	h.run(t)
	h.check(t, "")
	item := 0
	for _, x := range h.list(t, 50, "").Items {
		if x.Name == "Show 02" {
			item, _ = strconv.Atoi(string(x.ID[len(x.Server)+1]))
		}
	}
	s := &shop{arrives: true, shelf: []offer{
		{guid: "https://nyaa.si/view/1", page: "https://nyaa.si/view/1", indexerID: 1, item: item, seasons: []int{1}},
		{guid: "https://nyaa.si/view/2", page: "https://nyaa.si/view/2", indexerID: 1, item: item, seasons: []int{1}, hash: strings.Repeat("2", 40)},
	}}
	h.outside.librarian = func(*LibraryServer) (librarian, error) { return s, nil }
	return h, s
}

func TestAReleaseIsSentOnce(t *testing.T) {
	h, s := newShop(t)
	if got, _ := h.send(t); got.State != sendDone || s.grabs != 1 || got.Asked == nil {
		t.Errorf("sent: %+v, %d times", got, s.grabs)
	}
	if _, code := h.send(t); code != sentNow.Name || s.grabs != 1 {
		t.Errorf("sent again: %q, %d times", code, s.grabs)
	}
}

// TestWhatDoesNotFitIsNotSent: only this very release, for this item and
// season, and not while it is loading already.
func TestWhatDoesNotFitIsNotSent(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*shop)
		state  sendState
		why    string
	}{
		"another release": {func(s *shop) { s.shelf = s.shelf[:1] }, sendNot, whyNotOffered},
		"another series":  {func(s *shop) { s.shelf[1].item = 99 }, sendNot, whyElsewhere},
		"another season":  {func(s *shop) { s.shelf[1].seasons = []int{2} }, sendNot, whyElsewhere},
		"several seasons": {func(s *shop) { s.shelf[1].seasons = []int{1, 2} }, sendNot, whyElsewhere},
		"no episodes":     {func(s *shop) { s.shelf[1].seasons = []int{} }, sendNot, whyElsewhere},
		"another torrent": {func(s *shop) { s.shelf[1].hash = strings.Repeat("9", 40) }, sendNot, whyElsewhere},
		"fetched already": {func(s *shop) { s.history = []fetch{{page: "https://nyaa.si/view/2", at: time.Now().Add(-time.Hour)}} }, sendDone, whyThere},
		"already loading": {func(s *shop) { s.queue = []string{strings.Repeat("2", 40)} }, sendDone, whyThere},
		"a failed search": {func(s *shop) { s.away = &outbound.StatusError{Code: 500} }, sendNot, whySearch},
		"the server away": {func(s *shop) { s.away = errors.New("away") }, sendNot, whyAway},
	} {
		t.Run(name, func(t *testing.T) {
			h, s := newShop(t)
			tc.change(s)
			if got, _ := h.send(t); got.State != tc.state || got.Why != tc.why || s.grabs != 0 {
				t.Errorf("%s, %q, %d times", got.State, got.Why, s.grabs)
			}
		})
	}
}

// TestAReleaseWithoutANumberIsNotSent: compared by its number alone, it would
// be the same as any other without one.
func TestAReleaseWithoutANumberIsNotSent(t *testing.T) {
	s := sendOrder{URL: "https://example.org/x", Season: 1}
	if o, why := s.pick([]offer{{guid: "anything", page: "", item: 7, seasons: []int{1}}}, 7); o != nil || why != whyNotOffered {
		t.Errorf("picked %+v, %q", o, why)
	}
}

func TestARefusalIsNoOpenEnd(t *testing.T) {
	h, s := newShop(t)
	s.answer, s.arrives = &arrapi.GrabError{Err: errors.New("no")}, false
	if got, code := h.send(t); got.State != sendNot || code != whyServer {
		t.Errorf("%+v, %q", got, code)
	}
	s.answer, s.arrives = nil, true
	if got, _ := h.send(t); got.State != sendDone || s.grabs != 2 {
		t.Errorf("then: %+v, %d times", got, s.grabs)
	}
}

// TestACutLineSendsNothingTwice: the answer to the grab got lost. The app never
// asks again by itself; the next check finds it in the server's history, and
// so does somebody who sends it again. Only when the server knows nothing of
// it does a second request go out.
func TestACutLineSendsNothingTwice(t *testing.T) {
	cut := errors.New("connection reset")
	h, s := newShop(t)
	s.answer = cut
	if got, code := h.send(t); got.State != sendOpen || code != string(sendOpen) {
		t.Fatalf("cut: %+v, %q", got, code)
	}
	h.check(t, "")
	list, err := h.sent(t.Context())
	if err != nil || len(list.Items) != 1 || list.Items[0].State != sendDone || s.grabs != 1 {
		t.Errorf("after a check: %+v, %v, %d times", list.Items, err, s.grabs)
	}

	h, s = newShop(t)
	s.answer = cut
	h.send(t)
	if got, _ := h.send(t); got.State != sendDone || s.grabs != 1 {
		t.Errorf("sent again after it arrived: %+v, %d times", got, s.grabs)
	}

	h, s = newShop(t)
	s.answer, s.arrives = cut, false
	h.send(t)
	h.check(t, "")
	s.answer, s.arrives = nil, true
	open, code := h.send(t)
	if open.State != sendOpen || code != string(sendOpen) || s.grabs != 1 {
		t.Errorf("sent again at once: %+v, %q, %d times", open, code, s.grabs)
	}
	open.Asked = new(open.Asked.Add(-answerPatience))
	if err := h.saveSending(t.Context(), &open); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.send(t); got.State != sendDone || s.grabs != 2 {
		t.Errorf("sent again after it never arrived: %+v, %d times", got, s.grabs)
	}
}

// TestAStopBeforeTheRequestSentNothing: only a sending that went out can be open.
func TestAStopBeforeTheRequestSentNothing(t *testing.T) {
	h, _ := newShop(t)
	for _, s := range []sending{{ID: "a", State: sendAsking}, {ID: "b", State: sendDone}} {
		if err := h.saveSending(t.Context(), &s); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.settleSendings(t.Context()); err != nil {
		t.Fatal(err)
	}
	list, _ := h.sent(t.Context())
	i := slices.IndexFunc(list.Items, func(s sending) bool { return s.ID == "a" })
	if len(list.Items) != 2 || list.Items[i].State != sendNot || list.Items[i].Why != whyEnded {
		t.Errorf("%+v", list.Items)
	}
}
