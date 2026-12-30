package wirespec

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Prefix is the product table's path prefix. It names no version: an app
// serves one, which Wire-Version and the document's info.version carry.
const Prefix = "/api"

// The access classes: a session or a key whose rights hold the one the row
// names, and for a backup of the store a person who signed in or confirmed it
// a moment ago.
var (
	view        = scoped(access.RightView)
	triaging    = scoped(signin.RightTriage)
	configure   = scoped(access.RightSettings)
	connections = scoped(access.RightConnections)
	download    = httpwire.Access{
		Class: httpwire.Session, Scope: access.RightUsers, PersonOnly: true,
		RecentAuth: httpwire.RecentStepUp, Schemes: []string{accesswire.SchemeSession},
	}
)

func scoped(right string) httpwire.Access {
	return httpwire.Access{Class: httpwire.Scoped, Scope: right, Schemes: []string{accesswire.SchemeSession, accesswire.SchemeKey}}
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

// unmounted are the parts of the sign-in the app does not offer: a login
// service, and people who register themselves.
var unmounted = []string{"oidc", "sso", "register", "registration", "registrations"}

// Table answers the product table over guard, served under [Prefix]. The
// sign-in's rows are access's own, which admit their callers themselves, and
// spend a key's budget at rate.
func Table(guard *accesswire.Guard, rate httpwire.KeyLimiter) (*httpwire.Table, error) {
	people, err := guard.Routes(accesswire.RoutesConfig{Catalog: Catalog, KeyRate: rate, Prefix: Prefix})
	if err != nil {
		return nil, err
	}
	self := httpwire.DescriptionAdapter()
	return &httpwire.Table{
		Catalog:   Catalog,
		Prefix:    Prefix,
		Schemes:   guard.Schemes(),
		Areas:     areas(),
		Endpoints: ownRows(),
		Adapters:  []httpwire.AdapterUse{use(people, true, unmounted), use(&self, false, nil)},
	}, nil
}

// ownRows are the rows the app itself declares.
func ownRows() []httpwire.Endpoint {
	return slices.Concat(reads(), actions(), triageEntries(), settingsEntries(), overrideEntries(), feedEntries())
}

// Owners are the owner code sets the app's rows reach, each once.
func Owners() []*httpwire.Owner {
	var out []*httpwire.Owner
	rows := ownRows()
	for i := range rows {
		for _, o := range rows[i].Owners {
			if !slices.Contains(out, o) {
				out = append(out, o)
			}
		}
	}
	return out
}

// use mounts every row of a but those with one of skip among the words of
// their name.
func use(a *httpwire.Adapter, admits bool, skip []string) httpwire.AdapterUse {
	u := httpwire.AdapterUse{Adapter: a, Admits: admits}
	for i := range a.Endpoints {
		name := a.Endpoints[i].Name
		if slices.ContainsFunc(strings.FieldsFunc(name, func(r rune) bool { return r == '.' || r == '_' }), func(w string) bool { return slices.Contains(skip, w) }) {
			u.Skip = append(u.Skip, name)
		} else {
			u.Mount = append(u.Mount, name)
		}
	}
	return u
}

func settingsEntries() []httpwire.Endpoint {
	saved := reflect.TypeFor[wire.SettingsSaved]()
	return []httpwire.Endpoint{
		{
			Name: "settings.save", Method: http.MethodPut, Path: "/settings/{part}", Access: view, IfMatch: true,
			Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Params: reflect.TypeFor[wire.SettingsParams](), Request: reflect.TypeFor[wire.SettingsSave](), Response: saved,
			Codes:   []errcode.Code{wire.CodeNotFound, wire.CodeAuthRightRequired},
			Summary: "Save a settings part",
			Description: "Saves the whole part, sent in the body's field named by the path, with its version raised; If-Match " +
				"names the tag the part was read with, else 412 stale_version. The parts connections and indexer need the right " +
				"connections, every other part the right settings, else 403 auth_right_required names the one that is missing. " +
				"An absent secret keeps the stored one, a value replaces it, and clear lists the ones to clear. Answers the part " +
				"as GET " + Prefix + "/settings/{part} then answers it. A Filters save that changed the judgement, and a Connections " +
				"save that turned an arr on or off, adds changed, the copies its re-judge changed, and seq, the state_seq they " +
				"carry; a save that is sent again answers the part without both. 400 invalid_body lists the refused fields. " +
				"404 not_found for display, whose route is PUT " + Prefix + "/me/display, and for a name that is no part.",
		},
		{
			Name: "connections.test", Method: http.MethodPost, Path: "/connections/{arr}/test", Access: connections,
			Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Params: reflect.TypeFor[wire.ConnectionParams](), Request: reflect.TypeFor[wire.ConnectionTest](),
			Response: reflect.TypeFor[wire.ConnectionCheck](),
			Codes:    []errcode.Code{wire.CodeNotFound, wire.CodeCooldownActive},
			Summary:  "Test an arr's connection",
			Description: "Tests the arr with its saved API key: the arr's connection check reads its " +
				"version and API generation, then, once that passed, its series or movie list for the count, all " +
				"under a deadline 25 seconds after the check starts, the step it cuts failing as arr_timeout; the wait " +
				"for the arr's slot and the gate's attempt to clear the key's records after a pass stop 27 seconds " +
				"after it. A test that passes the checks below and the cooldown logs one line naming the arr and, " +
				"when its host is a plain name or IP address and the text holds no secret the process holds, the " +
				"tested address as scheme, host and port, before it sends anything; a line it cannot write sends " +
				"nothing. url, when set, is an address to test in place of the saved URL; one a Connections save would " +
				"refuse answers 400 invalid_body on url. A test of the saved " +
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
			Name: "log_level.set", Method: http.MethodPost, Path: "/log-level/set", Access: configure, Owners: []*httpwire.Owner{storeOwner},
			Request: reflect.TypeFor[wire.LogLevelSet](),
			Summary: "Set the log level until restart",
			Description: "Sets the level of every line logged from the next one on, until the process restarts and " +
				"reads LOG_LEVEL again.",
		},
		{
			Name: "display.save", Method: http.MethodPut, Path: "/me/display", Access: configure, IfMatch: true, Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Request: reflect.TypeFor[wire.DisplaySettings](), Response: saved,
			Summary: "Save the display settings",
			Description: "Saves the Display part with its version raised; If-Match names the tag the part was read with, " +
				"else 412 stale_version. Answers the part as GET " + Prefix + "/settings/display then answers it. 400 " +
				"invalid_body lists the refused fields.",
		},
		{
			Name: "store.verify", Method: http.MethodPost, Path: "/store/verify", Access: configure, Owners: []*httpwire.Owner{storeOwner},
			Response: reflect.TypeFor[wire.StoreVerify](),
			Codes:    []errcode.Code{wire.CodeJobRunning},
			Summary:  "Verify the store",
			Description: "Reads the whole store and lists each fault it finds, none in a sound one, " +
				"repairing nothing. One verify or backup download runs at a time: a verify sent while one " +
				"runs answers 409 job_running at once and changes nothing.",
		},
		{
			Name: "store.backup", Method: http.MethodGet, Path: "/store/backup", Access: download, Owners: []*httpwire.Owner{storeOwner},
			Kind: httpwire.Raw, ContentTypes: []string{"application/octet-stream"},
			Summary: "Download a backup of the store",
			Description: "A consistent copy of the store, taken now, as an attachment named " +
				"`seadex-scout-<UTC>.db`: the settings, the overrides, the dismissals, the feed and the history, and each feed key's name, hash " +
				"and first and last characters. It holds no account and no sign-in, which lie in a file of their own, no stored " +
				"secret, and nothing the next full check reads again. Only a person with the right users, signed in or " +
				"confirmed a moment ago, may download it. One verify or backup download runs at a time; a download waits for the running one.",
		},
	}
}

// overrideEntries are the mapping override routes.
func overrideEntries() []httpwire.Endpoint {
	entry := reflect.TypeFor[wire.EntryParams]()
	body := reflect.TypeFor[wire.OverrideBody]()
	return []httpwire.Endpoint{
		{
			Name: "overrides.all", Method: http.MethodGet, Path: "/overrides/all", Access: view, Owners: []*httpwire.Owner{storeOwner},
			Response:    reflect.TypeFor[wire.Overrides](),
			Summary:     "The mapping overrides",
			Description: "Every override by AniList id, with its mapping, version, tag and saved-at time.",
		},
		{
			Name: "overrides.export", Method: http.MethodGet, Path: "/overrides/export", Access: view, Owners: []*httpwire.Owner{storeOwner},
			Kind: httpwire.Raw, ContentTypes: []string{contentJSON},
			Summary: "Export the overrides as overrides.json",
			Description: "Every override in the overrides.json shape, by AniList id and one record per line, as an " +
				"attachment named overrides.json. POST " + Prefix + "/overrides/import reads it back as the same set.",
		},
		{
			Name: "overrides.preview", Method: http.MethodPost, Path: "/overrides/{al_id}/preview", Access: view, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Params: entry, Request: body, Response: reflect.TypeFor[wire.OverridePreview](),
			Summary: "Preview an override",
			Description: "Judges the entry's copies from the stored inputs twice, under the stored overrides and with " +
				"record, a draft in the overrides.json shape naming the path's AniList id, in place of the entry's " +
				"own, and answers each copy whose judgement the draft changes, before and after, and the tag a save names. It writes " +
				"nothing. 400 overrides_invalid lists each refused key under record, as a save does.",
		},
		{
			Name: "overrides.save", Method: http.MethodPut, Path: "/overrides/{al_id}", Access: triaging, IfMatch: true, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Params: entry, Request: body, Response: reflect.TypeFor[wire.OverrideSaved](),
			Summary: "Save an override",
			Description: "Judges record, one override in the overrides.json shape naming the path's AniList id, by " +
				"the mapping rules, and saves it with its version raised; If-Match names the tag it was read with, " +
				"the preview's for a new override, else 412 stale_version. Every copy is judged again in the same transaction; " +
				"changed counts the copies that changed; a save that is sent again answers without it. 400 overrides_invalid lists each refused key under record.",
		},
		{
			Name: "overrides.delete", Method: http.MethodDelete, Path: "/overrides/{al_id}", Access: triaging, IfMatch: true, Gone: wire.CodeOverrideNotFound, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Params: entry, Status: http.StatusNoContent,
			Summary: "Remove an override",
			Description: "Removes the override at the tag If-Match names, else 412 stale_version, and judges every " +
				"copy again in the same transaction. 404 override_not_found when the id has no override.",
		},
		{
			Name: "overrides.import", Method: http.MethodPost, Path: "/overrides/import", Access: triaging, Owners: []*httpwire.Owner{overrides.Owner, storeOwner},
			Request: reflect.TypeFor[wire.OverridesImport](), Response: reflect.TypeFor[wire.OverridesImported](),
			MaxBody: overrides.MaxFileBytes + 1<<10,
			Summary: "Import an overrides.json file",
			Description: fmt.Sprintf("Judges every record of overrides, an overrides.json file of at most 4 MiB and "+
				"%d records, then saves all of them or none, merging by AniList id, or with replace removing every "+
				"override the file does not name. A record equal to the stored one keeps its version. Every copy is "+
				"judged again in the same transaction. 400 overrides_invalid lists each refused record as `overrides[i]`, its "+
				"code saying what is wrong with it; 413 overrides_too_large over 4 MiB. dry_run "+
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
			Name: "feed_keys.create", Method: http.MethodPost, Path: "/feed/keys", Access: connections, ShownOnce: true, Owners: []*httpwire.Owner{feedkeys.Owner, storeOwner},
			Request: name, Response: reflect.TypeFor[wire.FeedKeyCreated](), Status: http.StatusCreated,
			Summary: "Create a feed key",
			Description: "Mints a feed key named name, 1 to 64 bytes once trimmed, and answers it as GET " + Prefix + "/feed/keys/all " +
				"lists it plus key, the key itself, which no later answer carries. 409 feed_key_name_taken when another " +
				"usable key has the name, ignoring case.",
		},
		{
			Name: "feed_keys.rename", Method: http.MethodPost, Path: "/feed/keys/{id}/rename", Access: connections, Owners: []*httpwire.Owner{feedkeys.Owner, storeOwner},
			Params: params, Request: name, Response: key,
			Summary: "Rename a feed key",
			Description: "Sets the key's name, 1 to 64 bytes once trimmed, and answers the key. The key itself is " +
				"unchanged. 409 feed_key_name_taken when another usable key has the name, ignoring case; 404 not_found " +
				"for an unknown id.",
		},
		{
			Name: "feed_keys.delete", Method: http.MethodDelete, Path: "/feed/keys/{id}", Access: connections, Owners: []*httpwire.Owner{feedkeys.Owner, storeOwner},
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
			Name: "passes.start", Method: http.MethodPost, Path: "/passes", Access: triaging, Owners: []*httpwire.Owner{passes.Owner, storeOwner},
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
			Name: "passes.cancel", Method: http.MethodPost, Path: "/passes/{id}/cancel", Access: triaging, Owners: []*httpwire.Owner{passes.Owner, storeOwner},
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
			Name: "entries.recheck", Method: http.MethodPost, Path: "/entries/{al_id}/recheck", Access: triaging, Owners: []*httpwire.Owner{passes.Owner, storeOwner},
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
			Name: "entries.verify", Method: http.MethodPost, Path: "/entries/{al_id}/verify", Access: triaging, Owners: []*httpwire.Owner{storeOwner, passes.Owner},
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
			Name: "copies.dismiss", Method: http.MethodPost, Path: "/copies/{al_id}/{arr}/dismiss", Access: triaging, Owners: []*httpwire.Owner{triage.Owner, storeOwner},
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
			Name: "copies.restore", Method: http.MethodPost, Path: "/copies/{al_id}/{arr}/restore", Access: triaging, Owners: []*httpwire.Owner{storeOwner},
			Params: dismissal, Status: http.StatusNoContent,
			Summary:     "Show a dismissed copy again",
			Description: "Deletes the copy's dismissal. 204 whether or not it had one.",
		},
		{
			Name: "copies.dismiss_many", Method: http.MethodPost, Path: "/copies/dismiss-many", Access: triaging, Owners: []*httpwire.Owner{storeOwner},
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
			Name: "copies.restore_many", Method: http.MethodPost, Path: "/copies/restore-many", Access: triaging, Owners: []*httpwire.Owner{storeOwner},
			Request: reflect.TypeFor[wire.DismissalBulkClear](), Response: bulk,
			Codes:   []errcode.Code{dup},
			Summary: "Show many copies again",
			Description: fmt.Sprintf("Deletes the dismissals of 1 to %d copies in one transaction and answers each item's "+
				"outcome in body order: restored, or not_found when the copy had none; skipped counts the not_found items. "+
				"400 duplicate_item when a copy is listed twice, which writes nothing.", maxBulk),
		},
		{
			Name: "entries.ignore", Method: http.MethodPost, Path: "/entries/{al_id}/ignore", Access: triaging, Owners: []*httpwire.Owner{settings.Owner, storeOwner},
			Params: entry, Response: ignored,
			Summary: "Ignore an entry",
			Description: "Adds the AniList id to the Filters part's ignore list and raises the part's version, with the " +
				"Filters save's re-judge in the same transaction; changed counts the copies that re-judge changed. The " +
				"Library and Overview leave the entry's copies out when they read the list, and its alerts stop from the " +
				"next pass. A repeat changes nothing and answers the stored version. " +
				"400 invalid_body when the list already holds 512 ids.",
		},
		{
			Name: "entries.unignore", Method: http.MethodPost, Path: "/entries/{al_id}/unignore", Access: triaging, Owners: []*httpwire.Owner{storeOwner},
			Params: entry, Response: ignored,
			Summary: "Unignore an entry",
			Description: "Removes the AniList id from the Filters part's ignore list and raises the part's version, with " +
				"the Filters save's re-judge in the same transaction; changed counts the copies that re-judge changed. The " +
				"Library and Overview show the entry's copies again when they read the list, and its alerts return from the " +
				"next pass. A repeat changes nothing and answers the stored version.",
		},
		{
			Name: "last_seen.mark", Method: http.MethodPost, Path: "/me/last-seen/mark", Access: view, Owners: []*httpwire.Owner{storeOwner},
			Request: reflect.TypeFor[wire.LastSeenSet](), Response: mark,
			Summary: "Mark everything seen up to a cursor",
			Description: "seq is the tab's view cursor, the smallest seq among the full reads it shows. Stores min(seq, head) " +
				"when that is above the stored mark and answers the stored mark; a cursor at or below it changes nothing. " +
				"seq must be an integer from 0 to 2^53-1, else 400 invalid_body.",
		},
		{
			Name: "last_seen.undo", Method: http.MethodPost, Path: "/me/last-seen/undo", Access: view, Owners: []*httpwire.Owner{triage.Owner, storeOwner},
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
	settingsGet := func(ep httpwire.Endpoint) httpwire.Endpoint {
		ep.Params, ep.Codes = reflect.TypeFor[wire.SettingsParams](), []errcode.Code{wire.CodeNotFound, wire.CodeAuthRightRequired}
		return ep
	}
	activityList := get("activity.list", "/activity", view, reflect.TypeFor[wire.Activity](), "The activity log",
		"Finished runs and the grabs of the last week, newest first, one page at a time. "+
			"kind, given once per kind, keeps pass or grab rows; entry keeps one AniList id's grabs; "+
			"since=mark keeps the rows after the time of the caller's mark and adds totals.")
	activityList.List, activityList.Query = true, reflect.TypeFor[wire.ActivityQuery]()
	activityList.Owners = []*httpwire.Owner{storeOwner}
	releases := get("releases.list", "/releases", view, reflect.TypeFor[wire.Releases](), "The releases the feed served",
		"Feed items of the last 14 days with each copy they are for and that arr's current grab, newest first, "+
			"one page at a time; total and offset are counted over the same filters. A copy is unknown "+
			"while its arr has not answered. A status naming no grab state, not_grabbed or unknown answers 400 bad_query.")
	releases.List, releases.Query, releases.Codes = true, reflect.TypeFor[wire.ReleasesQuery](), []errcode.Code{wire.CodeBadQuery}
	library := get("library.list", "/library", view, reflect.TypeFor[wire.Library](), "The library",
		"One page of the copies the query matches, in its order, each with its judgement, offers, current grab, "+
			"its dismissal while one is in force and whether it is new since the caller's mark. need, seen, "+
			"arr, verdict and action are given once per value; alt absent reads the owner's Display setting. "+
			"With q and no sort the rows come by rank: an equal AniList id, then a title prefix, then other matches.")
	library.List, library.Query, library.Codes = true, reflect.TypeFor[wire.LibraryQuery](), []errcode.Code{wire.CodeBadQuery}
	libraryCounts := get("library.counts", "/library/counts", view, reflect.TypeFor[wire.LibraryCounts](), "The Library's counts",
		"library.list's filters counted: total, every copy the matcher does not hide; matched, the copies the query "+
			"matches; and one count per value of each filter group, with that group's own filter set to the value.")
	libraryCounts.Query, libraryCounts.Codes = reflect.TypeFor[wire.LibraryCountsQuery](), []errcode.Code{wire.CodeBadQuery}
	libraryExport := httpwire.Endpoint{
		Name: "library.export", Method: http.MethodGet, Path: "/library/export", Access: view, Owners: []*httpwire.Owner{storeOwner},
		Kind: httpwire.Raw, ContentTypes: []string{contentMarkdown, contentCSV, contentJSON},
		Query: reflect.TypeFor[wire.LibraryExportQuery](), Codes: []errcode.Code{wire.CodeBadQuery},
		Summary: "Export the Library's query as one file",
		Description: "Every copy library.list's filters and sort match, in its order, as one Markdown, CSV or JSON " +
			"attachment by format; the JSON carries schema_version. with_hidden=1 adds the copies the matcher hides " +
			"after them, each with its hidden_reason.",
	}
	stream := httpwire.Endpoint{
		Name: "events.stream", Method: http.MethodGet, Path: "/events", Access: passive(view), Kind: httpwire.Stream, Events: events(),
		Summary: "Live change events",
		Description: "A text/event-stream sending one changed frame per commit that changes a kind, " +
			"{store_epoch, rev, kinds}, and {store_epoch, kinds} with no rev naming an in-memory kind: store_health when " +
			"the store's own health changes, run_progress when the pass queue or the running pass's phase or step " +
			"changes, gate_state when an upstream's gate changes, after each of which GET " + Prefix + "/health is read again, and grabs when " +
			"what an arr says of its downloads changes. A caller holding (E, R) ignores a frame of epoch E with " +
			"rev <= R and otherwise reads again each view holding a kind the frame names; a frame of another epoch means reading every view again. " +
			"Holding the stream is not session activity. It ends with its session or key, at a sign-out, revoke or expiry, " +
			"and when the caller's rights change.",
	}
	return []httpwire.Endpoint{
		get("bootstrap.get", "/bootstrap", view, reflect.TypeFor[wire.Bootstrap](), "What every page reads first",
			"The display settings, the caller's last-visit mark, the scan deadline and the public origin. "+
				`The answer's Link header names this API's OpenAPI document (rel="service-desc").`),
		library, libraryCounts, libraryExport,
		byPath(get("entries.get", "/entries/{al_id}", view, reflect.TypeFor[wire.Entry](), "One AniList entry",
			"The entry's copies (hidden ones included), dismissals, SeaDex record, mapping, arr items, override "+
				"and each copy's grabs of the last week. It asks no arr. 404 not_found when nothing the store holds names the id."),
			reflect.TypeFor[wire.EntryParams]()),
		byPath(get("entries.grabs", "/entries/{al_id}/grabs", view, reflect.TypeFor[wire.EntryGrabs](), "Every grab of one entry",
			"Each copy's grabs, newest first: every one its arr's history knows of the title, and the web UI's own of the last "+
				"week. Each read asks the entry's arrs, both at once and for at most 10 seconds. history_unavailable says that "+
				"the arr did not answer, so the list holds what the app knows itself. 404 not_found when nothing the store holds "+
				"names the id."),
			reflect.TypeFor[wire.EntryParams]()),
		byPath(get("findings.get", "/findings/{finding}", view, reflect.TypeFor[wire.Finding](), "One finding an alert told of",
			"The finding whose id the alert and its series carry as the label finding: what SeaDex recommends, why, "+
				"the links, and when the alert started, as they were then, with resolved_at once it has ended. 404 not_found for an "+
				"unknown id and for a finding that was there at the first check, which no alert tells of."),
			reflect.TypeFor[wire.FindingParams]()),
		activityList,
		get("feed.get", "/feed", view, reflect.TypeFor[wire.Feed](), "The feed snapshot",
			"What the Torznab feed serves now: each scope's setup and served item count, and the publish that built it."),
		releases,
		get("health.get", "/health", view, reflect.TypeFor[wire.Health](), "Every health component",
			"Each component's state, reason and since, with its arr failure where it has one, "+
				"and the notices that stand, such as a store restore of the last 7 days; and the executor's work from its memory: "+
				"the running pass's id, kind, phase, step and start, and each queued request's id and kind."),
		byPath(get("health.component.get", "/health/{component}", view, reflect.TypeFor[wire.HealthDetail](), "One health component",
			"The component named by an id from GET "+Prefix+"/health, escaped as one path segment, with the facts "+
				"of its kind. 404 not_found for an id the configuration does not hold."),
			reflect.TypeFor[wire.ComponentParams]()),
		get("tags.all", "/tags/all", view, reflect.TypeFor[wire.Tags](), "SeaDex's tags",
			"Every SeaDex tag with its torrent count and state, most used first, and each tag the filters name."),
		get("arr_tags.all", "/arr-tags/all", view, reflect.TypeFor[wire.ArrTags](), "The arrs' tags",
			"The union of the arrs' tag labels as each arr's last walk returned them, each label with the arrs that have it."),
		settingsGet(get("settings.get", "/settings/{part}", view, reflect.TypeFor[wire.Settings](), "One settings part",
			"The part with its version, tag and saved-at time; secrets cross as states, never as values. "+
				"The parts connections and indexer need the right connections, every other part the right settings, else "+
				"403 auth_right_required names the one that is missing. 404 not_found for a name that is no part.")),
		get("feed_keys.all", "/feed/keys/all", connections, reflect.TypeFor[wire.FeedKeys](), "The feed keys",
			"Each feed key's name, display prefix and suffix, and when it was created, last used and revoked. A key never crosses."),
		stream,
	}
}
