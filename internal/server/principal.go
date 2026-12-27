package server

import (
	"context"
	"strconv"

	"github.com/cplieger/access"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/store"
)

// principalFrom is access's principal the guard admitted ctx's request as:
// Recheck takes it, and its SessionID, KeyID and AbsoluteDeadline name and
// bound the credential. A public row's is the zero Principal.
func principalFrom(ctx context.Context) access.Principal {
	ap, _ := httpwire.PrincipalOf(ctx).Ext().(access.Principal)
	return ap
}

// actorOf is who ap's writes act for: owner for a browser session, the name
// of an API key, one line under the text bound, and key-<id> for a key keys
// cannot name; "" for no principal.
func actorOf(ctx context.Context, ap access.Principal, keys KeyLister) string { //nolint:gocritic // hugeParam: ap is the value Authenticate returned
	switch {
	case ap.IsSession():
		return store.ActorOwner
	case !ap.IsAPIKey():
		return ""
	}
	if keys != nil && ap.User != nil {
		listed, err := keys.ListAPIKeysByUserID(ctx, ap.User.ID)
		for i := range listed {
			if err == nil && listed[i].ID == ap.KeyID {
				return logattr.Text(listed[i].Label)
			}
		}
	}
	return "key-" + strconv.FormatInt(ap.KeyID, 10)
}

// userIDOf keys the admitted account's own rows, such as its seen mark; ""
// for no principal.
func userIDOf(ctx context.Context) string {
	ap := principalFrom(ctx)
	if ap.User == nil {
		return ""
	}
	return accounts.UserKey(ap.User.ID)
}

// KeyLister lists a user's API keys: the account store.
type KeyLister interface {
	ListAPIKeysByUserID(ctx context.Context, userID int64) ([]access.Key, error)
}
