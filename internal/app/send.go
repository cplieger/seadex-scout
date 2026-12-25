package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	outbound "github.com/cplieger/go/outbound/httpclient"
	"github.com/cplieger/go/outbound/rest"
	"github.com/cplieger/go/parts/jobs"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/trackerlink"
)

// sendState is how far a sending is.
type sendState string

// The states of a sending.
const (
	// sendAsking: the server is asked what it offers. Nothing went out yet.
	sendAsking sendState = "asking"
	// sendOpen: the server was asked to fetch it, and no answer says whether
	// it does. It is never asked again by itself.
	sendOpen sendState = "open"
	sendDone sendState = "sent"
	sendNot  sendState = "not_sent"
)

// Values lists the states.
func (sendState) Values() []string {
	return []string{string(sendAsking), string(sendOpen), string(sendDone), string(sendNot)}
}

// Why a sending was refused, or found done before it began.
const (
	whyNotOffered = "not_offered"    // no indexer of the server offers it
	whyElsewhere  = "read_otherwise" // the server takes the offer for something else
	whyServer     = "server_refused"
	whySearch     = "search_failed" // the server answered, with an error
	whyThere      = "already_loading"
	whyEnded      = "app_ended" // before anything went out
	whyAway       = "away"      // the server did not answer
)

// sending is one release somebody sent to a library server.
type sending struct {
	ID string `json:"id"`
	// The line of the library list it was sent for.
	Line   string `json:"line"`
	Name   string `json:"name"`
	Season int    `json:"season"`
	// The release: its page, its group and its tracker.
	URL     string `json:"url"`
	Group   string `json:"group"`
	Tracker string `json:"tracker"`
	// asking: the server is asked what it offers. open: it was asked to fetch
	// the release and nobody knows whether it does; the next check looks
	// again. sent: it has it. not_sent: nothing was fetched, and why says why.
	State sendState `json:"state"`
	// With not_sent: not_offered (no indexer of the server offers it),
	// read_otherwise (the server takes it for another season or title),
	// search_failed (the server answered the search with an error),
	// server_refused, away (the server did not answer) or app_ended. With sent:
	// already_loading, when the server had it before.
	Why string `json:"why"`
	// The indexer it came from, as the server names it.
	Indexer string    `json:"indexer"`
	At      time.Time `json:"at"`
	// When it was asked to fetch it.
	Asked *time.Time `json:"asked"`
}

// sendOrder is a sending as its job begins it.
type sendOrder struct {
	sending
	hash string // of the torrent SeaDex lists, "" when it names none
}

type sendAsk struct{ Body sendOne }

// sendOne names a release of a line.
type sendOne struct {
	ID string `json:"id" min:"1" max:"100"`
	// The url of one of its releases.
	URL string `json:"url" min:"1" max:"2000"`
}

// The refusals of a sending before it begins.
var (
	noRelease = api.Code{Name: "no_such_release", Status: http.StatusNotFound, About: "SeaDex lists no such release for this line."}
	noSeason  = api.Code{Name: "no_single_season", Status: http.StatusConflict, About: "This entry is more than one season, so the server cannot be asked for it. Search in the server itself."}
	sentNow   = api.Code{Name: "already_sent", Status: http.StatusConflict, About: "This release was sent in the last day. releases.sent says how it stands."}
)

// resendAfter is how long a sent release is not sent again.
const resendAfter = 24 * time.Hour

func (a *App) sendCalls() []api.Call {
	return []api.Call{
		jobs.Start(a.runner, jobSend, "/api/releases/send", releasesSend,
			"Lets Sonarr or Radarr fetch one release of a line. The server searches its indexers for it, which can take minutes, and fetches it when one offers exactly this release. The job ends when that is known.",
			a.askToSend, NoTitle, noRelease, noSeason, sentNow),
		{
			Name: "releases.sent", Method: http.MethodGet, Path: "/api/releases/sent", Needs: libraryRead, Shows: []string{kindSent},
			About:  "Lists what was sent to Sonarr and Radarr, the newest first.",
			Handle: api.Do(func(ctx context.Context, _ struct{}) (api.List[sending], error) { return a.sent(ctx) }),
		},
	}
}

func (a *App) sent(ctx context.Context) (list api.List[sending], err error) {
	list.Items = []sending{}
	err = a.db.View(ctx, func(r *bolttable.ReadTx) error {
		return each(r, sendings, func(_ string, s *sending) { list.Items = append(list.Items, *s) })
	})
	slices.SortFunc(list.Items, func(a, b sending) int { return cmp.Or(b.At.Compare(a.At), strings.Compare(a.ID, b.ID)) })
	return list, err
}

// askToSend checks what somebody wants to send. The job begins with its record.
func (a *App) askToSend(ctx context.Context, in sendAsk) (target string, input any, err error) {
	var s sendOrder
	err = a.db.View(ctx, func(r *bolttable.ReadTx) error {
		t, gone := lineOf(r, in.Body.ID)
		if gone != nil {
			return gone
		}
		i := slices.IndexFunc(t.Releases, func(l listedRelease) bool { return l.URL == in.Body.URL })
		if i < 0 {
			return api.Refuse(noRelease, "")
		}
		if t.ServerKind == kindSonarr && t.Season == 0 && !t.Special {
			return api.Refuse(noSeason, "")
		}
		l := &t.Releases[i]
		key := indexer.TrackerKey(l.URL)
		if key == "" {
			return api.Refuse(noRelease, "") // no server could be asked for exactly this one
		}
		e, _, broken := entries.Get(r, int64(t.AniListID))
		if broken != nil {
			return broken
		}
		s.hash = hashOf(&e, key)
		s.sending = sending{ID: t.ID + " " + key, Line: t.ID, Name: t.Name, Season: t.Season, URL: l.URL, Group: l.Group, Tracker: l.Tracker}
		last, there, broken := sendings.Get(r, s.ID)
		if there && last.State == sendDone && time.Since(last.At) < resendAfter {
			return api.Refuse(sentNow, "")
		}
		return broken
	})
	return s.ID, s, err
}

// hashOf is the hash SeaDex names for the release key of e.
func hashOf(e *seadex.Entry, key string) string {
	for i := range e.Torrents {
		if t := &e.Torrents[i]; indexer.TrackerKey(trackerlink.Publish(t.Tracker, t.URL)) == key && seadex.ValidInfoHash(t.InfoHash) != "" {
			return t.InfoHash
		}
	}
	return ""
}

// sendRelease is one sending from the first question to its end.
func (a *App) sendRelease(ctx context.Context, run *job.Run) error {
	s, ok := run.Input().(sendOrder)
	if !ok {
		return errors.New("a sending without its release")
	}
	server, item, err := a.serverOf(ctx, s.Line)
	if err != nil {
		return err
	}
	if done, open := a.sentBefore(ctx, server, item, s.ID); done || open != nil {
		return open
	}
	s.State, s.At = sendAsking, time.Now().UTC()
	if broken := a.saveSending(ctx, &s.sending); broken != nil {
		return broken
	}
	run.Phase("search")
	o, why, err := s.search(ctx, server, item)
	if o == nil {
		state := sendNot
		if why == whyThere {
			state = sendDone
		}
		if saved := a.endSending(ctx, &s.sending, state, why); saved != nil || state == sendDone {
			return saved
		}
		return job.Fail(why, err)
	}
	run.Phase("send")
	return a.order(ctx, server, &s.sending, o)
}

// sentBefore reports whether an earlier sending of the same release makes this
// one needless. While nobody can know how that one ended it is an error.
func (a *App) sentBefore(ctx context.Context, server librarian, item int, id string) (bool, error) {
	last, err := a.sendingOf(ctx, id)
	if err != nil {
		return false, err
	}
	if last.State == sendDone && time.Since(last.At) < resendAfter {
		return true, nil // somebody else was faster
	}
	if last.State != sendOpen {
		return false, nil
	}
	there, err := last.arrived(ctx, server, item)
	switch {
	case err != nil:
		return false, job.Fail(whyAway, err)
	case there:
		return true, a.endSending(ctx, &last, sendDone, "")
	case last.Asked != nil && time.Since(*last.Asked) < answerPatience:
		return false, job.Miss(string(sendOpen), errors.New("the server may still be at it"))
	}
	return false, nil
}

// search asks the server what it offers and picks this release. Without an
// offer to order it says why.
func (s *sendOrder) search(ctx context.Context, server librarian, item int) (o *offer, why string, err error) {
	offers, err := server.offers(ctx, item, s.Season)
	if err != nil {
		return nil, whyOf(err), err
	}
	o, why = s.pick(offers, item)
	if o == nil {
		return nil, why, errors.New("no offer fits")
	}
	loading, err := server.loading(ctx)
	if err != nil {
		return nil, whyOf(err), err
	}
	s.Indexer = o.indexer
	now := time.Now().UTC()
	recent := sending{URL: s.URL, Asked: new(now.Add(-resendAfter))}
	there, err := recent.arrived(ctx, server, item)
	if err != nil {
		return nil, whyOf(err), err
	}
	if there {
		return nil, whyThere, nil // the server knows it from the last day, our own record may not
	}
	if o.hash != "" && slices.ContainsFunc(loading, func(id string) bool { return strings.EqualFold(id, o.hash) }) {
		return nil, whyThere, nil
	}
	return o, "", nil
}

// whyOf tells a server that answers with an error from one that is away.
func whyOf(err error) string {
	if _, answered := errors.AsType[*outbound.StatusError](err); answered {
		return whySearch
	}
	return whyAway
}

// order lets the server fetch o. It is open from before the request goes out
// until the answer is there: what stops in between may have gone through.
func (a *App) order(ctx context.Context, server librarian, s *sending, o *offer) error {
	asked := time.Now().UTC()
	s.State, s.Asked = sendOpen, &asked
	if err := a.saveSending(ctx, s); err != nil {
		return err
	}
	err := server.grab(ctx, o.guid, o.indexerID)
	if err == nil {
		return a.endSending(ctx, s, sendDone, "")
	}
	if _, refused := errors.AsType[*arrapi.GrabError](err); refused || errors.Is(err, rest.ErrNotSent) || errors.Is(err, arrapi.ErrArgument) {
		return cmp.Or(a.endSending(ctx, s, sendNot, whyServer), job.Fail(whyServer, err))
	}
	a.log.Warn("nobody knows whether the release is fetched; the next check looks again", "release", s.ID, "error", err)
	return job.Miss(string(sendOpen), err)
}

// pick finds the release among what the server offers. The same release can
// stand there several times, once per indexer and title; the server must take
// it for this very item and season alone, or its files would land elsewhere, and
// a torrent with another hash is another one, whatever its indexer says.
func (s *sendOrder) pick(offers []offer, item int) (o *offer, why string) {
	key, why := indexer.TrackerKey(s.URL), whyNotOffered
	if key == "" {
		return nil, why // an offer without a number would look the same
	}
	for i := range offers {
		o := &offers[i]
		if indexer.TrackerKey(o.page) != key && indexer.TrackerKey(o.guid) != key {
			continue
		}
		same := s.hash == "" || o.hash == "" || strings.EqualFold(s.hash, o.hash)
		if same && o.item == item && (o.seasons == nil || slices.Equal(o.seasons, []int{s.Season})) {
			return o, ""
		}
		why = whyElsewhere
	}
	return nil, why
}

// arrived reports whether the server has fetched an open sending after all.
func (s *sending) arrived(ctx context.Context, server librarian, item int) (bool, error) {
	fetched, err := server.fetched(ctx, item)
	if err != nil || s.Asked == nil {
		return false, err
	}
	key := indexer.TrackerKey(s.URL)
	since := s.Asked.Add(-clocksApart)
	return slices.ContainsFunc(fetched, func(f fetch) bool {
		return f.at.After(since) && (indexer.TrackerKey(f.page) == key || indexer.TrackerKey(f.guid) == key)
	}), nil
}

// answerPatience is how long a server may still be at a request whose answer
// got lost: it loads the torrent from the indexer first.
const answerPatience = 15 * time.Minute

// clocksApart is how far the clocks of two machines may differ.
const clocksApart = 10 * time.Minute

// settleSendings looks after what a stop of the app or a cut line left open.
func (a *App) settleSendings(ctx context.Context) error {
	var left []sending
	if err := a.db.View(ctx, func(r *bolttable.ReadTx) error {
		return each(r, sendings, func(_ string, s *sending) {
			if s.State == sendAsking || s.State == sendOpen {
				left = append(left, *s)
			}
		})
	}); err != nil {
		return err
	}
	for i := range left {
		if err := a.settle(ctx, &left[i]); err != nil {
			return err
		}
	}
	return nil
}

// settle ends one sending nobody works on, as far as its server can tell.
func (a *App) settle(ctx context.Context, s *sending) error {
	if a.sendingNow(s.ID) {
		return nil
	}
	if s.State == sendAsking {
		return a.endSending(ctx, s, sendNot, whyEnded)
	}
	server, item, err := a.serverOf(ctx, s.Line)
	if err != nil {
		a.log.Debug("an open sending has no server any more", "release", s.ID)
		return ctx.Err()
	}
	if there, err := s.arrived(ctx, server, item); err != nil || !there {
		return ctx.Err() // it stays open, for the next check
	}
	return a.endSending(ctx, s, sendDone, "")
}

// sendingNow reports whether a job works on the sending id.
func (a *App) sendingNow(id string) bool {
	return slices.ContainsFunc(a.runner.List(), func(j job.Job) bool {
		return j.Kind == jobSend && j.Target == id && j.Ended.IsZero()
	})
}

func (a *App) endSending(ctx context.Context, s *sending, state sendState, why string) error {
	s.State, s.Why = state, why
	// What came of it is written down even when the job is being stopped.
	return a.saveSending(context.WithoutCancel(ctx), s)
}

func (a *App) saveSending(ctx context.Context, s *sending) error {
	return a.db.Update(ctx, func(tx *bolttable.Tx) error { return sendings.Put(tx, s.ID, s) })
}

func (a *App) sendingOf(ctx context.Context, id string) (s sending, err error) {
	err = a.db.View(ctx, func(r *bolttable.ReadTx) error {
		s, _, err = sendings.Get(r, id)
		return err
	})
	return s, err
}

// serverOf is the server of a line, and the number of its series or film there.
func (a *App) serverOf(ctx context.Context, line string) (librarian, int, error) {
	p, err := a.policy(ctx)
	if err != nil {
		return nil, 0, err
	}
	part := strings.Split(line, ":")
	i := slices.IndexFunc(p.conn.Servers, func(s LibraryServer) bool { return s.ID == part[0] })
	if i < 0 || len(part) != 3 {
		return nil, 0, job.Fail(failNoServer, errors.New("the server of this line is gone from the settings"))
	}
	item, err := strconv.Atoi(part[1])
	if err != nil {
		return nil, 0, err
	}
	server, err := a.outside.librarian(&p.conn.Servers[i])
	return server, item, err
}

// offer is a release a server found at one of its indexers.
type offer struct {
	guid, page, hash, indexer string
	indexerID                 int
	item                      int   // the series or film the server takes it for
	seasons                   []int // Sonarr's reading of it; nil from Radarr
}

// fetch is a release a server handed to its download program.
type fetch struct {
	guid, page string
	at         time.Time
}

// librarian is what a sending needs of a library server.
type librarian interface {
	offers(ctx context.Context, item, season int) ([]offer, error)
	loading(ctx context.Context) ([]string, error) // the hashes of what it loads now
	fetched(ctx context.Context, item int) ([]fetch, error)
	grab(ctx context.Context, guid string, indexerID int) error
}

// searchPatience is how long a server may search its indexers: Sonarr 4 asks
// each of them for every episode by itself.
const searchPatience = 20 * time.Minute

func librarianOf(s *LibraryServer) (librarian, error) {
	if s.Kind == kindSonarr {
		c, err := s.sonarrFor(searchPatience, 1)
		return sonarrLibrary{c}, err
	}
	c, err := s.radarrFor(searchPatience, 1)
	return radarrLibrary{c}, err
}

type sonarrLibrary struct{ *sonarr.Client }

func (l sonarrLibrary) grab(ctx context.Context, guid string, id int) error {
	return l.Grab(ctx, guid, id)
}

func (l sonarrLibrary) offers(ctx context.Context, item, season int) ([]offer, error) {
	found, err := l.SeasonReleases(ctx, item, season)
	out := make([]offer, len(found))
	for i := range found {
		f := &found[i]
		out[i] = offer{guid: f.GUID, page: f.InfoURL, hash: f.InfoHash, indexer: f.Indexer, indexerID: f.IndexerID, item: f.MappedSeriesID, seasons: []int{}}
		for _, e := range f.MappedEpisodes {
			if !slices.Contains(out[i].seasons, e.SeasonNumber) {
				out[i].seasons = append(out[i].seasons, e.SeasonNumber)
			}
		}
	}
	return out, err
}

func (l sonarrLibrary) loading(ctx context.Context) ([]string, error) {
	queue, err := l.Queue(ctx)
	out := make([]string, len(queue))
	for i := range queue {
		out[i] = queue[i].DownloadID
	}
	return out, err
}

func (l sonarrLibrary) fetched(ctx context.Context, item int) ([]fetch, error) {
	all, err := l.HistoryForSeries(ctx, item, sonarr.EventGrabbed)
	out := make([]fetch, len(all))
	for i := range all {
		out[i] = fetch{guid: all[i].GUID, page: all[i].InfoURL, at: all[i].Date}
	}
	return out, err
}

type radarrLibrary struct{ *radarr.Client }

func (l radarrLibrary) grab(ctx context.Context, guid string, id int) error {
	return l.Grab(ctx, guid, id)
}

func (l radarrLibrary) offers(ctx context.Context, item, _ int) ([]offer, error) {
	found, err := l.MovieReleases(ctx, item)
	out := make([]offer, len(found))
	for i := range found {
		f := &found[i]
		out[i] = offer{guid: f.GUID, page: f.InfoURL, hash: f.InfoHash, indexer: f.Indexer, indexerID: f.IndexerID, item: f.MappedMovieID}
	}
	return out, err
}

func (l radarrLibrary) loading(ctx context.Context) ([]string, error) {
	queue, err := l.Queue(ctx)
	out := make([]string, len(queue))
	for i := range queue {
		out[i] = queue[i].DownloadID
	}
	return out, err
}

func (l radarrLibrary) fetched(ctx context.Context, item int) ([]fetch, error) {
	all, err := l.HistoryForMovie(ctx, item, radarr.EventGrabbed)
	out := make([]fetch, len(all))
	for i := range all {
		out[i] = fetch{guid: all[i].GUID, page: all[i].InfoURL, at: all[i].Date}
	}
	return out, err
}
