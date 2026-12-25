package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/go/api"
	"github.com/cplieger/go/api/serve"
	"github.com/cplieger/go/process/job"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// FeedName names one of the two feeds.
type FeedName string

// The feeds, as their addresses begin.
const (
	FeedNyaa       FeedName = "nyaa"
	FeedAnimeBytes FeedName = "ab"
)

// Values lists the feeds.
func (FeedName) Values() []string { return []string{string(FeedNyaa), string(FeedAnimeBytes)} }

// feedKey is the secret of one feed. It opens that feed and nothing else.
type feedKey struct {
	Secret string    `json:"secret"`
	Made   time.Time `json:"made"`
}

// feedDoor is the feed as it runs, built anew when the settings change.
type feedDoor struct {
	log *slog.Logger
	db  *bolttable.DB

	mu     sync.RWMutex
	on     map[FeedName]bool
	inner  http.Handler
	key    string // between this door and the feed behind it
	writer *indexer.FeedWriter
	tag    string // the settings it goes by
}

// open builds the feed for p in place of the one before.
func (f *feedDoor) open(ctx context.Context, p *policy) error {
	conf := &p.conn
	upstream := indexer.UpstreamConfig{
		NyaaTorznabURL: conf.Prowlarr.NyaaURL, ProwlarrAPIKey: conf.Prowlarr.Key.Text(), ABPasskey: conf.AnimeBytes.Passkey.Text(),
	}
	if conf.AnimeBytes.Account {
		upstream.ABTorznabURL = conf.Prowlarr.AnimeBytesURL
	}
	key, client := rand.Text(), prowlarrClient()
	server := indexer.New(&indexer.Config{APIKey: key, DB: f.db, Memory: feedMemory, UpstreamConfig: upstream}, f.log, client)
	writer := indexer.NewFeedWriter(&indexer.FeedWriterConfig{DB: f.db, Memory: feedMemory, Server: server, TagFilter: p.out.tags(), UpstreamConfig: upstream}, f.log, client)
	inner, err := server.Serve(ctx)
	if err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.on = map[FeedName]bool{FeedNyaa: upstream.NyaaTorznabURL != "", FeedAnimeBytes: upstream.ABTorznabURL != ""}
	f.inner, f.key, f.writer, f.tag = inner, key, writer, p.tag
	return nil
}

// renew works the feed out anew from the whole list of SeaDex, to be saved
// with the check; nil when both feeds are off. tag names the settings of the
// check: right after a change the feed may still go by the ones before.
func (f *feedDoor) renew(ctx context.Context, tag string, list []seadex.Entry, info indexer.FeedInfo, pass indexer.Pass) (*indexer.Renewal, error) {
	f.mu.RLock()
	writer, on, same := f.writer, f.on[FeedNyaa] || f.on[FeedAnimeBytes], f.tag == tag
	f.mu.RUnlock()
	if !same {
		return nil, job.Miss(missSettings, nil)
	}
	if !on {
		return nil, nil //nolint:nilnil // a feed that is off is no error
	}
	return writer.Renew(ctx, list, info, pass)
}

// foreign are the feeds' addresses, outside the app's own calls.
func (f *feedDoor) foreign() []serve.Foreign {
	one := func(name FeedName) serve.Foreign {
		return serve.Foreign{
			Path: "/" + string(name), Handler: f.handler(name),
			// Behind Docker every container looks like the gateway. The secret
			// is long, and the feed only reads.
			Unseen: true,
			Refuse: func(w http.ResponseWriter, _ *http.Request, code api.Code) { indexer.Refuse(w, code.About) },
		}
	}
	return []serve.Foreign{one(FeedNyaa), one(FeedAnimeBytes)}
}

func (f *feedDoor) handler(name FeedName) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys := map[FeedName]string{}
		err := f.db.View(r.Context(), func(tx *bolttable.ReadTx) error {
			return each(tx, feedKeys, func(feed string, k *feedKey) { keys[FeedName(feed)] = k.Secret })
		})
		if err != nil {
			f.log.Error("the feed's secret could not be read", "error", err)
			indexer.Refuse(w, "The feed is not ready.")
			return
		}
		f.mu.RLock()
		on, inner, key := f.on[name], f.inner, f.key
		f.mu.RUnlock()
		q := r.URL.Query()
		// A wrong secret is refused and never locks anybody out: behind Docker
		// all callers look alike, and a lock would hit Sonarr.
		if !opens(q.Get("apikey"), keys[name]) {
			for other, secret := range keys {
				if other != name && opens(q.Get("apikey"), secret) {
					indexer.Refuse(w, "Wrong API key: this one belongs to the feed "+string(other)+". Take the one of "+string(name)+".")
					return
				}
			}
			indexer.Refuse(w, "Wrong API key. feed.show gives the right one.")
			return
		}
		if !on || inner == nil {
			indexer.Refuse(w, "This feed is off. Enter its address in Prowlarr under the settings, connections.")
			return
		}
		q.Set("apikey", key)
		again := r.Clone(r.Context())
		again.URL.RawQuery = q.Encode()
		inner.ServeHTTP(w, again)
	})
}

// opens compares a key with a feed's secret in constant time.
func opens(key, secret string) bool {
	return secret != "" && subtle.ConstantTimeCompare([]byte(key), []byte(secret)) == 1
}

// makeSecrets gives each feed that has none its secret.
func (f *feedDoor) makeSecrets(ctx context.Context) error {
	return f.db.Update(ctx, func(tx *bolttable.Tx) error {
		for _, name := range []FeedName{FeedNyaa, FeedAnimeBytes} {
			_, there, err := feedKeys.Get(tx.Read(), string(name))
			if err != nil {
				return err
			}
			if k := newFeedKey(); !there {
				if err := feedKeys.Put(tx, string(name), &k); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// newFeedKey makes a secret of at least 128 random bits.
func newFeedKey() feedKey { return feedKey{Secret: rand.Text(), Made: time.Now().UTC()} }

// Feed is what Sonarr, Radarr or Prowlarr need to read a feed.
type Feed struct {
	Name FeedName `json:"name"`
	// It is off until its tracker has an address in the settings.
	On bool `json:"on"`
	// The part after this app's address. For Sonarr as Torznab indexer: the
	// URL is http://<this app>:9118 with /nyaa or /ab, the API path is /api.
	Path string `json:"path"`
	// The API key of this feed. It opens nothing else here.
	Secret string    `json:"secret"`
	Made   time.Time `json:"made"`
}

// FeedList is both feeds.
type FeedList struct {
	Items []Feed `json:"items"`
}

type feedRef struct {
	Name FeedName `path:"name"`
}

func (a *App) feedCalls() []api.Call {
	return []api.Call{
		{
			Name: "feed.show", Method: http.MethodGet, Path: "/api/feeds", Needs: feedManage,
			About: "Shows the feeds for Sonarr, Radarr and Prowlarr, with their API keys.",
			Handle: api.Do(func(ctx context.Context, _ struct{}) (FeedList, error) {
				list := FeedList{Items: []Feed{}}
				err := a.db.View(ctx, func(r *bolttable.ReadTx) error {
					return each(r, feedKeys, func(name string, k *feedKey) { list.Items = append(list.Items, a.feed.show(FeedName(name), k)) })
				})
				return list, err
			}),
		},
		{
			Name: "feed.new_secret", Method: http.MethodPost, Path: "/api/feeds/{name}/secret", Needs: feedManage,
			About: "Gives a feed a new API key. The old one ends at once: whoever reads the feed needs the new one.",
			Handle: api.Do(func(ctx context.Context, in feedRef) (Feed, error) {
				k := newFeedKey()
				err := a.db.Update(ctx, func(tx *bolttable.Tx) error { return feedKeys.Put(tx, string(in.Name), &k) })
				return a.feed.show(in.Name, &k), err
			}),
		},
	}
}

func (f *feedDoor) show(name FeedName, k *feedKey) Feed {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return Feed{Name: name, On: f.on[name], Path: "/" + string(name) + "/api", Secret: k.Secret, Made: k.Made}
}
