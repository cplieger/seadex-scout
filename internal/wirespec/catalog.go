package wirespec

import (
	"reflect"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/storewire/reachapi"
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
	c, err := httpwire.NewCatalog(appCodes, addresses, reachapi.Specs(), accesswire.Specs(), accesswire.RouteSpecs())
	if err != nil {
		panic(err)
	}
	return c
}

// PutKeyFileBack is what somebody does first while only the app's memory has the key of the key
// file, and why.
const PutKeyFileBack = "Put the key file back first. A restart now would lose the key that seadex-scout still has."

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

// OtherNames is where somebody adds a name that the app answers to.
const OtherNames = "the other names of seadex-scout in Settings, Security"

// hostRefusal is host_not_allowed in httpserver's words, over OtherNames.
var hostRefusal = httpwire.PlainSpecs(httpserver.HostRefusalSpecs(OtherNames))[wire.CodeHostNotAllowed]

// appCodes are seadex-scout's own codes, with host_not_allowed in
// httpserver's words over its sources and outcome_unknown in seadex-scout's,
// at httpserver's and httpwire's status and flags.
var appCodes = map[errcode.Code]httpwire.Spec{
	wire.CodeHostNotAllowed:    hostRefusal,
	wire.CodeUIUnbuilt:         mayHaveRun(503, "Run an image that ships the web UI, or build it with go generate ./internal/webui/... and restart; the API under "+Prefix+"/ answers meanwhile."),
	wire.CodeArrUnauthorized:   failure(502, true, "Save the arr's API key again in Settings: the arr refused the one there is."),
	wire.CodeArrUnreachable:    failure(502, true, "Check the arr's URL in Settings and that the arr is up."),
	wire.CodeArrTimeout:        failure(504, false, "Retry later; the arr did not answer in time and the request may have reached it."),
	wire.CodeArrStatus:         failure(502, true, "Read detail.status; retry when it is transient."),
	wire.CodeArrChanged:        failure(502, true, "Run a full check; the arr's item changed shape since it was read."),
	wire.CodeArrUnsupported:    failure(502, true, "Upgrade the arr to a supported version."),
	wire.CodeArrBadAnswer:      failure(502, true, "Check the arr's version and its log; its answer could not be read."),
	wire.CodeArrNotSent:        failure(503, true, "Retry after the Retry-After delay; detail.reason names why the arr's gate sent nothing."),
	wire.CodeOutcomeUnknown:    mayHaveRun(502, "The write may have been saved: check its result once seadex-scout is back before you send it again."),
	wire.CodeCooldownActive:    busy(10*time.Second, "Wait for retry_after_ms; this action ran on this item recently."),
	wire.CodeNothingToDismiss:  refused(409, "Reload the entry; it has no finding to dismiss."),
	wire.CodeFindingChanged:    refused(409, "Reload the entry; SeaDex's recommendation changed."),
	wire.CodeBadReleaseKey:     refused(400, "Send release_key as 32 lowercase hexadecimal characters."),
	wire.CodeDuplicateItem:     refused(400, "List each copy once."),
	wire.CodeFeedKeyInvalid:    refused(400, "Name the key with 1 to 64 bytes once trimmed."),
	wire.CodeOverridesInvalid:  refused(400, "Fix the records listed in fields and resend."),
	wire.CodeOverrideNotFound:  refused(404, "Read the overrides again: this entry has none."),
	wire.CodeOverridesTooLarge: refused(413, "Send an overrides.json file of at most 4 MiB."),
	wire.CodeFeedKeyNameTaken:  refused(409, "Pick a name no other usable feed key has, ignoring case."),
	wire.CodePassNotFound:      refused(404, "The pass has ended or never existed; read GET "+Prefix+"/activity."),
	wire.CodePassPublishing:    refused(409, "The pass is publishing, which a cancel does not stop; read GET "+Prefix+"/activity for its result."),
	wire.CodeQueueFull:         refused(503, "Retry after the running passes finish."),
	wire.CodeJobRunning:        refused(409, "Retry once the conflicting job finishes."),
	wire.CodeSecretKeyFileGone: refused(409, "Put the key file back first. A restart now would lose the key that the app still has. A change that brings no new password can be saved now."),
}
