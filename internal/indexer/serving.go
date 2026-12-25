package indexer

import (
	"context"
	"log/slog"
	"sync"

	"github.com/cplieger/bolttable/v2"
)

// served is the feed as requests read it: the last saved one, with the
// download links that are never stored.
type served struct {
	log       *slog.Logger
	abPasskey string

	mu    sync.RWMutex
	cur   curation
	snap  snapshot
	ready bool
}

// load takes the feed the store holds. Without a search index there is none:
// an answer from it would say that nothing is there.
func (c *served) load(ctx context.Context, db *bolttable.DB, m *Memory) error {
	var s snapshot
	err := db.View(ctx, func(r *bolttable.ReadTx) (err error) {
		s, err = m.load(r)
		return err
	})
	if err == nil && len(s.Owners) > 0 {
		c.publish(&s)
	}
	return err
}

// publish makes s the served feed.
func (c *served) publish(s *snapshot) {
	pub := *s
	pub.ABFeed = c.withLinks(approvedItems(s.ABFeed), upstreamAB)
	pub.NyaaFeed = c.withLinks(approvedItems(s.NyaaFeed), upstreamNyaa)
	cur := projectCuration(pub.Owners)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap, c.cur, c.ready = pub, cur, true
}

// unavailable reports that there is no feed yet.
func (c *served) unavailable() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.ready
}

// curation is the search index. Its maps are never changed once served.
func (c *served) curation() curation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cur
}

// feed is the items of one tracker's feed, the newest first.
func (c *served) feed(scope string) []journalItem {
	c.mu.RLock()
	defer c.mu.RUnlock()
	switch scope {
	case upstreamNyaa:
		return c.snap.NyaaFeed
	case upstreamAB:
		return c.snap.ABFeed
	}
	return nil
}

// withLinks gives each item its download link, made from the tracker's page
// it stands for. Without a usable passkey there are no AnimeBytes items.
func (c *served) withLinks(feed []journalItem, scope string) []journalItem {
	if scope == upstreamAB && unusableABPasskey(c.abPasskey) {
		return nil
	}
	out := make([]journalItem, 0, len(feed))
	for i := range feed {
		it := feed[i]
		link, ok := downloadURLForScope(scope, it.GUID, c.abPasskey)
		if !ok || !journalIdentityMatches(&it) {
			c.log.Warn("a feed item has no download link", "tracker", scope, "page", logParam(it.GUID))
			continue
		}
		it.DownloadURL = link
		out = append(out, it)
	}
	return out
}

// approvedItems are the items whose titles this build's checks approved; the
// next renewal decides the others anew.
func approvedItems(feed []journalItem) []journalItem {
	out := make([]journalItem, 0, len(feed))
	for i := range feed {
		if feed[i].TitlePolicy == titlePolicyVersion {
			out = append(out, feed[i])
		}
	}
	return out
}

// withheldItems counts the items approvedItems leaves out.
func withheldItems(feeds ...[]journalItem) int {
	n := 0
	for _, feed := range feeds {
		n += len(feed) - len(approvedItems(feed))
	}
	return n
}
