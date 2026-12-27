package accounts

import (
	"slices"
	"testing"

	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// TestSecurityEntriesAppendSecurityKinds: a save changing every security
// field appends exactly securityKinds, so a kind added to securityEntries
// alone fails here, and the wire census over SecurityKinds covers it.
func TestSecurityEntriesAppendSecurityKinds(t *testing.T) {
	prior := settings.DefaultOf[settings.Security]()
	next := prior
	next.PublicURL = "https://seadex.example.com"
	next.OIDC = settings.OIDC{Enabled: true, Issuer: "https://id.example.com", ClientID: "seadex-scout", Label: "IdP"}
	next.SecondFactorOff = !prior.SecondFactorOff
	next.SessionIdleMinutes, next.SessionAbsoluteMinutes = prior.SessionIdleMinutes+1, prior.SessionAbsoluteMinutes+1
	var got []account.EventKind
	for _, e := range securityEntries(&prior, &next) {
		got = append(got, account.EventKind(e.Kind))
	}
	want := slices.Clone(securityKinds)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("securityEntries kinds = %v, want securityKinds %v", got, want)
	}
}
