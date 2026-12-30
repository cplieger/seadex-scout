package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/go/core/errcode"
)

// refusal is what testResponder writes, so a test can tell its answer from
// any envelope the package might write itself.
type refusal struct {
	Responder string `json:"responder"`
	Code      string `json:"code"`
}

const responderName = "build.go's responder"

func testResponder(w http.ResponseWriter, _ *http.Request, status int, code errcode.Code, _ string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(refusal{Responder: responderName, Code: string(code)})
}

func wantResponderRefusal(t *testing.T, where string, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var got refusal
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Responder != responderName {
		t.Errorf("%s = %d %q, not the passed responder's answer", where, w.Code, w.Body)
		return
	}
	if w.Code != status || got.Code != code {
		t.Errorf("%s = %d %s, want %d %s", where, w.Code, got.Code, status, code)
	}
}
