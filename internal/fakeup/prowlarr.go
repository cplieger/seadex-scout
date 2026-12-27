//go:build functional || seadex_scout_e2e

package fakeup

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
)

// Prowlarr fakes Prowlarr's per-indexer Torznab endpoint, /{id}/api, which
// the indexer's Torznab URLs name: t=caps answers the capabilities, any
// other request a feed of no items.
type Prowlarr struct{ fake[ProwlarrState] }

// ProwlarrState is what every indexer id of the Prowlarr fake answers.
type ProwlarrState struct {
	// APIKey, when set, is the one key accepted, as X-Api-Key or apikey;
	// any other request is 401.
	APIKey string `json:"apiKey,omitempty"`
	// Status, when non-zero, answers every Torznab request with it.
	Status int `json:"status,omitempty"`
}

var prowlarrPath = regexp.MustCompile(`^/\d+/api$`)

// The documents Prowlarr answers, trimmed to what the indexer reads.
const (
	prowlarrCaps = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<caps><server title="Prowlarr"/><limits default="100" max="100"/>` +
		`<searching><search available="yes" supportedParams="q"/>` +
		`<tv-search available="yes" supportedParams="q,season,ep"/>` +
		`<movie-search available="yes" supportedParams="q"/></searching>` +
		`<categories><category id="2000" name="Movies"/>` +
		`<category id="5000" name="TV"><subcat id="5070" name="TV/Anime"/></category></categories></caps>`
	prowlarrEmptyFeed = `<?xml version="1.0" encoding="UTF-8"?>` +
		`<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Prowlarr</title></channel></rss>`
)

func newProwlarr() *Prowlarr {
	f := &Prowlarr{}
	f.srv = httptest.NewServer(f.handler(serveProwlarr))
	return f
}

func serveProwlarr(w http.ResponseWriter, r *http.Request, s *ProwlarrState) {
	switch {
	case !prowlarrPath.MatchString(r.URL.Path):
		http.NotFound(w, r)
		return
	case s.Status != 0:
		http.Error(w, "prowlarr fake failure", s.Status)
		return
	case s.APIKey != "" && r.Header.Get(headerAPIKey) != s.APIKey && r.URL.Query().Get("apikey") != s.APIKey:
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	doc := prowlarrEmptyFeed
	if strings.EqualFold(r.URL.Query().Get("t"), "caps") {
		doc = prowlarrCaps
	}
	_, _ = w.Write([]byte(doc))
}
