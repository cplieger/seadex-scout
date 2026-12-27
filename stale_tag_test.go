package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// taggedAnswer is the version and tag a part read or save answers.
type taggedAnswer struct {
	Version wire.RowVersion `json:"version"`
	Tag     string          `json:"tag"`
}

func tagOf(t *testing.T, what string, w *httptest.ResponseRecorder) taggedAnswer {
	t.Helper()
	var a taggedAnswer
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &a) != nil {
		t.Fatalf("%s = %d %s, want 200", what, w.Code, w.Body)
	}
	open, rev, ok := strings.Cut(a.Tag, ".")
	if !ok || open == "" || rev != strconv.FormatInt(int64(a.Version), 10) {
		t.Fatalf("%s tag %q, want <open token>.%d", what, a.Tag, a.Version)
	}
	return a
}

// TestStaleTag: a settings save names the tag its read answered, the
// store's open token and the part's version, so a tag from an older
// version or from another open of the store is refused 412 stale_version
// and a save naming none 428 if_match_required, each writing nothing.
func TestStaleTag(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	save := func(e settingsEdit, tag *string, body string) *httptest.ResponseRecorder {
		var hdr http.Header
		if tag != nil {
			hdr = http.Header{"If-Match": {strconv.Quote(*tag)}}
		}
		return p.gated(t, owner, http.MethodPut, e.target, []byte(body), hdr)
	}
	for _, e := range settingsEdits(up) {
		t.Run(string(e.name), func(t *testing.T) {
			read := p.gated(t, owner, http.MethodGet, "/api/v1/settings/"+string(e.name), nil, nil)
			before := tagOf(t, "the read", read)
			part := decodeAnswer[wire.Settings](t, "the read", read, http.StatusOK)
			body := e.body(t, &part.PartSettings)
			saved := tagOf(t, "the save at the read's tag", save(e, &before.Tag, body))
			if saved.Tag == before.Tag {
				t.Fatalf("the save answered the read's tag %q, want a new one", saved.Tag)
			}
			open, _, _ := strings.Cut(saved.Tag, ".")
			other := strings.Repeat("0", len(open)) + "." + strconv.FormatInt(int64(saved.Version), 10)
			if other == saved.Tag {
				other = strings.Repeat("1", len(open)) + "." + strconv.FormatInt(int64(saved.Version), 10)
			}
			for _, c := range []struct {
				what   string
				tag    *string
				status int
				code   errcode.Code
			}{
				{"an older version's tag", &before.Tag, http.StatusPreconditionFailed, wire.CodeStaleVersion},
				{"the version under another open token", &other, http.StatusPreconditionFailed, wire.CodeStaleVersion},
				{"no If-Match", nil, http.StatusPreconditionRequired, "if_match_required"},
			} {
				wantRouteError(t, c.what, save(e, c.tag, body), c.status, c.code)
				after := tagOf(t, "the read after "+c.what, p.gated(t, owner, http.MethodGet, "/api/v1/settings/"+string(e.name), nil, nil))
				if after != saved {
					t.Errorf("after %s the part is at %+v, want %+v", c.what, after, saved)
				}
			}
		})
	}
}
