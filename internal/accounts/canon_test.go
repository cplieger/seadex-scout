package accounts

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("accounts.users", func(t *testing.T) { storetest.CanonicalProperty[userRow](t, nil) })
	t.Run("accounts.sessions", func(t *testing.T) { storetest.CanonicalProperty[sessionRow](t, nil) })
	t.Run("accounts.passkeys", func(t *testing.T) { storetest.CanonicalProperty[passkeyRow](t, nil) })
	t.Run("accounts.keys", func(t *testing.T) { storetest.CanonicalProperty[keyRow](t, nil) })
	t.Run("accounts.key_attributions", func(t *testing.T) { storetest.CanonicalProperty[attributionRow](t, nil) })
	t.Run("accounts.tokens", func(t *testing.T) { storetest.CanonicalProperty[tokenRow](t, nil) })
	t.Run("accounts.auth_failures", func(t *testing.T) { storetest.CanonicalProperty[failureRow](t, nil) })
	t.Run("accounts.secrets", func(t *testing.T) { storetest.CanonicalProperty[secretsRow](t, nil) })
	t.Run("security.log", func(t *testing.T) { storetest.CanonicalProperty[logRow](t, nil) })
	t.Run("security.log_classes", func(t *testing.T) { storetest.CanonicalProperty[logClassRow](t, nil) })
}
