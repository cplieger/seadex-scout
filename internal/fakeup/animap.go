//go:build functional || seadex_scout_e2e

package fakeup

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/seadex-scout/internal/mapping"
)

// Animap fakes the animap release host: a GitHub-shaped releases/latest
// redirect to the release's tag, the tag's release record on the API, and
// the tag's animap.json asset with its .sha256 sidecar. It serves HTTPS, as
// mapread requires of its source.
type Animap struct{ fake[AnimapState] }

// AnimapState is the release the Animap fake serves.
type AnimapState struct {
	// Document is the release's animap.json. Its header fields are filled
	// in when unset, and nil serves a document with no anime and no entry.
	Document *mapread.Document `json:"document,omitempty"`
	// Tag is the release's tag; "" is [DefaultAnimapTag].
	Tag string `json:"tag,omitempty"`
	// Status, when non-zero, answers the latest-release lookup with it.
	Status int `json:"status,omitempty"`
}

// DefaultAnimapTag is the tag a state with no Tag is served as.
const DefaultAnimapTag = "v2026.10.17"

func newAnimap() *Animap {
	f := &Animap{}
	f.srv = httptest.NewTLSServer(f.handler(serveAnimap))
	return f
}

// CertPEM is the PEM certificate the fake's TLS listener presents, for a
// client in another process to trust.
func (f *Animap) CertPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
}

// Client is an HTTP client that trusts the fake's certificate.
func (f *Animap) Client() *http.Client { return f.srv.Client() }

func serveAnimap(w http.ResponseWriter, r *http.Request, s *AnimapState) {
	tag := cmp.Or(s.Tag, DefaultAnimapTag)
	prefix := "/" + mapping.DefaultRepo + "/releases/"
	asset := prefix + "download/" + tag + "/animap.json"
	switch r.URL.Path {
	case prefix + "latest":
		if s.Status != 0 {
			http.Error(w, "animap fake failure", s.Status)
			return
		}
		w.Header().Set("Location", "https://"+r.Host+prefix+"tag/"+tag)
		w.WriteHeader(http.StatusFound)
	case "/api/v3/repos/" + mapping.DefaultRepo + "/releases/tags/" + tag, asset, asset + ".sha256":
		body, err := mapread.Encode(withHeader(s.Document))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		switch sum := sha256.Sum256(body); r.URL.Path {
		case asset:
			_, _ = w.Write(body)
		case asset + ".sha256":
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  animap.json\n"))
		default:
			_, _ = w.Write(animapRecord(tag, body))
		}
	default:
		http.NotFound(w, r)
	}
}

// withHeader is doc with the header fields mapread.Decode requires filled
// in where doc leaves them unset.
func withHeader(doc *mapread.Document) *mapread.Document {
	var d mapread.Document
	if doc != nil {
		d = *doc
	}
	d.Version = 2 // the format animap publishes
	d.GeneratedAt = cmp.Or(d.GeneratedAt, "2026-10-17T00:00:00Z")
	if d.Sources == (mapread.Sources{}) {
		d.Sources = mapread.Sources{
			Mapping: mapread.MappingSource{Revision: "fakeup"},
			AniDB:   mapread.AniDBSource{TitlesDump: "2026-10-17"},
		}
	}
	if d.Attribution == (mapread.Attribution{}) {
		d.Attribution = mapread.Attribution{
			License: "ODbL-1.0", LicenseURL: "https://example.com/odbl",
			ContentsLicense: "DbCL-1.0", ContentsLicenseURL: "https://example.com/dbcl",
			Notice: "synthetic test data",
		}
	}
	if d.Anime == nil {
		d.Anime = []mapread.Anime{}
	}
	if d.Entries == nil {
		d.Entries = []mapread.Entry{}
	}
	return &d
}

// animapRecord is tag's release record as mapread reads it: created by
// github-actions[bot], which uploaded animap.json, of body's digest, and its
// sidecar.
func animapRecord(tag string, body []byte) []byte {
	const bot = `{"login":"github-actions[bot]"}`
	return fmt.Appendf(nil, `{"tag_name":%q,"author":%s,"assets":[{"name":"animap.json","uploader":%s,"digest":"sha256:%x"},`+
		`{"name":"animap.json.sha256","uploader":%s}]}`, tag, bot, bot, sha256.Sum256(body), bot)
}
