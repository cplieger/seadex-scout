package indexer

import (
	"github.com/cplieger/bolttable"
)

// Grabbed is what an arr's grabbed history record says of its release.
type Grabbed struct {
	GUID    string
	InfoURL string
	Title   string
	Sonarr  bool
}

// GrabItem is the feed.items key of the release g names when the arr took
// it from this feed, "" otherwise. The guid must be the item's, or on
// Sonarr its twin's, and the record must carry a mark only this feed
// serves: the twin's guid, or the item's SeaDex entry page as its info URL,
// which the RSS item's comments link sets. A record with no guid matches by
// that entry page and the title served.
func (t *Tables) GrabItem(r *bolttable.ReadTx, g *Grabbed) (string, error) {
	if g.GUID == "" {
		return t.grabItemByTitle(r, g)
	}
	key := trackerKeyFromURL(g.GUID)
	if key == "" {
		return "", nil
	}
	row, found, err := t.items.Get(r, []byte(key))
	if err != nil || !found {
		return "", err
	}
	twin := g.Sonarr && row.SonarrGUID != "" && g.GUID == row.SonarrGUID
	if twin || (g.GUID == row.GUID && row.InfoURL != "" && g.InfoURL == row.InfoURL) {
		return key, nil
	}
	return "", nil
}

func (t *Tables) grabItemByTitle(r *bolttable.ReadTx, g *Grabbed) (string, error) {
	if g.InfoURL == "" || g.Title == "" {
		return "", nil
	}
	var key string
	err := t.items.Scan(r, bolttable.Range{}, func(k []byte, row *itemRow) (bool, error) {
		if row.InfoURL == g.InfoURL && (row.Title == g.Title || (g.Sonarr && row.SonarrTitle == g.Title)) {
			key = string(k)
			return false, nil
		}
		return true, nil
	})
	return key, err
}
