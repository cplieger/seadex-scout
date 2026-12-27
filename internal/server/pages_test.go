package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestPlaceOfOtherOpen: a cursor's place opens only under the store open
// it was sealed in, the shape a cursor kept across a restore has.
func TestPlaceOfOtherOpen(t *testing.T) {
	f := newReadsFixture(t)
	token := openToken(f.rd.Store.Epoch())
	if place, err := f.rd.placeOf([]byte(token + "3.grab.1")); err != nil || string(place) != "3.grab.1" {
		t.Errorf("this open's place = %q, %v; want 3.grab.1", place, err)
	}
	other := strings.Repeat("0", len(token))
	if other == token {
		other = strings.Repeat("1", len(token))
	}
	_, err := f.rd.placeOf([]byte(other + "3.grab.1"))
	var refusal *httpwire.Error
	if !errors.As(err, &refusal) || refusal.Code != wire.CodeCursorInvalid {
		t.Errorf("another open's place = %v, want cursor_invalid", err)
	}
	if place, err := f.rd.placeOf(nil); place != nil || err != nil {
		t.Errorf("the first page's place = %q, %v; want none", place, err)
	}
}
