package wire

import "github.com/cplieger/go/jsonx"

// FeedKeyID is a feed key's id in a path.
type FeedKeyID int64

// Range bounds a FeedKeyID for the generated decoder and the server's
// binder: key ids start at 1.
func (FeedKeyID) Range() (lo, hi int64) { return 1, jsonx.MaxSafeInteger }

// FeedKeyParams is PATCH and DELETE /api/v1/feed/keys/{id}'s path.
type FeedKeyParams struct {
	ID FeedKeyID `json:"id"`
}

// FeedKeyName is POST /api/v1/feed/keys's and PATCH /api/v1/feed/keys/{id}'s
// body: the name the owner gives the key.
type FeedKeyName struct {
	Name string `json:"name"`
}

// FeedKeyCreated answers POST /api/v1/feed/keys: the stored key and the key
// itself, which no later answer carries.
type FeedKeyCreated struct {
	Key string `json:"key"`
	FeedKey
}
