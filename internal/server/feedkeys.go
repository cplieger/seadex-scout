package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// FeedKeyWriter commits the feed key writes, each in its own transaction.
// Each write ends by calling read with the written key's id in that
// transaction; an error from read aborts the write.
type FeedKeyWriter interface {
	// CreateFeedKey stores k, refused as feedkeys.Tables.Create refuses.
	CreateFeedKey(ctx context.Context, k *feedkeys.New, read FeedKeyRead) error
	// RenameFeedKey sets key id's name, refused as feedkeys.Tables.Rename
	// refuses.
	RenameFeedKey(ctx context.Context, id uint64, name string, read FeedKeyRead) error
	// RevokeFeedKey revokes key id and restarts what waits on it, refusing
	// an absent key with feedkeys.ErrNoKey; a revoked key stays as it is.
	RevokeFeedKey(ctx context.Context, id uint64, read FeedKeyRead) error
}

// FeedKeyRead reads key id inside the write that changed it.
type FeedKeyRead func(r *store.ReadTx, id uint64) error

// feedKeyPrefix starts every new feed key, so one is told apart from an API key on sight. One
// from before, with another beginning, goes on working: only its hash counts. feedKeyShown is
// how many characters after it the page shows.
const (
	feedKeyPrefix = "seadex_scout_feed_"
	feedKeyShown  = 4
)

// feedKeyRoutes are feed_keys.create, feed_keys.rename and feed_keys.delete.
type feedKeyRoutes struct {
	rd   *Reads
	keys FeedKeyWriter
}

func (fr *feedKeyRoutes) create(ctx context.Context, c httpwire.Call[none, none, wire.FeedKeyName, none]) (httpwire.Status[wire.FeedKeyCreated], error) {
	var out httpwire.Status[wire.FeedKeyCreated]
	g, err := access.GenerateAPIKey("") // whose own beginning is shorter
	if err != nil {
		return out, err
	}
	key := feedKeyPrefix + g.Plaintext.Reveal()
	var k feedkeys.Key
	err = fr.keys.CreateFeedKey(ctx, &feedkeys.New{
		Name: c.Body.Name, Prefix: key[:len(feedKeyPrefix)+feedKeyShown], Suffix: g.DisplaySuffix, Hash: []byte(access.APIKeyHash(key).Reveal()),
	}, readFeedKey(fr.rd.FeedKeys, &k))
	if err != nil {
		return out, err
	}
	out.Code, out.Location = http.StatusCreated, wirespec.Prefix+"/feed/keys/"+strconv.FormatUint(k.ID, 10)
	out.Body = wire.FeedKeyCreated{Key: key, FeedKey: projectFeedKey(&k, nil)}
	return out, nil
}

func (fr *feedKeyRoutes) rename(ctx context.Context, c httpwire.Call[wire.FeedKeyParams, none, wire.FeedKeyName, none]) (wire.FeedKey, error) {
	id := wire.ToStore(c.Params.ID)
	var k feedkeys.Key
	if err := fr.keys.RenameFeedKey(ctx, id, c.Body.Name, readFeedKey(fr.rd.FeedKeys, &k)); err != nil {
		return wire.FeedKey{}, err
	}
	return projectFeedKey(&k, fr.rd.Requests.LastUses()), nil
}

func (fr *feedKeyRoutes) revoke(ctx context.Context, c httpwire.Call[wire.FeedKeyParams, none, none, none]) (wire.FeedKey, error) {
	id := wire.ToStore(c.Params.ID)
	var k feedkeys.Key
	if err := fr.keys.RevokeFeedKey(ctx, id, readFeedKey(fr.rd.FeedKeys, &k)); err != nil {
		return wire.FeedKey{}, err
	}
	return projectFeedKey(&k, fr.rd.Requests.LastUses()), nil
}

// readFeedKey reads the written key into out, refusing an absent key with
// feedkeys.ErrNoKey.
func readFeedKey(keys *feedkeys.Tables, out *feedkeys.Key) FeedKeyRead {
	return func(r *store.ReadTx, id uint64) error {
		k, found, err := keys.Get(r, id)
		switch {
		case err != nil:
			return err
		case !found:
			return feedkeys.ErrNoKey
		}
		*out = k
		return nil
	}
}

// projectFeedKey is k on the wire, with its last use from used.
func projectFeedKey(k *feedkeys.Key, used map[uint64]time.Time) wire.FeedKey {
	w := wire.FeedKey{
		CreatedAt: k.CreatedAt, RevokedAt: timePtr(k.RevokedAt),
		Name: k.Name, Prefix: k.Prefix, Suffix: k.Suffix, ID: wire.FromStore[wire.FeedKeyID](k.ID),
	}
	if at, ok := used[k.ID]; ok {
		w.LastUsed = &at
	}
	return w
}
