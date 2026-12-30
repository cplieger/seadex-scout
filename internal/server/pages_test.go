package server

import (
	"net/http"
	"testing"

	"github.com/cplieger/seadex-scout/internal/wire"
)

// otherOpen is a store under another open's epoch, as after a restart or a
// restore.
type otherOpen struct{ Store }

func (otherOpen) Epoch() string { return "another open" }

// TestCursorOfAnotherOpen: a cursor opens only under the store's open it was
// made in, since a restored store counts its changes from the start again.
func TestCursorOfAnotherOpen(t *testing.T) {
	f := newReadsFixture(t)
	seedCopies(t, f, []libCopy{upgrade(1, "Alpha"), upgrade(2, "Bravo")})
	var first wire.Library
	if w := f.get(t, "/api/library?limit=1", &first); w.Code != http.StatusOK || first.NextCursor == "" {
		t.Fatalf("the first page = %d with cursor %q", w.Code, first.NextCursor)
	}
	next := "/api/library?limit=1&cursor=" + first.NextCursor
	if w := f.get(t, next, nil); w.Code != http.StatusOK {
		t.Errorf("the next page = %d %s, want 200", w.Code, w.Body)
	}
	f.rd.Store = otherOpen{f.rd.Store}
	w := f.get(t, next, nil)
	if env := decodeEnvelope(t, w.Body); w.Code != http.StatusBadRequest || env.Code != wire.CodeCursorInvalid {
		t.Errorf("the cursor under another open = %d %s, want 400 cursor_invalid", w.Code, env.Code)
	}
}
