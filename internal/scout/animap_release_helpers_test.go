package scout

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

const animapTestTag = "v2026.10.17"

// animapRelease serves body as the latest animap release of a GitHub-shaped
// TLS host, or answers releases/latest with latestStatus when it is not 0,
// and returns a client and source that reach it.
func animapRelease(t *testing.T, latestStatus int, body []byte) (*http.Client, mapread.Source) {
	t.Helper()
	sum := sha256.Sum256(body)
	prefix := "/" + mapping.DefaultRepo + "/releases/"
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case prefix + "latest":
			if latestStatus != 0 {
				http.Error(w, "boom", latestStatus)
				return
			}
			w.Header().Set("Location", srv.URL+prefix+"tag/"+animapTestTag)
			w.WriteHeader(http.StatusFound)
		case "/api/v3/repos/" + mapping.DefaultRepo + "/releases/tags/" + animapTestTag:
			_, _ = w.Write(animapRecord(animapTestTag, body))
		case prefix + "download/" + animapTestTag + "/animap.json.sha256":
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  animap.json\n"))
		case prefix + "download/" + animapTestTag + "/animap.json":
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Client(), mapread.Source{Repo: mapping.DefaultRepo, Base: srv.URL}
}

// noSource is the source of a loader whose client never reaches a network.
var noSource = mapread.Source{Repo: mapping.DefaultRepo}

// animapRecord is tag's release record as mapread reads it: created by
// github-actions[bot], which uploaded animap.json, of body's digest, and its
// sidecar.
func animapRecord(tag string, body []byte) []byte {
	const bot = `{"login":"github-actions[bot]"}`
	return fmt.Appendf(nil, `{"tag_name":%q,"author":%s,"assets":[{"name":"animap.json","uploader":%s,"digest":"sha256:%x"},`+
		`{"name":"animap.json.sha256","uploader":%s}]}`, tag, bot, bot, sha256.Sum256(body), bot)
}
