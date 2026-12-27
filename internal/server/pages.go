package server

import (
	"bytes"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// errCursorOtherOpen refuses a cursor sealed under another store open: the
// store's change sequence starts again from a restored file, so a place
// read under another open names other rows.
var errCursorOtherOpen = &httpwire.Error{Code: wire.CodeCursorInvalid, Message: "the cursor was read before the store was last opened"}

// placeOf is the place a List call's cursor sealed, nil on the first page,
// refused cursor_invalid when the cursor was sealed under another open.
func (rd *Reads) placeOf(position []byte) ([]byte, error) {
	if position == nil {
		return nil, nil
	}
	place, ok := bytes.CutPrefix(position, []byte(openToken(rd.Store.Epoch())))
	if !ok {
		return nil, errCursorOtherOpen
	}
	return place, nil
}

// sealPlace is the cursor seal answers for place under the store's open,
// empty for a nil place.
func (rd *Reads) sealPlace(seal func([]byte) (string, error), place []byte) (string, error) {
	if place == nil {
		return "", nil
	}
	return seal(append([]byte(openToken(rd.Store.Epoch())), place...))
}
