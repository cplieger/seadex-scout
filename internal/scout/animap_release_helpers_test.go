package scout

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/mapping/maptest"
)

const animapTestTag = "v2026.10.17"

// seriesDocument is an animap.json whose entries are AniList ids, each all
// of an anime of the same AniDB id on TVDB series id*100, its one episode
// with nothing stated.
func seriesDocument(t *testing.T, ids ...int) []byte {
	t.Helper()
	anime := make([]mapread.Anime, 0, len(ids))
	entries := make([]mapread.Entry, 0, len(ids))
	for _, id := range ids {
		anime = append(anime, mapread.Anime{
			AniDBID: id, TVDBID: id * 100, Last: mapread.Last{Regular: 1},
			Episodes: []mapread.Run{{Kind: mapread.Regular, Start: 1, End: 1}},
		})
		entries = append(entries, mapread.Entry{AniListID: id, Parts: []mapread.Part{{AniDBID: id, Kind: mapread.Regular}}})
	}
	return maptest.Encode(t, maptest.Document(anime, entries))
}

// animapRelease serves body as the latest animap release of a GitHub-shaped
// TLS host, or answers every request with latestStatus when it is not 0, and
// returns a client and source that reach it.
func animapRelease(t *testing.T, latestStatus int, body []byte) (*http.Client, mapread.Source) {
	t.Helper()
	if latestStatus == 0 {
		return maptest.Serve(t, mapping.DefaultRepo, animapTestTag, body)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", latestStatus)
	}))
	t.Cleanup(srv.Close)
	return srv.Client(), mapread.Source{Repo: mapping.DefaultRepo, Base: srv.URL}
}

// noSource is the source of a loader whose client never reaches a network.
var noSource = mapread.Source{Repo: mapping.DefaultRepo}
