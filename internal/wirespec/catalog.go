package wirespec

import (
	"reflect"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Catalog is the one catalog of every listener: httpwire's and httpserver's
// codes, access's and seadex-scout's own.
var Catalog = mustCatalog()

// mustCatalog panics on a refusal: its input is constant, so a refusal is a
// build bug every test run reports.
func mustCatalog() *httpwire.Catalog {
	addresses := map[errcode.Code]httpwire.Spec{}
	for code, advice := range settings.AddressCodes() {
		addresses[code] = refused(400, advice)
	}
	c, err := httpwire.NewCatalog(appCodes, addresses, accesswire.Specs(), accesswire.RouteSpecs())
	if err != nil {
		panic(err)
	}
	return c
}

func refused(status int, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, NoEffect: true, Remediation: remediation}
}

// busy is a 429 with the wait of an answer that names none itself.
func busy(wait time.Duration, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: 429, NoEffect: true, RetryAfter: wait, Remediation: remediation}
}

func mayHaveRun(status int, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, Remediation: remediation}
}

// failure is an arr failure's code, whose detail is the ArrFailure.
func failure(status int, noEffect bool, remediation string) httpwire.Spec {
	return httpwire.Spec{Status: status, NoEffect: noEffect, Remediation: remediation, Detail: reflect.TypeFor[wire.ArrFailure]()}
}

// hostRefusal is host_not_allowed in httpserver's words, naming the variable
// that lists the names the app answers to.
var hostRefusal = httpwire.PlainSpecs(httpserver.HostRefusalSpecs(wire.AllowedHostsVar))[wire.CodeHostNotAllowed]

// appCodes are seadex-scout's own codes, with host_not_allowed in
// httpserver's words over its sources and outcome_unknown in seadex-scout's,
// at httpserver's and httpwire's status and flags.
var appCodes = map[errcode.Code]httpwire.Spec{
	wire.CodeHostNotAllowed:     hostRefusal,
	wire.CodeUIUnbuilt:          mayHaveRun(503, "Run an image that ships the web UI, or build it with go generate ./internal/webui/... and restart; the API under "+Prefix+"/ answers meanwhile."),
	wire.CodeArrUnauthorized:    failure(502, true, "Save the arr's API key again in Settings: the arr refused the one there is."),
	wire.CodeArrUnreachable:     failure(502, true, "Check the arr's URL in Settings and that the arr is up."),
	wire.CodeArrTimeout:         failure(504, false, "Retry later; the arr did not answer in time and the request may have reached it."),
	wire.CodeArrStatus:          failure(502, true, "Read detail.status; retry when it is transient."),
	wire.CodeArrChanged:         failure(502, true, "Run a full check; the arr's item changed shape since it was read."),
	wire.CodeArrUnsupported:     failure(502, true, "Upgrade the arr to a supported version."),
	wire.CodeArrBadAnswer:       failure(502, true, "Check the arr's version and its log; its answer could not be read."),
	wire.CodeArrNotSent:         failure(503, true, "Retry after the Retry-After delay; detail.reason names why the arr's gate sent nothing."),
	wire.CodeArrRefused:         failure(502, true, "Read reason and the arr's message; fix the item in the arr."),
	wire.CodeArrRejected:        refused(409, "The arr rejected this release; pick another or send grab_anyway."),
	wire.CodeArrSearchBusy:      busy(30*time.Second, "Wait for the running search on this arr to finish."),
	wire.CodeOutcomeUnknown:     mayHaveRun(502, "The write may have been saved: check its result once seadex-scout is back before you send it again."),
	wire.CodeCooldownActive:     busy(10*time.Second, "Wait for retry_after_ms; this action ran on this item recently."),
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
	wire.CodeOverrideNotFound:   refused(404, "Read the overrides again: this entry has none."),
	wire.CodeOverridesTooLarge:  refused(413, "Send an overrides.json file of at most 4 MiB."),
	wire.CodeFeedKeyNameTaken:   refused(409, "Pick a name no other usable feed key has, ignoring case."),
	wire.CodePassNotFound:       refused(404, "The pass has ended or never existed; read GET "+Prefix+"/activity."),
	wire.CodePassPublishing:     refused(409, "The pass is publishing, which a cancel does not stop; read GET "+Prefix+"/activity for its result."),
	wire.CodeQueueFull:          refused(503, "Retry after the running passes finish."),
	wire.CodeJobRunning:         refused(409, "Retry once the conflicting job finishes."),
	wire.CodeBatchRunning:       refused(409, "Wait for the running batch named in reason, or cancel it."),
	wire.CodeBatchTooLarge:      refused(400, "Send at most 50 copies."),
	wire.CodeKeepDaysPerson:     refused(400, "Only a person can keep finished checks for a shorter time, since that deletes the older ones."),
}
