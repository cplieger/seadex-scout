// Package maptest publishes animap releases the way GitHub serves them, for
// the tests of every package that loads the map through mapping.Loader.
package maptest

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cplieger/animap/mapread"
)

// Version is the format version the dataset publishes, which Document
// writes.
const Version = 2

// publisher is the account mapread requires to have made a release and
// uploaded its assets.
const publisher = "github-actions[bot]"

// Document wraps anime and entries in a valid version 2 document, each table
// sorted as the format requires.
func Document(anime []mapread.Anime, entries []mapread.Entry) *mapread.Document {
	anime, entries = slices.Clone(anime), slices.Clone(entries)
	slices.SortFunc(anime, func(a, b mapread.Anime) int { return cmp.Compare(a.AniDBID, b.AniDBID) })
	slices.SortFunc(entries, func(a, b mapread.Entry) int { return cmp.Compare(a.AniListID, b.AniListID) })
	if anime == nil {
		anime = []mapread.Anime{}
	}
	if entries == nil {
		entries = []mapread.Entry{}
	}
	return &mapread.Document{
		Version:     Version,
		GeneratedAt: "2026-10-17T00:00:00Z",
		Sources:     mapread.Sources{Mapping: mapread.MappingSource{Revision: "r"}, AniDB: mapread.AniDBSource{TitlesDump: "2026-10-17"}},
		Attribution: mapread.Attribution{License: "ODbL-1.0", LicenseURL: "u", ContentsLicense: "DbCL-1.0", ContentsLicenseURL: "u", Notice: "n"},
		Anime:       anime,
		Entries:     entries,
	}
}

// Encode is doc's animap.json.
func Encode(t testing.TB, doc *mapread.Document) []byte {
	t.Helper()
	b, err := mapread.Encode(doc)
	if err != nil {
		t.Fatalf("mapread.Encode: %v", err)
	}
	return b
}

// Sidecar is body's animap.json.sha256.
func Sidecar(body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte(hex.EncodeToString(sum[:]) + "  animap.json\n")
}

// RecordPath is the path of repo's release record for tag under a
// mapread.Source's Base.
func RecordPath(repo, tag string) string { return "/api/v3/repos/" + repo + "/releases/tags/" + tag }

// Record is the release record mapread reads before a download: tag, made by
// animap's release workflow, listing animap.json with body's digest and its
// sidecar.
func Record(tag string, body []byte) []byte {
	sum := sha256.Sum256(body)
	type login struct {
		Login string `json:"login"`
	}
	type asset struct {
		Uploader login  `json:"uploader"`
		Name     string `json:"name"`
		Digest   string `json:"digest,omitempty"`
	}
	// A struct of strings always encodes.
	b, _ := json.Marshal(struct {
		Author  login   `json:"author"`
		TagName string  `json:"tag_name"`
		Assets  []asset `json:"assets"`
	}{
		Author:  login{publisher},
		TagName: tag,
		Assets: []asset{
			{Uploader: login{publisher}, Name: mapread.AssetName, Digest: "sha256:" + hex.EncodeToString(sum[:])},
			{Uploader: login{publisher}, Name: mapread.SidecarName},
		},
	})
	return b
}

// Serve publishes body as repo's latest release, tag, on a TLS host, and
// returns a client and a source that reach it.
func Serve(t testing.TB, repo, tag string, body []byte) (*http.Client, mapread.Source) {
	t.Helper()
	prefix := "/" + repo + "/releases/"
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case prefix + "latest":
			w.Header().Set("Location", srv.URL+prefix+"tag/"+tag)
			w.WriteHeader(http.StatusFound)
		case RecordPath(repo, tag):
			_, _ = w.Write(Record(tag, body))
		case prefix + "download/" + tag + "/" + mapread.SidecarName:
			_, _ = w.Write(Sidecar(body))
		case prefix + "download/" + tag + "/" + mapread.AssetName:
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Client(), mapread.Source{Repo: repo, Base: srv.URL}
}
