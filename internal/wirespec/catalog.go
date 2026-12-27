package wirespec

import (
	"reflect"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Catalog is the one catalog of every listener: httpwire's and httpserver's
// codes, seadex-scout's own and access's.
var Catalog = mustCatalog()

// mustCatalog panics on a refusal: its input is constant, so a refusal is a
// build bug every test run reports.
func mustCatalog() *httpwire.Catalog {
	c, err := httpwire.NewCatalog(appCodes, authCodes)
	if err != nil {
		panic(err)
	}
	return c
}

func refused(status int, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, NoEffect: true, Remediation: remediation}
}

func mayHaveRun(status int, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, Remediation: remediation}
}

// failure is an arr failure's code, whose detail is the ArrFailure.
func failure(status int, noEffect bool, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, NoEffect: noEffect, Remediation: remediation, Detail: reflect.TypeFor[wire.ArrFailure]()}
}

// gate is a code the server's guard refuses with, before anything runs.
func gate(status int, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, NoEffect: true, PreLookup: true, Remediation: remediation}
}

// accountsDelay is auth_unavailable's Retry-After: the account store did not
// answer, and the gate refused before anything ran.
const accountsDelay = 5 * time.Second

// hostRefusal is host_not_allowed in httpserver's words over the host
// check's two sources.
var hostRefusal = httpserver.HostRefusalSpecs(wire.AllowedHostsVar,
	httpserver.WithHostSource(wire.PublicURLPlace, nil))[wire.CodeHostNotAllowed]

// appCodes are seadex-scout's own codes, with host_not_allowed in
// httpserver's words over its sources and outcome_unknown in seadex-scout's,
// at httpserver's and httpwire's status and flags.
var appCodes = map[errcode.Code]httpwire.Spec{
	wire.CodeHostNotAllowed:     {Status: hostRefusal.Status, NoEffect: hostRefusal.NoEffect, Remediation: hostRefusal.Remediation},
	wire.CodeUIUnbuilt:          mayHaveRun(503, "Run an image that ships the web UI, or build it with go generate ./internal/webui/... and restart; the API under /api/ answers meanwhile."),
	wire.CodeStoreCorrupt:       refused(503, "Restart seadex-scout to rebuild derived state; restore /config from backup if it persists."),
	wire.CodeArrUnauthorized:    failure(502, true, "Check the arr's API key in the environment; the arr refused it."),
	wire.CodeArrUnreachable:     failure(502, true, "Check the arr's URL in Settings → Connections and that the arr is up."),
	wire.CodeArrTimeout:         failure(504, false, "Retry later; the arr did not answer in time and the request may have reached it."),
	wire.CodeArrStatus:          failure(502, true, "Read detail.status; retry when it is transient."),
	wire.CodeArrChanged:         failure(502, true, "Run a full check; the arr's item changed shape since it was read."),
	wire.CodeArrUnsupported:     failure(502, true, "Upgrade the arr to a supported version."),
	wire.CodeArrBadAnswer:       failure(502, true, "Check the arr's version and its log; its answer could not be read."),
	wire.CodeArrNotSent:         failure(503, true, "Retry after the Retry-After delay; detail.reason names why the arr's gate sent nothing."),
	wire.CodeArrRefused:         failure(502, true, "Read reason and the arr's message; fix the item in the arr."),
	wire.CodeArrRejected:        refused(409, "The arr rejected this release; pick another or send grab_anyway."),
	wire.CodeArrSearchBusy:      refused(429, "Wait for the running search on this arr to finish."),
	wire.CodeOutcomeUnknown:     mayHaveRun(502, "The write may have been saved: check its result once seadex-scout is back before you send it again."),
	wire.CodeCooldownActive:     refused(429, "Wait for retry_after_ms; this action ran on this item recently."),
	wire.CodeBadOffer:           refused(400, "Search again and grab from the new offer."),
	wire.CodeBadRelease:         refused(400, "Pick a release index from the offer."),
	wire.CodeOfferExpired:       refused(404, "Search again: an offer is consumed by one grab and expires."),
	wire.CodeCopyChanged:        refused(409, "Reload the entry; the copy changed since the offer."),
	wire.CodeNoGrabScope:        refused(409, "This copy offers no grab; read its offers."),
	wire.CodeNoSearchScope:      refused(409, "This copy offers no search; read its offers."),
	wire.CodeReleaseUnavailable: refused(409, "The release is no longer offered by the arr's indexers."),
	wire.CodeGrabInProgress:     refused(409, "Wait for the grab named in state to finish."),
	wire.CodeNothingToDismiss:   refused(409, "Reload the entry; it has no finding to dismiss."),
	wire.CodeFindingChanged:     refused(409, "Reload the entry; SeaDex's recommendation changed."),
	wire.CodeBadReleaseKey:      refused(400, "Send release_key as 32 lowercase hexadecimal characters."),
	wire.CodeDuplicateItem:      refused(400, "List each copy once."),
	wire.CodeFeedKeyInvalid:     refused(400, "Name the key with 1 to 64 bytes once trimmed."),
	wire.CodeOverridesInvalid:   refused(400, "Fix the records listed in fields and resend."),
	wire.CodeOverridesTooLarge:  refused(413, "Send an overrides.json file of at most 4 MiB."),
	wire.CodeFeedKeyNameTaken:   refused(409, "Pick a name no other usable feed key has, ignoring case."),
	wire.CodeSettingsInvalid:    refused(422, "Fix the settings listed in fields and save again."),
	wire.CodeLastMethod:         refused(409, "Keep another working sign-in method before this change."),
	wire.CodeRPIDMoves:          refused(409, "Resend the save with confirm_rp_id_move true to end the passkeys the message names, or keep the public URL's host."),
	wire.CodePassNotFound:       refused(404, "The pass has ended or never existed; read GET /api/v1/activity."),
	wire.CodePassPublishing:     refused(409, "The pass is publishing, which a cancel does not stop; read GET /api/v1/activity for its result."),
	wire.CodeQueueFull:          refused(503, "Retry after the running passes finish."),
	wire.CodeJobRunning:         refused(409, "Retry once the conflicting job finishes."),
	wire.CodeBatchRunning:       refused(409, "Wait for the running batch named in reason, or cancel it."),
	wire.CodeBatchTooLarge:      refused(400, "Send at most 50 copies."),
}

// authCodes are access's codes, with the remediation the app assigns and the
// status access answers each with.
var authCodes = map[errcode.Code]httpwire.Spec{
	errcode.Code(access.CodeAuthRequired):            gate(401, "Sign in, or send Authorization: Bearer <key>."),
	errcode.Code(access.CodeSessionExpired):          gate(401, "Sign in again."),
	errcode.Code(access.CodeInvalidCredentials):      gate(401, "Check the username and password, or the passkey, and try again."),
	errcode.Code(access.CodeKeyInvalid):              gate(401, "Mint a new API key: this one is unknown, revoked or expired."),
	errcode.Code(access.CodeRecentAuthRequired):      gate(403, "Confirm your identity through step-up, then resend; read reason when step-up does not help."),
	errcode.Code(access.CodeScopeRequired):           gate(403, "Use a key with the scope this endpoint lists."),
	errcode.Code(access.CodeKeyRequired):             refused(403, "Send Authorization: Bearer <key>; this endpoint takes an API key."),
	errcode.Code(access.CodeKeyLabelTaken):           refused(409, "Choose another label: another API key has this one."),
	errcode.Code(access.CodeHTTPSRequired):           gate(403, "Open the app at its HTTPS address: setup, sign-in, step-up and every credential change need it."),
	errcode.Code(access.CodeForbidden):               refused(403, "Read reason: this account may not make this change."),
	errcode.Code(access.CodeRateLimited):             refused(429, "Retry after the Retry-After delay."),
	errcode.Code(access.CodeBusy):                    refused(503, "Retry after the Retry-After delay; password checks are at capacity."),
	errcode.Code(access.CodeUnavailable):             {Status: 503, NoEffect: true, PreLookup: true, RetryAfter: accountsDelay, Remediation: "Retry after the Retry-After delay; the account store did not answer."},
	errcode.Code(access.CodeBadRequest):              gate(400, "Fix the request part reason names and resend."),
	errcode.Code(access.CodeBodyTooLarge):            refused(413, "Send a smaller request body."),
	errcode.Code(access.CodeUsernameInvalid):         refused(400, "Choose another username; reason names the rule it broke."),
	errcode.Code(access.CodeUsernameTaken):           refused(409, "Choose another username."),
	errcode.Code(access.CodePasswordRejected):        refused(400, "Choose another password; reason names the rule it broke."),
	errcode.Code(access.CodeBreachCheckUnavailable):  refused(503, "Retry after the Retry-After delay."),
	errcode.Code(access.CodePasswordLoginDisabled):   refused(403, "Sign in with a passkey or single sign-on, or turn password sign-in on in Settings, Security."),
	errcode.Code(access.CodeCodeInvalid):             refused(401, "Check the code and try again."),
	errcode.Code(access.CodeSecondFactorRequired):    refused(403, "Confirm the sign-in with your second factor."),
	errcode.Code(access.CodeSecondFactorUnavailable): refused(503, "Retry after the Retry-After delay; the second factor could not be checked."),
	errcode.Code(access.CodeTOTPDisabled):            refused(403, "Use another second factor: authenticator apps are off."),
	errcode.Code(access.CodeRegistrationClosed):      refused(403, "Ask the owner for an account: sign-ups are closed."),
	errcode.Code(access.CodeRegistrationFull):        refused(403, "Retry once the owner reviews the waiting accounts."),
	errcode.Code(access.CodeSSOOnly):                 refused(403, "Sign in with single sign-on."),
	errcode.Code(access.CodeSetupComplete):           refused(409, "Sign in: the owner account exists."),
	errcode.Code(access.CodeSetupTokenRequired):      refused(401, "Run `docker exec <container> seadex-scout admin setup-token` on the host and send the token it prints, or read /config/run/setup-token."),
	errcode.Code(access.CodeTokenInvalid):            refused(401, "Issue a new token; this one is unknown, used or expired."),
	errcode.Code(access.CodeLastMethod):              refused(409, "Add another sign-in method before removing this one."),
	errcode.Code(access.CodeIdentityTaken):           refused(409, "Sign in with that identity's own account, or use another identity."),
	errcode.Code(access.CodeAlreadyLinked):           refused(409, "Unlink the current identity first."),
	errcode.Code(access.CodeCrossOrigin):             refused(403, "Send the request from seadex-scout's own origin."),
	errcode.Code(access.CodeDuplicateCredential):     refused(409, "Nothing to do: this passkey is already registered."),
	errcode.Code(access.CodeUnknownScope):            refused(400, "Use only the scopes read, operate and admin."),
	errcode.Code(access.CodePasskeysUnavailable):     refused(400, "Set an https public URL with a domain name in Settings, Security, to turn passkeys on."),
	errcode.Code(access.CodeOriginRefused):           refused(400, "Open seadex-scout at its public URL, then retry the passkey."),
	errcode.Code(access.CodeCeremonyInvalid):         refused(401, "Start the passkey step again."),
	errcode.Code(access.CodeNotDiscoverable):         refused(400, "Use an authenticator that can store a passkey."),
	errcode.Code(access.CodeUnknownCredential):       refused(401, "Use a passkey registered for this account, or sign in another way."),
	errcode.Code(access.CodeAssertionFailed):         refused(401, "Retry the passkey, or sign in another way."),
	errcode.Code(access.CodeRegistrationFailed):      refused(400, "Retry the registration with the same authenticator."),
	errcode.Code(access.CodeOIDCUnavailable):         refused(400, "Turn single sign-on on in Settings, Security, or read its error there."),
	errcode.Code(access.CodeOIDCFailed):              refused(401, "Start single sign-on again; read reason for the provider's answer."),
	errcode.Code(access.CodeNotFound):                refused(404, "Re-read the list: the item no longer exists."),
	errcode.Code(access.CodeMethodNotAllowed):        refused(405, "Use a method the Allow header lists."),
}
