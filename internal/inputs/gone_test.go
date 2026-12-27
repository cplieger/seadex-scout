package inputs

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// urlIdentity keys a torrent by its URL alone, which is enough for Gone's own
// rules; the feed's identity forms are the indexer's.
func urlIdentity(t *seadex.Torrent) []string {
	if t.URL == "" {
		return nil
	}
	return []string{"url:" + t.URL, "tracker:" + t.Tracker + ":" + t.URL}
}

func TestGone(t *testing.T) {
	entries := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{{Tracker: "Nyaa", URL: "a"}, {Tracker: "Nyaa", URL: "b"}}},
		{AniListID: 2, Torrents: []seadex.Torrent{{Tracker: "AB", URL: "c"}, {Tracker: "AB"}}},
		{AniListID: 3},
	}
	g := GoneFrom(entries, urlIdentity)

	for _, id := range []string{"url:a", "url:b", "url:c", "tracker:Nyaa:a", "tracker:AB:c"} {
		if g.Has(id) {
			t.Errorf("Has(%q) = true for a release the fetch lists", id)
		}
	}
	for _, id := range []string{"url:d", "tracker:AB:a", ""} {
		if !g.Has(id) {
			t.Errorf("Has(%q) = false for a release the fetch lists in no entry", id)
		}
	}

	t.Run("an empty completed fetch lists nothing", func(t *testing.T) {
		if !GoneFrom(nil, urlIdentity).Has("url:a") {
			t.Error("Has = false after a completed fetch that lists no entry")
		}
	})

	t.Run("the zero value reports nothing gone", func(t *testing.T) {
		var zero Gone
		for _, id := range []string{"url:a", "url:d", ""} {
			if zero.Has(id) {
				t.Errorf("zero Gone: Has(%q) = true; a publish without a completed fetch must prune nothing", id)
			}
		}
	})
}
