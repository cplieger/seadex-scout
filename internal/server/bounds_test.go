package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The tops of the request-side integer domains: an AniList id is a GraphQL
// Int (32 bits), and a store sequence or row id is held to the integers a
// JavaScript number carries exactly.
const (
	topALID = 1<<31 - 1
	topSafe = jsonx.MaxSafeInteger
)

// boundCase is one request integer: the request with %d where the value
// goes, the domain's top, and the field the decoder's refusal names, ""
// for a path value.
type boundCase struct {
	method, target, body, ifMatch, field string
	top                                  int64
}

var boundCases = map[string]boundCase{
	"entries.get path al_id":      {method: http.MethodGet, target: "/api/v1/entries/%d", top: topALID},
	"passes.cancel path id":       {method: http.MethodDelete, target: "/api/v1/passes/%d", top: topSafe},
	"feed_keys.revoke path id":    {method: http.MethodDelete, target: "/api/v1/feed/keys/%d", top: topSafe},
	"overrides.save path al_id":   {method: http.MethodPut, target: "/api/v1/overrides/%d", body: `{"record":{}}`, ifMatch: `"0"`, top: topALID},
	"dismissals.set path al_id":   {method: http.MethodPut, target: "/api/v1/triage/dismissals/%d/sonarr", body: `{"release_key":"0123456789abcdef0123456789abcdef"}`, top: topALID},
	"activity.list query entry":   {method: http.MethodGet, target: "/api/v1/activity?entry=%d", field: "entry", top: topALID},
	"dismissals.bulk_clear al_id": {method: http.MethodPost, target: "/api/v1/triage/dismissals/restore", body: `{"items":[{"arr":"sonarr","al_id":%d}]}`, field: "items[0].al_id", top: topALID},
	"last_seen.set body seq":      {method: http.MethodPut, target: "/api/v1/me/last-seen", body: `{"seq":%d}`, field: "seq", top: topSafe},
	"last_seen.undo body undo_of": {method: http.MethodPost, target: "/api/v1/me/last-seen/undo", body: `{"undo_of":%d}`, field: "undo_of", top: topSafe},
	"dismissals.bulk_set body al_id": {
		method: http.MethodPost, target: "/api/v1/triage/dismissals",
		body:  `{"items":[{"release_key":"0123456789abcdef0123456789abcdef","arr":"sonarr","al_id":%d}]}`,
		field: "items[0].al_id", top: topALID,
	},
	"settings.save body key_id": {
		method: http.MethodPut, target: "/api/v1/settings/indexer", ifMatch: `"0"`,
		body: `{"indexer":{"nyaa_torznab_url":"","ab_torznab_url":"",` +
			`"expected_callers":[{"arr":"sonarr","route":"nyaa","key_id":%d,"env_key":false}]}}`,
		field: "indexer.expected_callers[0].key_id", top: topSafe,
	},
}

// The decoder's refusals of a value outside its type's range.
const (
	codeInvalidPath errcode.Code = "invalid_path"
	codeInvalidBody errcode.Code = "invalid_body"
)

// TestRequestIntegerBounds serves each request integer at its domain's top
// and one past it: the top passes the decoder, and one past answers its
// refusal, naming the field, before the handler runs.
func TestRequestIntegerBounds(t *testing.T) {
	f := newReadsFixture(t)
	for name, c := range boundCases {
		t.Run(name, func(t *testing.T) {
			if env, refused := serveAt(t, f, &c, c.top); refused {
				t.Errorf("at %d: refused %s %+v", c.top, env.Code, env.Fields)
			}
			env, refused := serveAt(t, f, &c, c.top+1)
			want := codeInvalidPath
			switch {
			case strings.Contains(c.target, "?"):
				want = wire.CodeBadQuery
			case c.field != "":
				want = codeInvalidBody
			}
			switch {
			case !refused:
				t.Errorf("at %d: %s passed the decoder, want %s", c.top+1, env.Code, want)
			case env.Code != want:
				t.Errorf("at %d: %s, want %s", c.top+1, env.Code, want)
			case c.field != "" && (len(env.Fields) != 1 || env.Fields[0].Path != c.field):
				t.Errorf("at %d: fields %+v, want %s alone", c.top+1, env.Fields, c.field)
			}
		})
	}
}

// serveAt serves c with n as its value as the owner, and reports the
// answer and whether the decoder refused it.
func serveAt(t *testing.T, f *readsFixture, c *boundCase, n int64) (env httpwire.Envelope, refused bool) {
	t.Helper()
	fill := func(s string) string { return strings.Replace(s, "%d", strconv.FormatInt(n, 10), 1) }
	r := httptest.NewRequest(c.method, fill(c.target), strings.NewReader(fill(c.body)))
	r.Host = "192.0.2.10:9118"
	if c.body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if c.ifMatch != "" {
		r.Header.Set("If-Match", c.ifMatch)
	}
	w := f.serve(t, r)
	if w.Code < http.StatusBadRequest {
		return httpwire.Envelope{}, false
	}
	env = decodeEnvelope(t, w.Body)
	switch env.Code {
	case codeInvalidPath, codeInvalidBody, wire.CodeBadQuery, wire.CodeBadBody:
		refused = true
	default:
	}
	return env, refused
}
