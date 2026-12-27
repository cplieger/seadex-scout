// Package authmount is the one table of which access routes the app mounts.
// It imports only the standard library, so internal/accounts, which mounts
// the routes, and internal/wirespec, which lists them, read it without
// importing each other.
package authmount

import (
	"maps"
	"slices"
)

// The prefixes access's routes are composed and listed under.
const (
	Prefix     = "/api/v1/auth"
	OIDCPrefix = "/api/v1/auth/oidc"
)

// State is how the table lists a route name.
type State uint8

// States.
const (
	// Unlisted is a name the table does not know: a route a later access
	// version added, which nothing mounts until the table classifies it.
	Unlisted State = iota
	Mounted
	NotMounted
)

var table = map[string]State{
	"authState": Mounted, "authSetupPassword": Mounted, "authLoginPassword": Mounted,
	"authLoginPasskeyBegin": Mounted, "authLoginPasskeyFinish": Mounted, "authLogout": Mounted,
	"authOIDCStartSignIn": Mounted, "authOIDCCallback": Mounted,
	"authMe": Mounted, "authProfile": Mounted,
	"authStepUpPassword": Mounted, "authStepUpPasskeyBegin": Mounted, "authStepUpPasskeyFinish": Mounted,
	"authOIDCStartStepUp": Mounted, "authOIDCStartLink": Mounted, "authOIDCUnlink": Mounted,
	"authPasswordSet": Mounted,
	"authPasskeys":    Mounted, "authPasskeyRegisterBegin": Mounted, "authPasskeyRegisterFinish": Mounted,
	"authPasskeyRename": Mounted, "authPasskeyRemove": Mounted, "authWebAuthnSignals": Mounted,
	"authSessions": Mounted, "authSessionRename": Mounted, "authSessionRevoke": Mounted,
	"authSessionsRevokeOthers": Mounted, "authKeys": Mounted, "authKeyCreate": Mounted, "authKeyRevoke": Mounted,
	"authAdminSecurityLog": Mounted,
	// A temporary password signs in only to a password or passkey of the
	// owner's choosing, so the admin socket's verb needs these.
	"authLoginSetPassword": Mounted, "authLoginSetPasskeyBegin": Mounted, "authLoginSetPasskeyFinish": Mounted,

	// An identity links from the account settings, never through a pending link.
	"authOIDCPending": NotMounted, "authOIDCLinkPending": NotMounted,
	"authLoginCode": Mounted, "authLoginRecoveryCode": Mounted,
	"authLoginSecondPasskeyBegin": Mounted, "authLoginSecondPasskeyFinish": Mounted,
	"authPendingTOTPBegin": Mounted, "authPendingTOTPFinish": Mounted,
	"authPendingPasskeyBegin": Mounted, "authPendingPasskeyFinish": Mounted,
	"authStepUpCode": Mounted, "authTOTPBegin": Mounted, "authTOTPFinish": Mounted,
	"authTOTPRemove": Mounted, "authRecoveryCodeRegenerate": Mounted,

	// Password sign-in is always on: the break-glass sign-in needs it.
	"authPasswordRemove": NotMounted,
	// The single sign-on mode stays SSOAlongside: nothing reads or applies
	// another.
	"authAdminSSOReadiness": NotMounted, "authAdminSSOApply": NotMounted,
	// No self-registration, and single sign-on creates no account.
	"authRegisterPassword": NotMounted, "authRegisterPasskeyBegin": NotMounted,
	"authRegisterPasskeyFinish": NotMounted, "authOIDCCreatePending": NotMounted,
	"authOIDCStartConfirm": NotMounted,
	// One owner: no invite, user list, role or other user's key. The policy
	// allows the owner the list and key routes, so leaving them unmounted is
	// what keeps them unreachable.
	"authInviteAcceptPassword": NotMounted, "authInviteAcceptOIDC": NotMounted,
	"authAdminUsers": NotMounted, "authAdminUserCreate": NotMounted, "authAdminUserUpdate": NotMounted,
	"authAdminUserDelete": NotMounted, "authAdminInvite": NotMounted, "authAdminOwner": NotMounted,
	"authAdminKeys": NotMounted, "authAdminKeyRevoke": NotMounted, "authAdminTokens": NotMounted,
	"authAdminOIDCUnlink": NotMounted, "authOIDCLinkByAdmin": NotMounted,
	// Recovery through single sign-on is for an account with no password;
	// the owner always has one and recovers with the admin socket's
	// temporary password.
	"authOIDCStartRecover": NotMounted,
	// Key rotation and rename are mounted with the route gate.
	"authKeyRotate": NotMounted, "authKeyRename": NotMounted,
}

// Of is how the table lists the route named name.
func Of(name string) State { return table[name] }

// Names is every name the table lists as s, sorted.
func Names(s State) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(table)) {
		if table[name] == s {
			out = append(out, name)
		}
	}
	return out
}
