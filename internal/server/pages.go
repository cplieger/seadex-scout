package server

import "github.com/cplieger/go/httpwire"

// openPlace is the place c's cursor names and the way it reads, nil on the
// first page. A cursor is bound to the store's open: the change sequence
// starts again from a restored file, so a place read under another open names
// other rows.
func openPlace[P, Q, B, H any](rd *Reads, c *httpwire.Call[P, Q, B, H]) (place []byte, backward bool, err error) {
	return c.OpenCursor([]byte(rd.Store.Opening()))
}

// sealPlace is the cursor seal answers for place, empty for a nil place.
func sealPlace(seal func([]byte) (string, error), place []byte) (string, error) {
	if place == nil {
		return "", nil
	}
	return seal(place)
}
