package wirespec

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Prefix is the product table's path prefix. It names no version: an app
// serves one, which Wire-Version and the document's info.version carry.
const Prefix = "/api"

// The product table's schemes: the browser session's cookie and an API key
// sent as a bearer token.
const (
	SchemeSession = "session"
	SchemeAPIKey  = "api_key"
	// SessionCookie is the session cookie's name, access's CookieName for
	// the app's cookie config.
	SessionCookie = "__Host-ssc_session"
)

var schemes = []httpwire.Scheme{
	{Name: SchemeSession, Kind: httpwire.SchemeAPIKeyCookie, Param: SessionCookie},
	{Name: SchemeAPIKey, Kind: httpwire.SchemeBearer},
}

// The access classes. read, operate and admin admit a session or a key
// whose effective scope is at least the class, the lattice the server's
// guard applies; person admits only a session that signed in recently.
var (
	public  = httpwire.Access{Class: httpwire.Public}
	read    = scoped(ScopeRead)
	operate = scoped(ScopeOperate)
	admin   = scoped(ScopeAdmin)
	person  = httpwire.Access{Class: httpwire.Session, PersonOnly: true, RecentAuth: true, Schemes: []string{SchemeSession}}
)

// settings.save's person-only actions: changing a URL a stored secret is
// sent to, and any change to the Security part.
const (
	PersonSecretRetarget = "secret_retarget"
	PersonSecurityPart   = "security_part"
)

// The key scopes, in lattice order: read < operate < admin.
const (
	ScopeRead    = "read"
	ScopeOperate = "operate"
	ScopeAdmin   = "admin"
)

// Scopes are the API key scopes, in lattice order.
var Scopes = []string{ScopeRead, ScopeOperate, ScopeAdmin}

func scoped(scope string) httpwire.Access {
	return httpwire.Access{Class: httpwire.Scoped, Scope: scope, Schemes: []string{SchemeSession, SchemeAPIKey}}
}

// passive marks a so that its requests do not count as session activity.
func passive(a httpwire.Access) httpwire.Access {
	a.Passive = true
	return a
}

// The content types the export rows answer.
const (
	contentJSON     = "application/json"
	contentCSV      = "text/csv"
	contentMarkdown = "text/markdown"
)

// Product answers a fresh copy of the product table, served under [Prefix]
// on the product listener. Derive fills each row's union.
func Product() *httpwire.Table {
	return &httpwire.Table{
		Catalog: Catalog,
		Prefix:  Prefix,
		Schemes: slices.Clone(schemes),
		Areas:   areas(),
		Endpoints: slices.Concat(
			[]httpwire.Endpoint{
				httpwire.DocumentEndpoint("meta.openapi"),
				httpwire.ReferenceEndpoint("meta.reference"),
			},
			reads(), actions(), triageEntries(), settingsEntries(), overrideEntries(), feedEntries(),
		),
	}
}

func settingsEntries() []httpwire.Endpoint {
	saved := reflect.TypeFor[wire.SettingsSaved]()
	return []httpwire.Endpoint{
		{
			Name: "settings.save", Method: http.MethodPut, Path: "/settings/{part}", Access: admin, IfMatch: true,
			PersonActions: []string{PersonSecretRetarget, PersonSecurityPart}, Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Params: reflect.TypeFor[wire.SettingsParams](), Request: reflect.TypeFor[wire.SettingsSave](), Response: saved,
			Codes: []errcode.Code{
				wire.CodeNotFound, wire.CodeLastMethod, wire.CodeRPIDMoves,
				wire.CodeAuthSecondFactorRequired, wire.CodeAuthLastMethod,
			},
			Summary: "Save a settings part",
			Description: "Validates the whole part, sent in the body's field named by the path, and saves it with its " +
				"version raised; If-Match names the tag the part was read with, else 412 stale_version. Answers the part as " +
				"GET " + Prefix + "/settings/{part} then answers it; a Filters save that changed the judgement, and a Connections " +
				"save that turned an arr on or off, adds changed, the " +
				"copies its re-judge changed, and seq, the state_seq they carry. 422 settings_invalid lists the refused " +
				"fields. An API key's Connections or Indexer save that sets or clears a stored secret, or changes a URL one " +
				"is sent to, answers 403 person_required, reason secret_retarget, fields naming each such secret or URL " +
				"by its path in the part; any " +
				"Security save by a key, reason security_part. A Security save that would leave no working sign-in method answers 409 last_method; " +
				"one that would end the owner's passkeys answers 409 rp_id_moves unless confirm_rp_id_move is true. " +
				"Turning require_second_factor on answers 403 auth_second_factor_required, reason " +
				"enable_without_second_factor, while the saving account holds no second factor; 409 " +
				"auth_last_method, reason owner_needs_break_glass, while the owner would hold no password " +
				"with an authenticator app or a recovery code; and 403 auth_recent_auth_required, reason " +
				"full_sign_in, from a session whose last proof is a code step-up. 422 settings_invalid on " +
				"oidc.multi_factor_claim answers a claim other than amr or acr, values with no claim, and a save " +
				"that newly requires a second factor with no claim named; on oidc.multi_factor_values, a claim " +
				"with no values. " +
				"404 not_found for display, whose route is PUT " + Prefix + "/me/display, and for a name that is no part.",
		},
		{
			Name: "settings.test_connection", Method: http.MethodPost, Path: "/settings/connections/{arr}/test", Access: admin,
			PersonActions: []string{PersonSecretRetarget},
			Params:        reflect.TypeFor[wire.ConnectionParams](), Request: reflect.TypeFor[wire.ConnectionTest](),
			Response: reflect.TypeFor[wire.ConnectionCheck](),
			Codes:    []errcode.Code{wire.CodeNotFound, wire.CodeSettingsInvalid, wire.CodeCooldownActive},
			Summary:  "Test an arr's connection",
			Description: "Tests the arr with its saved API key: the arr's connection check reads its " +
				"version and API generation, then, once that passed, its series or movie list for the count, all " +
				"under a deadline 25 seconds after the check starts, the step it cuts failing as arr_timeout; the wait " +
				"for the arr's slot and the gate's attempt to clear the key's records after a pass stop 27 seconds " +
				"after it. A test that passes the checks below and the cooldown logs one line naming the arr and, " +
				"when its host is a plain name or IP address and the text holds no secret the process holds, the " +
				"tested address as scheme, host and port, before it sends anything; a line it cannot write sends " +
				"nothing. url, when set, is an address to test in " +
				"place of the saved URL; one a Connections save would refuse answers 422 settings_invalid on url. " +
				"An API key's test of an address other than the saved one answers 403 person_required, reason " +
				"secret_retarget, its field url, and sends nothing; from a session it needs a full sign-in within " +
				"the last 10 minutes, else 403 auth_recent_auth_required, reason full_sign_in. A test of the saved " +
				"URL runs through the arr's upstream gate, so a pass turns a refused key back on, unless the list " +
				"still has the key refused, and a failure counts nothing against it. outcome connected carries the " +
				"version, the API generation and, for Sonarr, anime_ids, then items or list_failure; outcome failed " +
				"carries failure and, when the arr's check named what to fix, reason: key, base_path, url, " +
				"wrong_app, unsupported, not_arr_api or server (none for a gate refusal or a check the budget cut). " +
				"It changes no setting. 404 not_found when no URL is saved and none is sent, or when the arr's API " +
				"key is not set, before anything is logged or counted; 429 cooldown_active for a second test of " +
				"the same arr within 10 seconds.",
		},
		{
			Name: "settings.log_level", Method: http.MethodPut, Path: "/log-level", Access: admin,
			Request: reflect.TypeFor[wire.LogLevelSet](),
			Summary: "Set the log level until restart",
			Description: "Sets the level of every line logged from the next one on, until the process restarts and " +
				"reads LOG_LEVEL again.",
		},
		{
			Name: "display.save", Method: http.MethodPut, Path: "/me/display", Access: admin, IfMatch: true, Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Request: reflect.TypeFor[wire.DisplaySettings](), Response: saved,
			Summary: "Save the display settings",
			Description: "Saves the Display part with its version raised; If-Match names the tag the part was read with, " +
				"else 412 stale_version. Answers the part as GET " + Prefix + "/settings/display then answers it. 422 " +
				"settings_invalid lists the refused fields.",
		},
		{
			Name: "store.verify", Method: http.MethodPost, Path: "/store/verify", Access: admin, Owners: []*httpwire.Owner{storeOwner},
			Response: reflect.TypeFor[wire.StoreVerify](),
			Codes:    []errcode.Code{wire.CodeJobRunning},
			Summary:  "Verify the store",
			Description: "Reads the whole store and lists each fault it finds, none in a sound one, " +
				"repairing nothing. One verify or backup download runs at a time: a verify sent while one " +
				"runs answers 409 job_running at once and changes nothing.",
		},
		{
			Name: "store.backup", Method: http.MethodGet, Path: "/store/backup", Access: person,
			Kind: httpwire.Raw, ContentTypes: []string{"application/octet-stream"},
			Summary: "Download a backup of the store",
			Description: "A consistent copy of the store, taken now, as an attachment named " +
				"`seadex-scout-<UTC>.db`: the settings, the overrides, the dismissals, the feed and the history, and each feed key's name, hash " +
				"and first and last characters. It holds no account and no sign-in, which lie in a file of their own, no stored " +
				"secret, and nothing the next full check reads again. Only the owner's session, signed in or " +
				"confirmed within the last 10 minutes, may download it. One verify or backup download runs at a time; a download waits for the running one.",
		},
	}
}

// overrideEntries are the mapping override routes.
func overrideEntries() []httpwire.Endpoint {
	entry := reflect.TypeFor[wire.EntryParams]()
	body := reflect.TypeFor[wire.OverrideBody]()
	return []httpwire.Endpoint{
		{
			Name: "overrides.list", Method: http.MethodGet, Path: "/overrides", Access: read, Owners: []*httpwire.Owner{storeOwner},
			Response:    reflect.TypeFor[wire.Overrides](),
			Summary:     "The mapping overrides",
			Description: "Every override by AniList id, with its mapping, version, tag and saved-at time.",
		},
		{
			Name: "overrides.export", Method: http.MethodGet, Path: "/overrides/export", Access: read, Owners: []*httpwire.Owner{storeOwner},
			Kind: httpwire.Raw, ContentTypes: []string{contentJSON},
			Summary: "Export the overrides as overrides.json",
			Description: "Every override in the overrides.json shape, by AniList id and one record per line, as an " +
				"attachment named overrides.json. POST " + Prefix + "/overrides/import reads it back as the same set.",
		},
		{
			Name: "overrides.preview", Method: http.MethodPost, Path: "/overrides/{al_id}/preview", Access: read, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Params: entry, Request: body, Response: reflect.TypeFor[wire.OverridePreview](),
			Summary: "Preview an override",
			Description: "Judges the entry's copies from the stored inputs twice, under the stored overrides and with " +
				"record, a draft in the overrides.json shape naming the path's AniList id, in place of the entry's " +
				"own, and answers each copy whose judgement the draft changes, before and after. It writes " +
				"nothing. 400 overrides_invalid lists each refused key under record, as a save does.",
		},
		{
			Name: "overrides.save", Method: http.MethodPut, Path: "/overrides/{al_id}", Access: admin, IfMatch: true, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Params: entry, Request: body, Response: reflect.TypeFor[wire.OverrideSaved](),
			Summary: "Save an override",
			Description: "Judges record, one override in the overrides.json shape naming the path's AniList id, by " +
				"the mapping rules, and saves it with its version raised; If-Match names the tag it was read with, " +
				"the entry's override_tag for a new override, else 412 stale_version. Every copy is judged again in the same transaction; " +
				"changed counts the copies that changed. 400 overrides_invalid lists each refused key under record.",
		},
		{
			Name: "overrides.delete", Method: http.MethodDelete, Path: "/overrides/{al_id}", Access: admin, IfMatch: true, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Params: entry, Response: reflect.TypeFor[wire.OverrideRemoved](),
			Summary: "Remove an override",
			Description: "Removes the override at the tag If-Match names, else 412 stale_version, and judges every " +
				"copy again in the same transaction; changed counts the copies that changed. 404 not_found when the id " +
				"has no override.",
		},
		{
			Name: "overrides.import", Method: http.MethodPost, Path: "/overrides/import", Access: admin, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Request: reflect.TypeFor[wire.OverridesImport](), Response: reflect.TypeFor[wire.OverridesImported](),
			MaxBody: overrides.MaxFileBytes + 1<<10,
			Summary: "Import an overrides.json file",
			Description: fmt.Sprintf("Judges every record of overrides, an overrides.json file of at most 4 MiB and "+
				"%d records, then saves all of them or none, merging by AniList id, or with replace removing every "+
				"override the file does not name. A record equal to the stored one keeps its version. Every copy is "+
				"judged again in the same transaction. 400 overrides_invalid lists each refused record as `overrides[i]`, its "+
				"message naming the AniList id when the record names one; 413 overrides_too_large over 4 MiB. dry_run "+
				"answers the counts and writes nothing.", overrides.MaxFileRecords),
		},
	}
}

// feedEntries are the feed key writes.
func feedEntries() []httpwire.Endpoint {
	key := reflect.TypeFor[wire.FeedKey]()
	params := reflect.TypeFor[wire.FeedKeyParams]()
	name := reflect.TypeFor[wire.FeedKeyName]()
	return []httpwire.Endpoint{
		{
			Name: "feed_keys.create", Method: http.MethodPost, Path: "/feed/keys", Access: admin, ShownOnce: true, Owners: []*httpwire.Owner{feedkeys.Owner, storeOwner},
			Request: name, Response: reflect.TypeFor[wire.FeedKeyCreated](), Status: http.StatusCreated,
			Summary: "Create a feed key",
			Description: "Mints a feed key named name, 1 to 64 bytes once trimmed, and answers it as GET " + Prefix + "/feed/keys " +
				"lists it plus key, the key itself, which no later answer carries. 409 feed_key_name_taken when another " +
				"usable key has the name, ignoring case.",
		},
		{
			Name: "feed_keys.rename", Method: http.MethodPatch, Path: "/feed/keys/{id}", Access: admin, Owners: []*httpwire.Owner{feedkeys.Owner, storeOwner},
			Params: params, Request: name, Response: key,
			Summary: "Rename a feed key",
			Description: "Sets the key's name, 1 to 64 bytes once trimmed, and answers the key. The key itself is " +
				"unchanged. 409 feed_key_name_taken when another usable key has the name, ignoring case; 404 not_found " +
				"for an unknown id.",
		},
		{
			Name: "feed_keys.revoke", Method: http.MethodDelete, Path: "/feed/keys/{id}", Access: admin, Owners: []*httpwire.Owner{feedkeys.Owner, storeOwner},
			Params: params, Response: key,
			Summary: "Revoke a feed key",
			Description: "Revokes the key and answers it with revoked_at; the feed refuses it from its next request. " +
				"A repeat answers the first revocation. 404 not_found for an unknown id.",
		},
	}
}

// actions are the UI tree's entries that start or stop work.
func actions() []httpwire.Endpoint {
	started := reflect.TypeFor[wire.PassStarted]()
	return []httpwire.Endpoint{
		{
			Name: "passes.start", Method: http.MethodPost, Path: "/passes", Access: operate, Owners: []*httpwire.Owner{passes.Owner, storeOwner},
			Request: reflect.TypeFor[wire.PassStart](), Response: started,
			Status:  http.StatusAccepted,
			Summary: "Start a pass",
			Description: "Queues a quick check (tick), full check (reconcile) or re-evaluate and answers 202. position " +
				"counts the requests ahead of it. Progress arrives as run_progress frames, which GET " + Prefix + "/health's " +
				"work answers, and the start and the result as runs changes. 409 job_running, with no pass in the " +
				"body and nothing queued, while a pass of that kind or a full check is queued or running; GET " +
				Prefix + "/health's work names it. 503 queue_full when the queue holds 16 requests.",
		},
		{
			Name: "passes.cancel", Method: http.MethodDelete, Path: "/passes/{id}", Access: operate, Owners: []*httpwire.Owner{passes.Owner},
			Params: reflect.TypeFor[wire.PassParams](), Response: reflect.TypeFor[wire.PassCancelled](),
			Status:  http.StatusAccepted,
			Summary: "Cancel a pass",
			Description: "A queued pass is taken off the queue and finishes cancelled without running (state " +
				"dropped). A running pass stops at its next cancellation check, publishes nothing and finishes " +
				"cancelled at the phase and step it reached (state stopping); a repeat before it finishes answers " +
				"stopping again. The run row records who cancelled. No cancel waits on a write. 409 pass_publishing " +
				"while the pass publishes; 404 pass_not_found for a finished or unknown id, a dropped one included.",
		},
		{
			Name: "entries.recheck", Method: http.MethodPost, Path: "/entries/{al_id}/recheck", Access: operate, Owners: []*httpwire.Owner{passes.Owner, storeOwner},
			Params: reflect.TypeFor[wire.EntryParams](), Response: started,
			Status:  http.StatusAccepted,
			Codes:   []errcode.Code{wire.CodeNotFound},
			Summary: "Re-check one entry",
			Description: "Queues a pass of kind entry and answers 202: the entry's SeaDex record and arr items read " +
				"fresh, and its copies and every other copy naming a re-read item judged again; an item the arr no longer " +
				"has is deleted with every copy naming it and their dismissals. 409 job_running, with no pass in the " +
				"body and nothing queued, while a re-check of the same entry or a full check is queued or running; GET " + Prefix + "/health's work names it. " +
				"404 not_found when nothing the store holds names the id; 503 queue_full when the queue is full.",
		},
		{
			Name: "entries.verify", Method: http.MethodPost, Path: "/entries/{al_id}/verify", Access: operate, Owners: []*httpwire.Owner{storeOwner, passes.Owner},
			Params: reflect.TypeFor[wire.EntryParams](), Response: reflect.TypeFor[wire.EntryChecked](),
			Codes:   []errcode.Code{wire.CodeNotFound},
			Summary: "Check an entry's copies against their arrs",
			Description: "Reads each copy's arr item by id with its files, and a Sonarr series' episode list, one copy " +
				"at a time with 10 seconds each, and answers per copy: same, updated with what the arr returned, gone " +
				"when the arr no longer has the item, or error with the arr failure. It writes nothing and sends the " +
				"arrs only reads; every call reads the arrs again. When any copy answers updated or gone it queues the " +
				"entry's re-check, which writes what changed; while a re-check of the entry or a full check is queued " +
				"or running nothing new is queued; a queued one reads the arrs after this check, and opening the entry " +
				"again once a running one ends queues the re-check. 404 not_found when nothing the store holds names the id; 503 " +
				"queue_full when the re-check cannot be queued.",
		},
	}
}

// maxBulk is the most copies one bulk dismissal body lists.
const maxBulk = 500

// triageEntries are the UI tree's dismissal, ignore and last-seen entries.
func triageEntries() []httpwire.Endpoint {
	dismissal := reflect.TypeFor[wire.DismissalParams]()
	bulk := reflect.TypeFor[wire.DismissalBulkResult]()
	entry := reflect.TypeFor[wire.EntryParams]()
	ignored := reflect.TypeFor[wire.IgnoreSaved]()
	mark := reflect.TypeFor[wire.LastSeen]()
	dup := wire.CodeDuplicateItem
	return []httpwire.Endpoint{
		{
			Name: "dismissals.set", Method: http.MethodPut, Path: "/triage/dismissals/{al_id}/{arr}", Access: operate, Owners: []*httpwire.Owner{triage.Owner, storeOwner},
			Params: dismissal, Request: reflect.TypeFor[wire.DismissalSet](), Response: reflect.TypeFor[wire.Dismissal](),
			Codes:   []errcode.Code{wire.CodeBadReleaseKey},
			Summary: "Dismiss a copy's finding until SeaDex changes",
			Description: "Hides the copy's current finding until SeaDex's recommendation for it changes. release_key is the " +
				"copy's release_key as read, 32 lowercase hexadecimal characters, else 400 invalid_body with field code bad_release_key. A repeat with " +
				"the stored key answers the stored dismissal and keeps its first at. 404 not_found when no copy has the id " +
				"and arr; 409 nothing_to_dismiss when the copy holds no finding; 409 finding_changed when its release_key " +
				"is no longer the one sent. Alerts for the copy still fire.",
		},
		{
			Name: "dismissals.clear", Method: http.MethodDelete, Path: "/triage/dismissals/{al_id}/{arr}", Access: operate, Owners: []*httpwire.Owner{storeOwner},
			Params: dismissal, Status: http.StatusNoContent,
			Summary:     "Show a dismissed copy again",
			Description: "Deletes the copy's dismissal. 204 whether or not it had one.",
		},
		{
			Name: "dismissals.bulk_set", Method: http.MethodPost, Path: "/triage/dismissals", Access: operate, Owners: []*httpwire.Owner{storeOwner},
			Request: reflect.TypeFor[wire.DismissalBulkSet](), Response: bulk,
			Codes:   []errcode.Code{dup, wire.CodeBadReleaseKey},
			Summary: "Dismiss many copies",
			Description: fmt.Sprintf("Dismisses 1 to %d copies in one transaction and answers each item's outcome in body "+
				"order: dismissed, changed (its release_key moved), nothing_to_dismiss or not_found; skipped counts the "+
				"items not dismissed. 400 duplicate_item when a copy is listed twice; 400 invalid_body when the body lists "+
				"no item or more than %[1]d, or a key that is not 32 lowercase hexadecimal characters (field code "+
				"bad_release_key); each writes nothing.", maxBulk),
		},
		{
			Name: "dismissals.bulk_clear", Method: http.MethodPost, Path: "/triage/dismissals/restore", Access: operate, Owners: []*httpwire.Owner{storeOwner},
			Request: reflect.TypeFor[wire.DismissalBulkClear](), Response: bulk,
			Codes:   []errcode.Code{dup},
			Summary: "Show many copies again",
			Description: fmt.Sprintf("Deletes the dismissals of 1 to %d copies in one transaction and answers each item's "+
				"outcome in body order: restored, or not_found when the copy had none; skipped counts the not_found items. "+
				"400 duplicate_item when a copy is listed twice, which writes nothing.", maxBulk),
		},
		{
			Name: "ignore.set", Method: http.MethodPut, Path: "/settings/filters/ignore/{al_id}", Access: operate, Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Params: entry, Response: ignored,
			Summary: "Ignore an entry",
			Description: "Adds the AniList id to the Filters part's ignore list and raises the part's version, with the " +
				"Filters save's re-judge in the same transaction; changed counts the copies that re-judge changed. The " +
				"Library and Overview leave the entry's copies out when they read the list, and its alerts stop from the " +
				"next pass. A repeat changes nothing and answers the stored version. " +
				"422 settings_invalid when the list already holds 512 ids.",
		},
		{
			Name: "ignore.clear", Method: http.MethodDelete, Path: "/settings/filters/ignore/{al_id}", Access: operate, Owners: []*httpwire.Owner{storeOwner},
			Params: entry, Response: ignored,
			Summary: "Unignore an entry",
			Description: "Removes the AniList id from the Filters part's ignore list and raises the part's version, with " +
				"the Filters save's re-judge in the same transaction; changed counts the copies that re-judge changed. The " +
				"Library and Overview show the entry's copies again when they read the list, and its alerts return from the " +
				"next pass. A repeat changes nothing and answers the stored version.",
		},
		{
			Name: "last_seen.set", Method: http.MethodPut, Path: "/me/last-seen", Access: operate, Owners: []*httpwire.Owner{storeOwner},
			Request: reflect.TypeFor[wire.LastSeenSet](), Response: mark,
			Summary: "Mark everything seen up to a cursor",
			Description: "seq is the tab's view cursor, the smallest seq among the full reads it shows. Stores min(seq, head) " +
				"when that is above the stored mark and answers the stored mark; a cursor at or below it changes nothing. " +
				"seq must be an integer from 0 to 2^53-1, else 400 invalid_body.",
		},
		{
			Name: "last_seen.undo", Method: http.MethodPost, Path: "/me/last-seen/undo", Access: operate, Owners: []*httpwire.Owner{triage.Owner, storeOwner},
			Request: reflect.TypeFor[wire.LastSeenUndo](), Response: mark,
			Summary: "Undo a Mark all seen",
			Description: "Puts back the mark the last Mark all seen replaced while the stored mark's seq is undo_of, the seq " +
				"that mark answered, and answers the restored mark. 412 stale_version once it ran or another tab marked since.",
		},
	}
}

// reads are the UI tree's read entries.
func reads() []httpwire.Endpoint {
	get := func(name, path string, a httpwire.Access, resp reflect.Type, summary, desc string) httpwire.Endpoint {
		return httpwire.Endpoint{
			Name: name, Method: http.MethodGet, Path: path, Access: a, Response: resp, Owners: []*httpwire.Owner{storeOwner},
			Summary: summary, Description: desc,
		}
	}
	byPath := func(ep httpwire.Endpoint, params reflect.Type) httpwire.Endpoint {
		ep.Params, ep.Codes = params, []errcode.Code{wire.CodeNotFound}
		return ep
	}
	activityList := get("activity.list", "/activity", read, reflect.TypeFor[wire.Activity](), "The activity log",
		"Finished runs and the grabs of the last week, newest first, one page at a time. "+
			"kind, given once per kind, keeps pass or grab rows; entry keeps one AniList id's grabs; "+
			"since=mark keeps the rows after the time of the owner's mark and adds totals.")
	activityList.List, activityList.Query = true, reflect.TypeFor[wire.ActivityQuery]()
	activityList.Owners = []*httpwire.Owner{storeOwner}
	releases := get("releases.list", "/releases", read, reflect.TypeFor[wire.Releases](), "The releases the feed served",
		"Feed items of the last 14 days with each copy they are for and that arr's current grab, newest first, "+
			"one page at a time; total and offset are counted over the same filters. A copy is unknown "+
			"while its arr has not answered. A status naming no grab state, not_grabbed or unknown answers 400 bad_query.")
	releases.List, releases.Query, releases.Codes = true, reflect.TypeFor[wire.ReleasesQuery](), []errcode.Code{wire.CodeBadQuery}
	library := get("library.get", "/library", read, reflect.TypeFor[wire.Library](), "The library",
		"One page of the copies the query matches, in its order, each with its judgement, offers, current grab, "+
			"its dismissal while one is in force and whether it is new since the owner's mark. need, seen, "+
			"arr, verdict and action are given once per value; alt absent reads the owner's Display setting. "+
			"With q and no sort the rows come by rank: an equal AniList id, then a title prefix, then other matches.")
	library.List, library.Query, library.Codes = true, reflect.TypeFor[wire.LibraryQuery](), []errcode.Code{wire.CodeBadQuery}
	libraryCounts := get("library.counts", "/library/counts", read, reflect.TypeFor[wire.LibraryCounts](), "The Library's counts",
		"library.get's filters counted: total, every copy the matcher does not hide; matched, the copies the query "+
			"matches; and one count per value of each filter group, with that group's own filter set to the value.")
	libraryCounts.Query, libraryCounts.Codes = reflect.TypeFor[wire.LibraryCountsQuery](), []errcode.Code{wire.CodeBadQuery}
	libraryExport := httpwire.Endpoint{
		Name: "library.export", Method: http.MethodGet, Path: "/library/export", Access: read, Owners: []*httpwire.Owner{storeOwner},
		Kind: httpwire.Raw, ContentTypes: []string{contentMarkdown, contentCSV, contentJSON},
		Query: reflect.TypeFor[wire.LibraryExportQuery](), Codes: []errcode.Code{wire.CodeBadQuery},
		Summary: "Export the Library's query as one file",
		Description: "Every copy library.get's filters and sort match, in its order, as one Markdown, CSV or JSON " +
			"attachment by format; the JSON carries schema_version. with_hidden=1 adds the copies the matcher hides " +
			"after them, each with its hidden_reason.",
	}
	stream := httpwire.Endpoint{
		Name: "events.stream", Method: http.MethodGet, Path: "/events", Access: passive(read), Kind: httpwire.Stream, Events: events(),
		Summary: "Live change events",
		Description: "A text/event-stream sending one changed frame per commit that changes a kind, " +
			"{store_epoch, rev, kinds}, and {store_epoch, kinds} with no rev naming an in-memory kind: store_health when " +
			"the store's own health changes, run_progress when the pass queue or the running pass's phase or step " +
			"changes, gate_state when an upstream's gate changes, after each of which GET " + Prefix + "/health is read again, and grabs when " +
			"what an arr says of its downloads changes. A caller holding (E, R) ignores a frame of epoch E with " +
			"rev <= R and otherwise reads again each view holding a kind the frame names; a frame of another epoch means reading every view again. " +
			"Holding the stream is not session activity. It ends with its session or key: at a sign-out, revoke or expiry.",
	}
	return []httpwire.Endpoint{
		get("bootstrap.get", "/bootstrap", read, reflect.TypeFor[wire.Bootstrap](), "What every page reads first",
			"The owner's display settings, last-visit mark, the scan deadline and the public origin. "+
				`The answer's Link header names this API's OpenAPI document (rel="service-desc").`),
		library, libraryCounts, libraryExport,
		byPath(get("entries.get", "/entries/{al_id}", read, reflect.TypeFor[wire.Entry](), "One AniList entry",
			"The entry's copies (hidden ones included), dismissals, SeaDex record, mapping, arr items, override "+
				"and each copy's grabs of the last week. It asks no arr. 404 not_found when nothing the store holds names the id."),
			reflect.TypeFor[wire.EntryParams]()),
		byPath(get("entries.grabs", "/entries/{al_id}/grabs", read, reflect.TypeFor[wire.EntryGrabs](), "Every grab of one entry",
			"Each copy's grabs, newest first: every one its arr's history knows of the title, and the web UI's own of the last "+
				"week. Each read asks the entry's arrs, both at once and for at most 10 seconds. history_unavailable says that "+
				"the arr did not answer, so the list holds what the app knows itself. 404 not_found when nothing the store holds "+
				"names the id."),
			reflect.TypeFor[wire.EntryParams]()),
		byPath(get("findings.get", "/findings/{finding}", read, reflect.TypeFor[wire.Finding](), "One finding an alert told of",
			"The finding whose id the alert and its series carry as the label finding: what SeaDex recommends, why, "+
				"the links, and when the alert started, as they were then, with resolved_at once it has ended. 404 not_found for an "+
				"unknown id and for a finding that was there at the first check, which no alert tells of."),
			reflect.TypeFor[wire.FindingParams]()),
		activityList,
		get("feed.get", "/feed", read, reflect.TypeFor[wire.Feed](), "The feed snapshot",
			"What the Torznab feed serves now: each scope's setup and served item count, and the publish that built it."),
		releases,
		get("health.list", "/health", read, reflect.TypeFor[wire.Health](), "Every health component",
			"Each component's state, reason and since, with its arr failure where it has one, "+
				"and the notices that stand, such as a store restore of the last 7 days; and the executor's work from its memory: "+
				"the running pass's id, kind, phase, step and start, and each queued request's id and kind."),
		byPath(get("health.get", "/health/{component}", read, reflect.TypeFor[wire.HealthDetail](), "One health component",
			"The component named by an id from GET "+Prefix+"/health, escaped as one path segment, with the facts "+
				"of its kind. 404 not_found for an id the configuration does not hold."),
			reflect.TypeFor[wire.ComponentParams]()),
		get("tags.list", "/tags", read, reflect.TypeFor[wire.Tags](), "SeaDex's tags",
			"Every SeaDex tag with its torrent count and state, most used first, and each tag the filters name."),
		get("arr_tags.list", "/arr-tags", read, reflect.TypeFor[wire.ArrTags](), "The arrs' tags",
			"The union of the arrs' tag labels as each arr's last walk returned them, each label with the arrs that have it."),
		byPath(get("settings.get", "/settings/{part}", admin, reflect.TypeFor[wire.Settings](), "One settings part",
			"The part with its version, tag and saved-at time; secrets cross as states, never as values. "+
				"404 not_found for a name that is no part."),
			reflect.TypeFor[wire.SettingsParams]()),
		get("feed_keys.list", "/feed/keys", admin, reflect.TypeFor[wire.FeedKeys](), "The feed keys",
			"Each feed key's name, display prefix and suffix, and when it was created, last used and revoked. A key never crosses."),
		stream,
	}
}
