package server

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// codeCrossOriginRefused is go/httpserver's CrossOrigin refusal, which the
// API answers to a write from another origin carrying the session cookie.
const codeCrossOriginRefused errcode.Code = "cross_origin_refused"

// codeIfMatchInvalid is httpwire's refusal of an If-Match that is not one
// quoted tag.
const codeIfMatchInvalid errcode.Code = "if_match_invalid"

// wireVersion is the Wire-Version the shipped client sends: the committed
// document's.
var wireVersion = httpwire.WireVersion(wirespec.ProductDocument())

func decodeEnvelope(t *testing.T, body io.Reader) httpwire.Envelope {
	t.Helper()
	b, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	env, err := httpwire.DecodeEnvelope(b)
	if err != nil {
		t.Fatalf("answer %q is not the error envelope: %v", b, err)
	}
	return env
}

func TestUnknownAndWrongMethod(t *testing.T) {
	s, _ := testServer(t, &Config{})
	for _, target := range []string{wirespec.Prefix + "/no-such-route", "/api/no-such-route", "/api/v2/library"} {
		t.Run("unknown path "+target, func(t *testing.T) {
			w := serve(s.Handler(), http.MethodGet, "192.0.2.10:9118", target, nil)
			env := decodeEnvelope(t, w.Body)
			if w.Code != http.StatusNotFound || env.Code != wire.CodeNotFound {
				t.Errorf("GET %s = %d %s, want 404 not_found", target, w.Code, env.Code)
			}
		})
	}
	t.Run("method the table lacks", func(t *testing.T) {
		w := serve(s.Handler(), http.MethodDelete, "192.0.2.10:9118", wirespec.Prefix+"/openapi.json", nil)
		env := decodeEnvelope(t, w.Body)
		if w.Code != http.StatusMethodNotAllowed || env.Code != wire.CodeMethodNotAllowed {
			t.Errorf("DELETE /api/v1/openapi.json = %d %s, want 405 method_not_allowed", w.Code, env.Code)
		}
		if got := w.Header().Get("Allow"); got != "GET, HEAD" {
			t.Errorf("Allow = %q, want GET, HEAD", got)
		}
	})
}

func TestOpenAPIServedByteForByte(t *testing.T) {
	s, _ := testServer(t, &Config{})
	w := serve(s.Handler(), http.MethodGet, "192.0.2.10:9118", wirespec.Prefix+"/openapi.json", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/openapi.json = %d", w.Code)
	}
	if !bytes.Equal(w.Body.Bytes(), wirespec.ProductDocument()) {
		t.Error("the served document differs from the committed one")
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := w.Header().Get("Wire-Version"); got != wireVersion {
		t.Errorf("Wire-Version = %q, want the document's %q", got, wireVersion)
	}
}

// TestEveryAPIAnswerLinksItsDocument: the bootstrap read, a refusal and a
// 404 under the prefix all name the document (RFC 8631 service-desc).
func TestEveryAPIAnswerLinksItsDocument(t *testing.T) {
	s, _ := testServer(t, &Config{Auth: mustCredentials(t).tree()})
	for _, target := range []string{wirespec.Prefix + "/bootstrap", wirespec.Prefix + "/library", wirespec.Prefix + "/no-such-route"} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Host = "192.0.2.10:9118"
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if got := w.Header().Values("Link"); !slices.Equal(got, []string{serviceDescLink}) {
			t.Errorf("GET %s (%d) Link = %q, want only %q", target, w.Code, got, serviceDescLink)
		}
	}
}

// serviceDescLink is the Link value httpwire writes on every product answer.
const serviceDescLink = `</api/v1/openapi.json>; rel="service-desc"; type="application/json"`
