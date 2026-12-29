# seadex-scout 0

Wire version\: `cf9367709a5a8bff`

- [Overview](#overview)
- [Shared concepts](#shared-concepts)
  - [The error envelope](#the-error-envelope)
  - [The wire version](#the-wire-version)
  - [Request ids](#request-ids)
  - [Accounts](#accounts)
  - [Request bodies](#request-bodies)
  - [Pages](#pages)
  - [Tags and If-Match](#tags-and-if-match)
  - [Streams and the change feed](#streams-and-the-change-feed)
  - [Caching, waits and HTTP versions](#caching-waits-and-http-versions)
  - [How the TypeScript client reads an answer](#how-the-typescript-client-reads-an-answer)
- [Area `activity`](#area-activity)
  - [`GET /api/activity` activity.list](#get-apiactivity-activitylist)
- [Area `arr_tags`](#area-arr_tags)
  - [`GET /api/arr-tags` arr\_tags.list](#get-apiarr-tags-arr_tagslist)
- [Area `bootstrap`](#area-bootstrap)
  - [`GET /api/bootstrap` bootstrap.get](#get-apibootstrap-bootstrapget)
- [Area `dismissals`](#area-dismissals)
  - [`POST /api/triage/dismissals/restore` dismissals.bulk\_clear](#post-apitriagedismissalsrestore-dismissalsbulk_clear)
  - [`POST /api/triage/dismissals` dismissals.bulk\_set](#post-apitriagedismissals-dismissalsbulk_set)
  - [`DELETE /api/triage/dismissals/{al_id}/{arr}` dismissals.clear](#delete-apitriagedismissalsal_idarr-dismissalsclear)
  - [`PUT /api/triage/dismissals/{al_id}/{arr}` dismissals.set](#put-apitriagedismissalsal_idarr-dismissalsset)
- [Area `display`](#area-display)
  - [`PUT /api/me/display` display.save](#put-apimedisplay-displaysave)
- [Area `entries`](#area-entries)
  - [`GET /api/entries/{al_id}` entries.get](#get-apientriesal_id-entriesget)
  - [`GET /api/entries/{al_id}/grabs` entries.grabs](#get-apientriesal_idgrabs-entriesgrabs)
  - [`POST /api/entries/{al_id}/recheck` entries.recheck](#post-apientriesal_idrecheck-entriesrecheck)
  - [`POST /api/entries/{al_id}/verify` entries.verify](#post-apientriesal_idverify-entriesverify)
- [Area `events`](#area-events)
  - [`GET /api/events` events.stream](#get-apievents-eventsstream)
- [Area `feed`](#area-feed)
  - [`GET /api/feed` feed.get](#get-apifeed-feedget)
- [Area `feed_keys`](#area-feed_keys)
  - [`POST /api/feed/keys` feed\_keys.create](#post-apifeedkeys-feed_keyscreate)
  - [`GET /api/feed/keys` feed\_keys.list](#get-apifeedkeys-feed_keyslist)
  - [`PATCH /api/feed/keys/{id}` feed\_keys.rename](#patch-apifeedkeysid-feed_keysrename)
  - [`DELETE /api/feed/keys/{id}` feed\_keys.revoke](#delete-apifeedkeysid-feed_keysrevoke)
- [Area `findings`](#area-findings)
  - [`GET /api/findings/{finding}` findings.get](#get-apifindingsfinding-findingsget)
- [Area `health`](#area-health)
  - [`GET /api/health/{component}` health.get](#get-apihealthcomponent-healthget)
  - [`GET /api/health` health.list](#get-apihealth-healthlist)
- [Area `ignore`](#area-ignore)
  - [`DELETE /api/settings/filters/ignore/{al_id}` ignore.clear](#delete-apisettingsfiltersignoreal_id-ignoreclear)
  - [`PUT /api/settings/filters/ignore/{al_id}` ignore.set](#put-apisettingsfiltersignoreal_id-ignoreset)
- [Area `last_seen`](#area-last_seen)
  - [`PUT /api/me/last-seen` last\_seen.set](#put-apimelast-seen-last_seenset)
  - [`POST /api/me/last-seen/undo` last\_seen.undo](#post-apimelast-seenundo-last_seenundo)
- [Area `library`](#area-library)
  - [`GET /api/library/counts` library.counts](#get-apilibrarycounts-librarycounts)
  - [`GET /api/library/export` library.export](#get-apilibraryexport-libraryexport)
  - [`GET /api/library` library.get](#get-apilibrary-libraryget)
- [Area `meta`](#area-meta)
  - [`GET /api/openapi.json` meta.openapi](#get-apiopenapijson-metaopenapi)
  - [`GET /api/reference` meta.reference](#get-apireference-metareference)
- [Area `overrides`](#area-overrides)
  - [`DELETE /api/overrides/{al_id}` overrides.delete](#delete-apioverridesal_id-overridesdelete)
  - [`GET /api/overrides/export` overrides.export](#get-apioverridesexport-overridesexport)
  - [`POST /api/overrides/import` overrides.import](#post-apioverridesimport-overridesimport)
  - [`GET /api/overrides` overrides.list](#get-apioverrides-overrideslist)
  - [`POST /api/overrides/{al_id}/preview` overrides.preview](#post-apioverridesal_idpreview-overridespreview)
  - [`PUT /api/overrides/{al_id}` overrides.save](#put-apioverridesal_id-overridessave)
- [Area `passes`](#area-passes)
  - [`DELETE /api/passes/{id}` passes.cancel](#delete-apipassesid-passescancel)
  - [`POST /api/passes` passes.start](#post-apipasses-passesstart)
- [Area `releases`](#area-releases)
  - [`GET /api/releases` releases.list](#get-apireleases-releaseslist)
- [Area `settings`](#area-settings)
  - [`GET /api/settings/{part}` settings.get](#get-apisettingspart-settingsget)
  - [`PUT /api/log-level` settings.log\_level](#put-apilog-level-settingslog_level)
  - [`PUT /api/settings/{part}` settings.save](#put-apisettingspart-settingssave)
  - [`POST /api/settings/connections/{arr}/test` settings.test\_connection](#post-apisettingsconnectionsarrtest-settingstest_connection)
- [Area `store`](#area-store)
  - [`GET /api/store/backup` store.backup](#get-apistorebackup-storebackup)
  - [`POST /api/store/verify` store.verify](#post-apistoreverify-storeverify)
- [Area `tags`](#area-tags)
  - [`GET /api/tags` tags.list](#get-apitags-tagslist)
- [Shapes](#shapes)
  - [Shape `Action`](#shape-action)
  - [Shape `Activity`](#shape-activity)
  - [Shape `ActivityFilter`](#shape-activityfilter)
  - [Shape `ActivityKind`](#shape-activitykind)
  - [Shape `ActivityRow`](#shape-activityrow)
  - [Shape `ActivityTotals`](#shape-activitytotals)
  - [Shape `Arr`](#shape-arr)
  - [Shape `ArrAPI`](#shape-arrapi)
  - [Shape `ArrConnection`](#shape-arrconnection)
  - [Shape `ArrConnectionSave`](#shape-arrconnectionsave)
  - [Shape `ArrFailure`](#shape-arrfailure)
  - [Shape `ArrFailure.arr_bad_answer`](#shape-arrfailurearr_bad_answer)
  - [Shape `ArrFailure.arr_changed`](#shape-arrfailurearr_changed)
  - [Shape `ArrFailure.arr_episodes_failed`](#shape-arrfailurearr_episodes_failed)
  - [Shape `ArrFailure.arr_not_sent`](#shape-arrfailurearr_not_sent)
  - [Shape `ArrFailure.arr_status`](#shape-arrfailurearr_status)
  - [Shape `ArrFailure.arr_timeout`](#shape-arrfailurearr_timeout)
  - [Shape `ArrFailure.arr_unauthorized`](#shape-arrfailurearr_unauthorized)
  - [Shape `ArrFailure.arr_unreachable`](#shape-arrfailurearr_unreachable)
  - [Shape `ArrFailure.arr_unsupported`](#shape-arrfailurearr_unsupported)
  - [Shape `ArrFailureCode`](#shape-arrfailurecode)
  - [Shape `ArrFailureReason`](#shape-arrfailurereason)
  - [Shape `ArrItem`](#shape-arritem)
  - [Shape `ArrTag`](#shape-arrtag)
  - [Shape `ArrTags`](#shape-arrtags)
  - [Shape `ArrWalkDetail`](#shape-arrwalkdetail)
  - [Shape `Bootstrap`](#shape-bootstrap)
  - [Shape `CancelState`](#shape-cancelstate)
  - [Shape `ChangeKind`](#shape-changekind)
  - [Shape `Changed`](#shape-changed)
  - [Shape `ChecksSettings`](#shape-checkssettings)
  - [Shape `ChecksSettingsInput`](#shape-checkssettingsinput)
  - [Shape `Component`](#shape-component)
  - [Shape `ComponentKind`](#shape-componentkind)
  - [Shape `ConnectionCheck`](#shape-connectioncheck)
  - [Shape `ConnectionCheck.connected`](#shape-connectioncheckconnected)
  - [Shape `ConnectionCheck.failed`](#shape-connectioncheckfailed)
  - [Shape `ConnectionOutcome`](#shape-connectionoutcome)
  - [Shape `ConnectionReason`](#shape-connectionreason)
  - [Shape `ConnectionTest`](#shape-connectiontest)
  - [Shape `ConnectionsSave`](#shape-connectionssave)
  - [Shape `ConnectionsSettings`](#shape-connectionssettings)
  - [Shape `Copy`](#shape-copy)
  - [Shape `CopyChecked`](#shape-copychecked)
  - [Shape `CopyChecked.error`](#shape-copycheckederror)
  - [Shape `CopyChecked.gone`](#shape-copycheckedgone)
  - [Shape `CopyChecked.same`](#shape-copycheckedsame)
  - [Shape `CopyChecked.updated`](#shape-copycheckedupdated)
  - [Shape `CopyDismissal`](#shape-copydismissal)
  - [Shape `CopyGrabs`](#shape-copygrabs)
  - [Shape `CopyHistory`](#shape-copyhistory)
  - [Shape `CopyJudgement`](#shape-copyjudgement)
  - [Shape `CopyOffers`](#shape-copyoffers)
  - [Shape `CopyPreview`](#shape-copypreview)
  - [Shape `CopyRelease`](#shape-copyrelease)
  - [Shape `CopyScope`](#shape-copyscope)
  - [Shape `CopyShape`](#shape-copyshape)
  - [Shape `CredentialSecret`](#shape-credentialsecret)
  - [Shape `CredentialsDetail`](#shape-credentialsdetail)
  - [Shape `Dismissal`](#shape-dismissal)
  - [Shape `DismissalBulkClear`](#shape-dismissalbulkclear)
  - [Shape `DismissalBulkResult`](#shape-dismissalbulkresult)
  - [Shape `DismissalBulkSet`](#shape-dismissalbulkset)
  - [Shape `DismissalItem`](#shape-dismissalitem)
  - [Shape `DismissalOutcome`](#shape-dismissaloutcome)
  - [Shape `DismissalResult`](#shape-dismissalresult)
  - [Shape `DismissalSet`](#shape-dismissalset)
  - [Shape `DisplaySettings`](#shape-displaysettings)
  - [Shape `DisplaySettingsInput`](#shape-displaysettingsinput)
  - [Shape `Entry`](#shape-entry)
  - [Shape `EntryChecked`](#shape-entrychecked)
  - [Shape `EntryGrabs`](#shape-entrygrabs)
  - [Shape `EnvelopeField`](#shape-envelopefield)
  - [Shape `EnvelopeRange`](#shape-enveloperange)
  - [Shape `EpisodeRef`](#shape-episoderef)
  - [Shape `ExportFormat`](#shape-exportformat)
  - [Shape `Feed`](#shape-feed)
  - [Shape `FeedKey`](#shape-feedkey)
  - [Shape `FeedKeyCreated`](#shape-feedkeycreated)
  - [Shape `FeedKeyName`](#shape-feedkeyname)
  - [Shape `FeedKeys`](#shape-feedkeys)
  - [Shape `FeedScope`](#shape-feedscope)
  - [Shape `FeedWithheld`](#shape-feedwithheld)
  - [Shape `FiltersSettings`](#shape-filterssettings)
  - [Shape `FiltersSettingsInput`](#shape-filterssettingsinput)
  - [Shape `Finding`](#shape-finding)
  - [Shape `FindingLink`](#shape-findinglink)
  - [Shape `Flag`](#shape-flag)
  - [Shape `GateCode`](#shape-gatecode)
  - [Shape `GateHealth`](#shape-gatehealth)
  - [Shape `GatePool`](#shape-gatepool)
  - [Shape `GateState`](#shape-gatestate)
  - [Shape `GrabRecord`](#shape-grabrecord)
  - [Shape `GrabSource`](#shape-grabsource)
  - [Shape `GrabState`](#shape-grabstate)
  - [Shape `HarvestLatch`](#shape-harvestlatch)
  - [Shape `Health`](#shape-health)
  - [Shape `HealthDetail`](#shape-healthdetail)
  - [Shape `HealthState`](#shape-healthstate)
  - [Shape `HiddenReason`](#shape-hiddenreason)
  - [Shape `Holds`](#shape-holds)
  - [Shape `IgnoreSaved`](#shape-ignoresaved)
  - [Shape `IndexerSave`](#shape-indexersave)
  - [Shape `IndexerSettings`](#shape-indexersettings)
  - [Shape `KeyVerdict`](#shape-keyverdict)
  - [Shape `LastChange`](#shape-lastchange)
  - [Shape `LastSeen`](#shape-lastseen)
  - [Shape `LastSeenSet`](#shape-lastseenset)
  - [Shape `LastSeenUndo`](#shape-lastseenundo)
  - [Shape `Library`](#shape-library)
  - [Shape `LibraryCopy`](#shape-librarycopy)
  - [Shape `LibraryCounts`](#shape-librarycounts)
  - [Shape `LibraryFacets`](#shape-libraryfacets)
  - [Shape `LibraryFilter`](#shape-libraryfilter)
  - [Shape `LibrarySort`](#shape-librarysort)
  - [Shape `LogLevel`](#shape-loglevel)
  - [Shape `LogLevelSet`](#shape-loglevelset)
  - [Shape `Mapping`](#shape-mapping)
  - [Shape `MatchedBy`](#shape-matchedby)
  - [Shape `NeedFilter`](#shape-needfilter)
  - [Shape `Notice`](#shape-notice)
  - [Shape `NoticeKind`](#shape-noticekind)
  - [Shape `Numbering`](#shape-numbering)
  - [Shape `OIDCHeld`](#shape-oidcheld)
  - [Shape `OIDCSave`](#shape-oidcsave)
  - [Shape `OIDCSettings`](#shape-oidcsettings)
  - [Shape `OfferVerdict`](#shape-offerverdict)
  - [Shape `Only`](#shape-only)
  - [Shape `OpenCheck`](#shape-opencheck)
  - [Shape `Override`](#shape-override)
  - [Shape `OverrideBody`](#shape-overridebody)
  - [Shape `OverridePreview`](#shape-overridepreview)
  - [Shape `OverrideRemoved`](#shape-overrideremoved)
  - [Shape `OverrideRow`](#shape-overriderow)
  - [Shape `OverrideSaved`](#shape-overridesaved)
  - [Shape `Overrides`](#shape-overrides)
  - [Shape `OverridesImport`](#shape-overridesimport)
  - [Shape `OverridesImported`](#shape-overridesimported)
  - [Shape `PassCancelled`](#shape-passcancelled)
  - [Shape `PassKind`](#shape-passkind)
  - [Shape `PassPhase`](#shape-passphase)
  - [Shape `PassStart`](#shape-passstart)
  - [Shape `PassStarted`](#shape-passstarted)
  - [Shape `PhaseDuration`](#shape-phaseduration)
  - [Shape `PlaceCause`](#shape-placecause)
  - [Shape `ProwlarrClass`](#shape-prowlarrclass)
  - [Shape `ProwlarrDetail`](#shape-prowlarrdetail)
  - [Shape `ProwlarrFailures`](#shape-prowlarrfailures)
  - [Shape `QueuedPass`](#shape-queuedpass)
  - [Shape `RangeUnit`](#shape-rangeunit)
  - [Shape `ReleaseCopy`](#shape-releasecopy)
  - [Shape `ReleaseItem`](#shape-releaseitem)
  - [Shape `ReleaseStatus`](#shape-releasestatus)
  - [Shape `Releases`](#shape-releases)
  - [Shape `RestoreItem`](#shape-restoreitem)
  - [Shape `RunOutcome`](#shape-runoutcome)
  - [Shape `RunRow`](#shape-runrow)
  - [Shape `RunningPass`](#shape-runningpass)
  - [Shape `Scope`](#shape-scope)
  - [Shape `SeaDexFilter`](#shape-seadexfilter)
  - [Shape `SeaDexRecord`](#shape-seadexrecord)
  - [Shape `SeaDexRelease`](#shape-seadexrelease)
  - [Shape `SearchNote`](#shape-searchnote)
  - [Shape `SecretChange`](#shape-secretchange)
  - [Shape `SecretEntry`](#shape-secretentry)
  - [Shape `SecretState`](#shape-secretstate)
  - [Shape `SecurityLogKind`](#shape-securitylogkind)
  - [Shape `SecuritySave`](#shape-securitysave)
  - [Shape `SecuritySettings`](#shape-securitysettings)
  - [Shape `SeenFilter`](#shape-seenfilter)
  - [Shape `Settings`](#shape-settings)
  - [Shape `SettingsSave`](#shape-settingssave)
  - [Shape `SettingsSaved`](#shape-settingssaved)
  - [Shape `SinceMark`](#shape-sincemark)
  - [Shape `SkippedArr`](#shape-skippedarr)
  - [Shape `StartKind`](#shape-startkind)
  - [Shape `StoreVerify`](#shape-storeverify)
  - [Shape `Tag`](#shape-tag)
  - [Shape `TagState`](#shape-tagstate)
  - [Shape `Tags`](#shape-tags)
  - [Shape `TrackerFilter`](#shape-trackerfilter)
  - [Shape `UnreachableCause`](#shape-unreachablecause)
  - [Shape `UnreadSeries`](#shape-unreadseries)
  - [Shape `Upstream`](#shape-upstream)
  - [Shape `Verdict`](#shape-verdict)
  - [Shape `Work`](#shape-work)

## Overview

The API the seadex-scout web UI and scripts call. A session or an API key with the read, operate or admin scope.

## Shared concepts

### The error envelope

Every refusal is one JSON object of at most 65,536 bytes (`MaxEnvelopeBytes` in Go, `MAX_ENVELOPE_BYTES` in TypeScript), decoded from its bytes by the same rules in Go (`DecodeEnvelope`) and TypeScript (`decodeEnvelope`)\: UTF-8 text with no byte order mark, nested at most 10,000 deep, naming no member twice in any object ([RFC 7493](https://www.rfc-editor.org/rfc/rfc7493) section 2.3), and each integer member written as that integer, so `1.00000000000000001` is no `retry_after_ms`. A reader reads an error body to that budget at most and treats a longer one as a failed read; the binder cuts a refusal's `fields` to fit it. The budget is apart from any download limit.

Its members are\:

- `code`\: required, one or more lowercase ASCII letters, digits and `_`.
- `message`\: required, at most 4 KiB.
- `remediation`\: required, at most 4 KiB.
- `request_id`\: required, this request's id, except that a replayed answer keeps the first request's.
- `reason`\: optional, the same grammar as `code`, at most 64 bytes.
- `fields`\: optional, at most 100 entries of `path`, `code`, `message` and, only on code `range`, `range`\: `of` (`value`, `characters`, `bytes` or `items`) with optional `min` and `max`, integers within ±(2^53 - 1) and `min` at most `max`. The writer writes a `path` in errcode's grammar (dotted members, each an ASCII letter then letters, digits and `_` in the case the row declares, each with optional `[...]` elements of 1 to 128 bytes), a `code` that is one of errcode's eight field codes or a code of the row's union, and the `message` itself\: one fixed sentence per field code, or the row code's remediation.
- `retry_after_ms`\: optional, an integer from 0 to 2^53 - 1; `idempotency_in_flight` always carries it.
- `upstream`\: optional, `service` in the same grammar, `status` from 100 to 599, `message` at most 512 bytes.
- `detail`\: optional, the code's typed detail\: a JSON object with at most 100 members per object and 100 items per array, nested at most 8 deep (the detail itself is 1), at most 4 KiB as RFC 8785 encodes it, and every string, member names included, one line of at most 512 bytes.

A member present as `null` breaks its rule, and an unknown member is ignored. `internal_error` carries the message `internal error` and nothing else. A fault before a row's handler was called (a store lookup that panicked, a wiring bug, a reader's panic) answers `internal_not_run` (500, `no_effect`) instead, so `internal_error` always means the request may have run. A code answered before the binder read a `Keyed` row's idempotency slot carries `pre_lookup` beside `no_effect` in the document's `x-error-codes`\: it reports nothing about the key, so a resend under the same key may run. Until the binder reads the slot, a code without `pre_lookup` answers `internal_not_run`, and a row's own code is never `pre_lookup`. `upstream.message` is another service's text\: no code or remediation depends on it.

`outcome_unknown` (502) answers a write whose effect is not known\: it may have run, so the person reads its result before sending it again. A row's union holds it exactly when the row can answer it. On a `Keyed` row the binder answers it to a run whose outcome the store does not establish, to that run's waiters and to every later request on the key until the run's `Expires`, so the write never runs twice, unless the store then holds the record that run wrote, which replays; it is httpwire's own code, never kept from a handler. Whether a `Keyed` client resends under the same `Idempotency-Key` is the client's choice. Any other write answers it through an `Owners` mapping that sends a store's unknown-commit error to it. A row that records an outside write's state answers a success naming that state, never `outcome_unknown`.

### The wire version

Every answer carries `Wire-Version`, whatever a handler set. A write may send it too\: a write that names another one answers `wire_mismatch` (409), and so does a `Keyed` write naming none; any other request naming none passes. The binder answers `wire_mismatch` before any handler, so a client reads it as a refusal with `no_effect` and `pre_lookup` whatever the document says; any other answer to a write under another version is unknown to it.

The wire version is the first 16 lowercase hex characters of the SHA-256 of the committed document's bytes. Any edit to them moves it, a description's or the layout's included, so a docs-only release makes an open client reload once.

### Request ids

`X-Request-Id` goes both ways. An answer's id is the context's id, else a valid inbound one, else a fresh one. Every answer carries this request's id, whatever a handler set, and a refusal's `request_id` is the same id, except that a replayed answer keeps the first request's.

### Accounts

`Account-Expect` is a request header\: one sf-string naming the account the request was built for, `""` signed out. A malformed one, two field lines, one naming another account than the principal's, `""` from a principal that is not signed out (an API key included), any value from a principal with no account hint, or none on a session's write or on any write to a row that signs a principal in or out, answers `account_mismatch` (409); any other request naming none passes.

`Account-Hint` is an answer header\: an sf-string naming a protected row's session account, `""` for a key, on every answer written once the principal is resolved, a replay, the guard's refusal and `account_mismatch` included, whatever a handler set. A sign-in or sign-out answer names the account it leaves signed in. A `Public` row reads no account, so its other answers carry none, and the client keeps the hint it last read; so does an answer written before the principal is resolved (the client floor, routing, the cross-origin check) and `accounts_unavailable`.

### Request bodies

A row takes no request body, a JSON body or a bytes body of the media types its operation's `requestBody` lists. A bytes body is required\: an empty one answers `bad_body` (400) before the handler runs. One sent as another media type, or with two `Content-Type` field lines, answers `unsupported_media_type` (415); one declaring a length over the row's cap answers `body_too_large` (413) before the handler runs, and one that passes the cap while the handler reads it `upload_over_cap` (413, which may have run).

A JSON body is sent with `Content-Type: application/json` (a charset, if given, is `utf-8`); anything else answers `unsupported_media_type` (415). It must be one JSON value of UTF-8 text naming no member twice ([RFC 8259](https://www.rfc-editor.org/rfc/rfc8259) sections 4 and 8\: an unpaired surrogate escape is refused too), else `bad_body`; a Unicode noncharacter, literal or escaped, is admitted as sent. It is then decoded into the row's type, which admits no member the type does not declare, and a refusal there answers `invalid_body` (400). A path value outside its type answers `invalid_path` (404).

### Pages

A List row's query takes `cursor` (at most 1,416 bytes) and `limit` (1 to 200, 50 when absent). Its answer is\:

```json
{"items": [{"id": "j1"}, {"id": "j2"}], "offset": 2, "total": 5, "next_cursor": "...", "prev_cursor": "..."}
```

`offset` is the count of items before the page's first and `total` the count matching the query at this read, at most 999,999,999,999,999. `prev_cursor` is absent exactly when `offset` is 0, and `next_cursor` exactly when the page ends at `total`. A `prev_cursor` answers the `limit` items before the page in list order, or the first page when fewer precede it. The server refuses, as `internal_error`, a page that breaks these rules, a page holding more items than the request's `limit`, and a page with no items that names a `next_cursor`, which a client following cursors would read forever.

A cursor is a [go/sealed](https://github.com/cplieger/go/tree/main/sealed) value that expires in 24 hours\: its payload is a direction byte and a position of at most 1,024 bytes, so a cursor is at most `sealed.ExpiringLen(1 + 1,024)`, 1,416 bytes, and a URI holding one stays under the 8,000 octets RFC 9110 section 4.1 asks every recipient to support. A longer value is refused before it is opened. Its purpose binds it to the row, the values of the row's path wildcards, the query parameters other than the page's and the request headers the row declares, each as the request sent it, and the owner `WithCursorOwner` names, so every session of one person opens it on the same list and nobody else does. Its purposes are named under `httpwire/`, so an app's own purposes on the same sealer, named under the app's module, never equal one. The sealer is `WithSealer`'s, such as a key file's `Sealer`, so cursors outlive a restart; without it, `New` uses `sealed.NewEphemeral`, and cursors stop opening at a restart. A cursor that does not open answers `cursor_invalid`, and the client reads the list again from its first page. A key `Rotate` leaves open cursors opening, since the previous key still opens what it sealed; after `Retire` they answer `cursor_invalid`. A sealer that holds no key, such as the `Sealer` of a key file not yet created or already closed, answers every list read `sealing_key_unavailable` (503) before its handler runs, with a 5 s `Retry-After`; the code is `no_effect` and `pre_lookup`, and every `List` row's union holds it. No other row holds it\: a key lost after the check is a handler failure, `internal_error`.

`Seal` and `Open` use the same sealer for a handle bound to one purpose and one credential, which opens until the ttl `Seal` was given.

### Tags and If-Match

An `IfMatch` row takes one `If-Match` header holding one quoted tag\: missing is `if_match_required` (428), malformed `if_match_invalid`, another tag `stale_version` (412).

A tag is the store's own text, opaque to httpwire\: any run of visible ASCII other than `"` (an RFC 9110 section 8.8.3 strong entity-tag's characters, obs-text left out), sent inside `If-Match`'s quotes and answered in a read's `tag` field. httpwire hands an `IfMatch` row's handler the text inside the quotes, and the handler answers `stale_version` unless it equals the store's current tag byte for byte. A tag that an older file puts back after a restore must not match one read before, so the store keeps its revisions increasing across a restore, or puts its own epoch in the tag.

### Streams and the change feed

A `Stream` row answers `text/event-stream`, the [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html) format. Its operation's 200 lists each event it sends under `x-events`, with the event's name and the schema of its `data`, one JSON value.

The change feed is the one stream whose operation carries `x-feed`, naming the version of its frame format; [feedwire](https://github.com/cplieger/go/tree/main/sse/feedwire) describes its `changed` and `listening` frames. Every 2xx of a row with `Changes` carries `Feed-Position`, the feed's position taken before the read\: an [RFC 9651](https://www.rfc-editor.org/rfc/rfc9651) dictionary with one member per source, such as `store=1234;epoch="9f2c4e1a7b3d5f60819a2b3c4d5e6f70"`.

### Caching, waits and HTTP versions

Every answer carries `Cache-Control: no-store`, refusals, replays and bodiless answers included, whatever a handler set.

A refusal that carries a wait carries `Retry-After` in whole seconds, rounded up; the envelope's `retry_after_ms` gives the exact wait. A code whose catalog entry has a delay always carries that one\: 5 seconds for `store_unavailable`, `accounts_unavailable` and `sealing_key_unavailable`, 60 for `idempotency_store_full`.

A row may also take request headers of its own, each an `in: header` parameter of its operation. A header name matches in any case. Each takes one value, and a required one missing, one sent twice, or a value outside its schema answers `bad_header` (400) with no `fields`, since a header name is never a field path. No row takes `Wire-Version`, `Account-Expect`, `X-Request-Id`, `Idempotency-Key`, `If-Match`, `If-None-Match`, a credential, body framing or connection header, or the client version header as its own.

A `Raw` row answers over HTTP/1.1 or HTTP/2 only\: an HTTP/1.0 request to one answers `http11_required` (426, `no_effect` and `pre_lookup`) with `Upgrade: HTTP/1.1` and `Connection: Upgrade, close`, since HTTP/1.0 reads a closed connection as the answer's end and a cut download would read as whole. Every other row serves HTTP/1.0.

### How the TypeScript client reads an answer

`clientRequest` answers by the first of these rules that applies, and a failure is returned, never thrown.

#### Rule 1

`invalid`, with nothing sent\: an `undefined` spec; a spec whose method and path, as URL parsing resolves it with its dot segments, do not match its `route` (a HEAD matches its GET row's route, each `{name}` one non-empty segment, the path on the page's origin without userinfo); an `answers` status outside 2xx, `ifNoneMatch` on a method other than GET, a header `Headers` refuses, one named twice in any case, or one the transport sets; `replay` on a GET or HEAD, beside `setsAccount` or `ifNoneMatch`, or with a bytes body or answer; a spec with `replay` and no `opts.key` or one that is not 22 to 255 base64url characters, or without `replay` and with an `opts.key`; a `wire` that is not 16 lowercase hex digits; and an `opts.expect` that is no sf-string.

#### Rule 2

`network`, `timeout`, `cancelled`\: `network` and `timeout` mean no answer arrived; `cancelled` is the caller's signal firing, or an answer discarded because the signed-in account changed during the call (any answer to a read, or a write's 2xx or 3xx). `sent` is false only when the signal or the timeout had already fired before `fetch` was called; on a write, `sent: true` leaves the outcome unknown.

#### Rule 3

A redirect, either the browser's opaque one (the status-0 answer with no headers that is all `redirect: "manual"` lets a script see) or the 301, 302, 303, 307 or 308 itself in a runtime that does not filter it, such as Node\: `unexpected`, status 0.

#### Rule 4

Authority, before any success, 304 or envelope. Rules 5 to 7 read only an answer carrying a well-formed `Wire-Version`, which on a write must equal the spec's `wire` it sent. An answer with none, a malformed one, two combined (`a, b`), or on a write one other than the spec's `wire`, is `unexpected` with its status, a 304 or an envelope included. The one exception is a write's JSON 409 under another well-formed version whose envelope's code is `wire_mismatch`\: the binder answers it before any handler under every version, so it is `http` and the write ran nothing. A well-formed other version on a GET or HEAD is accepted and tells the page a new API version is out.

#### Rule 5

304 to a spec carrying `ifNoneMatch` (sent as `If-None-Match`)\: `{ok: true, status: 304, notModified: true, headers}`, before any success check or body read. A 304 to any other spec is `decode`.

#### Rule 6

A 2xx in `spec.answers`\: its body is decoded with `decode(body, response.status)`, read as `answers` declares for that status\: a `Blob` for `bytes`, the parsed JSON for `json`, `undefined` for `none`, which must be empty. A `types` entry carries no parameters, and the transport compares a media type by type and subtype alone. JSON is read as UTF-8 with a fatal decoder and refused when it names a member twice or holds a number token that rounds onto an integer it does not spell (`9007199254740993`). A wrong media type or a `decode` that throws is `decode`.

#### Rule 7

A 4xx or 5xx envelope\: `http` when `spec.codes` lists its code and `refused` otherwise, keeping its status, code and envelope. An `http` result also carries the envelope's `upstream` and `detail` when the envelope has them, and never invents one it lacks.

#### Rule 8

Any other 4xx or 5xx\: `unexpected`, with its status.

#### Rule 9

Anything else, such as an undeclared 2xx or a 300\: `decode`.

#### Body reads that fail

A body read that fails after the headers, under rule 6 or 7, is `truncated`, or `cancelled` or `timeout` when the caller's signal or the timeout aborted it.

## Area `activity`

The activity log\: passes and the grabs of the last week, newest first, one page at a time.

### `GET /api/activity` activity.list

The activity log

Finished runs and the grabs of the last week, newest first, one page at a time. kind, given once per kind, keeps pass or grab rows; entry keeps one AniList id's grabs; since=mark keeps the rows after the time of the owner's mark and adds totals.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of activity.list

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `entry` | query | no | integer | `1` to `2147483647` | |
| `since` | query | no | [`SinceMark`](#shape-sincemark) | | |
| `kind` | query | no | array of [`ActivityFilter`](#shape-activityfilter) | `1` to `2` items; unique items; one name=value per element | |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of activity.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Activity`](#shape-activity) |

Errors of activity.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_query` | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| 400 | `cursor_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Read the list again from its first page, without a cursor. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `sealing_key_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the server's sealing key to load, then retry. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `arr_tags`

The tag labels the arrs' last walks returned.

### `GET /api/arr-tags` arr\_tags.list

The arrs' tags

The union of the arrs' tag labels as each arr's last walk returned them, each label with the arrs that have it.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of arr\_tags.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ArrTags`](#shape-arrtags) |

Errors of arr\_tags.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `bootstrap`

What every web UI page reads first\: the owner's display settings, last-visit mark, the scan deadline and the public origin.

### `GET /api/bootstrap` bootstrap.get

What every page reads first

The owner's display settings, last-visit mark, the scan deadline and the public origin. The answer's Link header names this API's OpenAPI document (rel="service-desc").

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of bootstrap.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Bootstrap`](#shape-bootstrap) |

Errors of bootstrap.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `dismissals`

Dismissing a copy's finding until SeaDex changes it, one copy or many, and showing a dismissed copy again.

### `POST /api/triage/dismissals/restore` dismissals.bulk\_clear

Show many copies again

Deletes the dismissals of 1 to 500 copies in one transaction and answers each item's outcome in body order\: restored, or not\_found when the copy had none; skipped counts the not\_found items. 400 duplicate\_item when a copy is listed twice, which writes nothing.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Request body\: JSON [`DismissalBulkClear`](#shape-dismissalbulkclear)

Parameters of dismissals.bulk\_clear

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of dismissals.bulk\_clear

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DismissalBulkResult`](#shape-dismissalbulkresult) |

Errors of dismissals.bulk\_clear

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `duplicate_item` | yes | no | | [the error envelope](#the-error-envelope) | List each copy once. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/triage/dismissals` dismissals.bulk\_set

Dismiss many copies

Dismisses 1 to 500 copies in one transaction and answers each item's outcome in body order\: dismissed, changed (its release\_key moved), nothing\_to\_dismiss or not\_found; skipped counts the items not dismissed. 400 duplicate\_item when a copy is listed twice; 400 invalid\_body when the body lists no item or more than 500, or a key that is not 32 lowercase hexadecimal characters (field code bad\_release\_key); each writes nothing.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Request body\: JSON [`DismissalBulkSet`](#shape-dismissalbulkset)

Parameters of dismissals.bulk\_set

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of dismissals.bulk\_set

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`DismissalBulkResult`](#shape-dismissalbulkresult) |

Errors of dismissals.bulk\_set

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `bad_release_key` | yes | no | | [the error envelope](#the-error-envelope) | Send release\_key as 32 lowercase hexadecimal characters. |
| 400 | `duplicate_item` | yes | no | | [the error envelope](#the-error-envelope) | List each copy once. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `DELETE /api/triage/dismissals/{al_id}/{arr}` dismissals.clear

Show a dismissed copy again

Deletes the copy's dismissal. 204 whether or not it had one.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Parameters of dismissals.clear

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `arr` | path | yes | [`Arr`](#shape-arr) | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of dismissals.clear

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of dismissals.clear

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `PUT /api/triage/dismissals/{al_id}/{arr}` dismissals.set

Dismiss a copy's finding until SeaDex changes

Hides the copy's current finding until SeaDex's recommendation for it changes. release\_key is the copy's release\_key as read, 32 lowercase hexadecimal characters, else 400 invalid\_body with field code bad\_release\_key. A repeat with the stored key answers the stored dismissal and keeps its first at. 404 not\_found when no copy has the id and arr; 409 nothing\_to\_dismiss when the copy holds no finding; 409 finding\_changed when its release\_key is no longer the one sent. Alerts for the copy still fire.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Request body\: JSON [`DismissalSet`](#shape-dismissalset)

Parameters of dismissals.set

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `arr` | path | yes | [`Arr`](#shape-arr) | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of dismissals.set

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Dismissal`](#shape-dismissal) |

Errors of dismissals.set

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `bad_release_key` | yes | no | | [the error envelope](#the-error-envelope) | Send release\_key as 32 lowercase hexadecimal characters. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `finding_changed` | yes | no | | [the error envelope](#the-error-envelope) | Reload the entry; SeaDex's recommendation changed. |
| 409 | `nothing_to_dismiss` | yes | no | | [the error envelope](#the-error-envelope) | Reload the entry; it has no finding to dismiss. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `display`

Saving the owner's display settings.

### `PUT /api/me/display` display.save

Save the display settings

Saves the Display part with its version raised; If-Match names the tag the part was read with, else 412 stale\_version. Answers the part as GET /api/settings/display then answers it. 422 settings\_invalid lists the refused fields.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Request body\: JSON [`DisplaySettingsInput`](#shape-displaysettingsinput)

Parameters of display.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of display.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SettingsSaved`](#shape-settingssaved) |

Errors of display.save

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `if_match_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Send If-Match as the quoted tag a read of the row returned. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `settings_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the settings listed in fields and save again. |
| 428 | `if_match_required` | yes | yes | | [the error envelope](#the-error-envelope) | Read the row, then resend with If-Match set to the tag the read returned. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `entries`

One AniList entry with its copies, their whole history of grabs, a re-check of that entry, and a read-only check of its copies against their arrs.

### `GET /api/entries/{al_id}` entries.get

One AniList entry

The entry's copies (hidden ones included), dismissals, SeaDex record, mapping, arr items, override and each copy's grabs of the last week. It asks no arr. 404 not\_found when nothing the store holds names the id.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of entries.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |

Answers of entries.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Entry`](#shape-entry) |

Errors of entries.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/entries/{al_id}/grabs` entries.grabs

Every grab of one entry

Each copy's grabs, newest first\: every one its arr's history knows of the title, and the web UI's own of the last week. Each read asks the entry's arrs, both at once and for at most 10 seconds. history\_unavailable says that the arr did not answer, so the list holds what the app knows itself. 404 not\_found when nothing the store holds names the id.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of entries.grabs

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |

Answers of entries.grabs

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`EntryGrabs`](#shape-entrygrabs) |

Errors of entries.grabs

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/entries/{al_id}/recheck` entries.recheck

Re-check one entry

Queues a pass of kind entry and answers 202\: the entry's SeaDex record and arr items read fresh, and its copies and every other copy naming a re-read item judged again; an item the arr no longer has is deleted with every copy naming it and their dismissals. 409 job\_running, with no pass in the body and nothing queued, while a re-check of the same entry or a full check is queued or running; GET /api/health's work names it. 404 not\_found when nothing the store holds names the id; 503 queue\_full when the queue is full.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Parameters of entries.recheck

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of entries.recheck

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`PassStarted`](#shape-passstarted) |

Errors of entries.recheck

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 404 | `pass_not_found` | yes | no | | [the error envelope](#the-error-envelope) | The pass has ended or never existed; read GET /api/activity. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `job_running` | yes | no | | [the error envelope](#the-error-envelope) | Retry once the conflicting job finishes. |
| 409 | `pass_publishing` | yes | no | | [the error envelope](#the-error-envelope) | The pass is publishing, which a cancel does not stop; read GET /api/activity for its result. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `queue_full` | yes | no | | [the error envelope](#the-error-envelope) | Retry after the running passes finish. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/entries/{al_id}/verify` entries.verify

Check an entry's copies against their arrs

Reads each copy's arr item by id with its files, and a Sonarr series' episode list, one copy at a time with 10 seconds each, and answers per copy\: same, updated with what the arr returned, gone when the arr no longer has the item, or error with the arr failure. It writes nothing and sends the arrs only reads; every call reads the arrs again. When any copy answers updated or gone it queues the entry's re-check, which writes what changed; while a re-check of the entry or a full check is queued or running nothing new is queued; a queued one reads the arrs after this check, and opening the entry again once a running one ends queues the re-check. 404 not\_found when nothing the store holds names the id; 503 queue\_full when the re-check cannot be queued.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Parameters of entries.verify

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of entries.verify

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`EntryChecked`](#shape-entrychecked) |

Errors of entries.verify

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 404 | `pass_not_found` | yes | no | | [the error envelope](#the-error-envelope) | The pass has ended or never existed; read GET /api/activity. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `job_running` | yes | no | | [the error envelope](#the-error-envelope) | Retry once the conflicting job finishes. |
| 409 | `pass_publishing` | yes | no | | [the error envelope](#the-error-envelope) | The pass is publishing, which a cancel does not stop; read GET /api/activity for its result. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `queue_full` | yes | no | | [the error envelope](#the-error-envelope) | Retry after the running passes finish. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `events`

The live stream of change events that tell the web UI which views to read again.

### `GET /api/events` events.stream

Live change events

A text/event-stream sending one changed frame per commit that changes a kind, {store\_epoch, rev, kinds}, and {store\_epoch, kinds} with no rev naming an in-memory kind\: store\_health when the store's own health changes, run\_progress when the pass queue or the running pass's phase or step changes, gate\_state when an upstream's gate changes, after each of which GET /api/health is read again, and grabs when what an arr says of its downloads changes. A caller holding (E, R) ignores a frame of epoch E with rev \<= R and otherwise reads again each view holding a kind the frame names; a frame of another epoch means reading every view again. Holding the stream is not session activity. It ends with its session or key\: at a sign-out, revoke or expiry.

Access\: an API key with scope `read`, not counted as session activity

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of events.stream

| Status | Answer |
| --- | --- |
| 200 OK | an event stream (`text/event-stream`) of the events below |

Events of events.stream

| Event | Data |
| --- | --- |
| `changed` | [`Changed`](#shape-changed) |

Errors of events.stream

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `held_limit` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for an open request or stream to end, then retry. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |

## Area `feed`

The Torznab feed's current snapshot.

### `GET /api/feed` feed.get

The feed snapshot

What the Torznab feed serves now\: each scope's setup and served item count, and the publish that built it.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of feed.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Feed`](#shape-feed) |

Errors of feed.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `feed_keys`

The keys the arrs read the Torznab feed with\: listing, creating, renaming and revoking them. A feed key is not an API key.

### `POST /api/feed/keys` feed\_keys.create

Create a feed key

Mints a feed key named name, 1 to 64 bytes once trimmed, and answers it as GET /api/feed/keys lists it plus key, the key itself, which no later answer carries. 409 feed\_key\_name\_taken when another usable key has the name, ignoring case.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Shown once\: the answer carries a secret shown once, which no later call answers again

Request body\: JSON [`FeedKeyName`](#shape-feedkeyname)

Parameters of feed\_keys.create

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of feed\_keys.create

| Status | Answer |
| --- | --- |
| 201 Created | JSON [`FeedKeyCreated`](#shape-feedkeycreated) |

Errors of feed\_keys.create

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `feed_key_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Name the key with 1 to 64 bytes once trimmed. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `feed_key_name_taken` | yes | no | | [the error envelope](#the-error-envelope) | Pick a name no other usable feed key has, ignoring case. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/feed/keys` feed\_keys.list

The feed keys

Each feed key's name, display prefix and suffix, and when it was created, last used and revoked. A key never crosses.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Answers of feed\_keys.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`FeedKeys`](#shape-feedkeys) |

Errors of feed\_keys.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `PATCH /api/feed/keys/{id}` feed\_keys.rename

Rename a feed key

Sets the key's name, 1 to 64 bytes once trimmed, and answers the key. The key itself is unchanged. 409 feed\_key\_name\_taken when another usable key has the name, ignoring case; 404 not\_found for an unknown id.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Request body\: JSON [`FeedKeyName`](#shape-feedkeyname)

Parameters of feed\_keys.rename

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of feed\_keys.rename

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`FeedKey`](#shape-feedkey) |

Errors of feed\_keys.rename

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `feed_key_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Name the key with 1 to 64 bytes once trimmed. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `feed_key_name_taken` | yes | no | | [the error envelope](#the-error-envelope) | Pick a name no other usable feed key has, ignoring case. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `DELETE /api/feed/keys/{id}` feed\_keys.revoke

Revoke a feed key

Revokes the key and answers it with revoked\_at; the feed refuses it from its next request. A repeat answers the first revocation. 404 not\_found for an unknown id.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Parameters of feed\_keys.revoke

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of feed\_keys.revoke

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`FeedKey`](#shape-feedkey) |

Errors of feed\_keys.revoke

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `feed_key_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Name the key with 1 to 64 bytes once trimmed. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `feed_key_name_taken` | yes | no | | [the error envelope](#the-error-envelope) | Pick a name no other usable feed key has, ignoring case. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `findings`

One finding an alert told of, by the id the alert carries.

### `GET /api/findings/{finding}` findings.get

One finding an alert told of

The finding whose id the alert and its series carry as the label finding\: what SeaDex recommends, why, the links, and when the alert started, as they were then, with resolved\_at once it has ended. 404 not\_found for an unknown id and for a finding that was there at the first check, which no alert tells of.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of findings.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `finding` | path | yes | string | exactly `12` bytes | |

Answers of findings.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Finding`](#shape-finding) |

Errors of findings.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `health`

Each health component's state, the notices that stand, and the pass queue.

### `GET /api/health/{component}` health.get

One health component

The component named by an id from GET /api/health, escaped as one path segment, with the facts of its kind. 404 not\_found for an id the configuration does not hold.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of health.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `component` | path | yes | string | `1` to `256` bytes | |

Answers of health.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`HealthDetail`](#shape-healthdetail) |

Errors of health.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/health` health.list

Every health component

Each component's state, reason and since, with its arr failure where it has one, and the notices that stand, such as a store restore of the last 7 days; and the executor's work from its memory\: the running pass's id, kind, phase, step and start, and each queued request's id and kind.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of health.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Health`](#shape-health) |

Errors of health.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `ignore`

Adding an AniList entry to the ignore list, which leaves its copies out of the Library and stops its alerts, and removing it again.

### `DELETE /api/settings/filters/ignore/{al_id}` ignore.clear

Unignore an entry

Removes the AniList id from the Filters part's ignore list and raises the part's version, with the Filters save's re-judge in the same transaction; changed counts the copies that re-judge changed. The Library and Overview show the entry's copies again when they read the list, and its alerts return from the next pass. A repeat changes nothing and answers the stored version.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Parameters of ignore.clear

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of ignore.clear

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`IgnoreSaved`](#shape-ignoresaved) |

Errors of ignore.clear

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `PUT /api/settings/filters/ignore/{al_id}` ignore.set

Ignore an entry

Adds the AniList id to the Filters part's ignore list and raises the part's version, with the Filters save's re-judge in the same transaction; changed counts the copies that re-judge changed. The Library and Overview leave the entry's copies out when they read the list, and its alerts stop from the next pass. A repeat changes nothing and answers the stored version. 422 settings\_invalid when the list already holds 512 ids.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Parameters of ignore.set

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of ignore.set

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`IgnoreSaved`](#shape-ignoresaved) |

Errors of ignore.set

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 422 | `settings_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the settings listed in fields and save again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `last_seen`

The last-visit mark the library's new and changed filters count from, and undoing the last Mark all seen.

### `PUT /api/me/last-seen` last\_seen.set

Mark everything seen up to a cursor

seq is the tab's view cursor, the smallest seq among the full reads it shows. Stores min(seq, head) when that is above the stored mark and answers the stored mark; a cursor at or below it changes nothing. seq must be an integer from 0 to 2^53-1, else 400 invalid\_body.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Request body\: JSON [`LastSeenSet`](#shape-lastseenset)

Parameters of last\_seen.set

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of last\_seen.set

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`LastSeen`](#shape-lastseen) |

Errors of last\_seen.set

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/me/last-seen/undo` last\_seen.undo

Undo a Mark all seen

Puts back the mark the last Mark all seen replaced while the stored mark's seq is undo\_of, the seq that mark answered, and answers the restored mark. 412 stale\_version once it ran or another tab marked since.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Request body\: JSON [`LastSeenUndo`](#shape-lastseenundo)

Parameters of last\_seen.undo

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of last\_seen.undo

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`LastSeen`](#shape-lastseen) |

Errors of last\_seen.undo

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `finding_changed` | yes | no | | [the error envelope](#the-error-envelope) | Reload the entry; SeaDex's recommendation changed. |
| 409 | `nothing_to_dismiss` | yes | no | | [the error envelope](#the-error-envelope) | Reload the entry; it has no finding to dismiss. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `library`

The copies seadex-scout judged against SeaDex, filtered and paged, their counts, and the same query exported as one file.

### `GET /api/library/counts` library.counts

The Library's counts

library.get's filters counted\: total, every copy the matcher does not hide; matched, the copies the query matches; and one count per value of each filter group, with that group's own filter set to the value.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of library.counts

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `q` | query | no | string | at most `200` bytes | |
| `alt` | query | no | [`Flag`](#shape-flag) | | |
| `special` | query | no | [`Flag`](#shape-flag) | | |
| `monitored` | query | no | [`Flag`](#shape-flag) | | |
| `ignored` | query | no | [`Only`](#shape-only) | | |
| `dismissed` | query | no | [`Only`](#shape-only) | | |
| `hidden` | query | no | [`Only`](#shape-only) | | |
| `changes` | query | no | integer | `0` to `9007199254740991` | |
| `need` | query | no | array of [`NeedFilter`](#shape-needfilter) | `1` to `5` items; unique items; one name=value per element | |
| `seen` | query | no | array of [`SeenFilter`](#shape-seenfilter) | `1` to `6` items; unique items; one name=value per element | |
| `arr` | query | no | array of [`Arr`](#shape-arr) | `1` to `2` items; unique items; one name=value per element | |
| `verdict` | query | no | array of [`Verdict`](#shape-verdict) | `1` to `9` items; unique items; one name=value per element | |
| `action` | query | no | array of [`Action`](#shape-action) | `1` to `10` items; unique items; one name=value per element | |

Answers of library.counts

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`LibraryCounts`](#shape-librarycounts) |

Errors of library.counts

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_query` | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/library/export` library.export

Export the Library's query as one file

Every copy library.get's filters and sort match, in its order, as one Markdown, CSV or JSON attachment by format; the JSON carries schema\_version. with\_hidden=1 adds the copies the matcher hides after them, each with its hidden\_reason.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of library.export

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `sort` | query | no | [`LibrarySort`](#shape-librarysort) | | |
| `with_hidden` | query | no | [`Only`](#shape-only) | | |
| `format` | query | yes | [`ExportFormat`](#shape-exportformat) | | |
| `q` | query | no | string | at most `200` bytes | |
| `alt` | query | no | [`Flag`](#shape-flag) | | |
| `special` | query | no | [`Flag`](#shape-flag) | | |
| `monitored` | query | no | [`Flag`](#shape-flag) | | |
| `ignored` | query | no | [`Only`](#shape-only) | | |
| `dismissed` | query | no | [`Only`](#shape-only) | | |
| `hidden` | query | no | [`Only`](#shape-only) | | |
| `changes` | query | no | integer | `0` to `9007199254740991` | |
| `need` | query | no | array of [`NeedFilter`](#shape-needfilter) | `1` to `5` items; unique items; one name=value per element | |
| `seen` | query | no | array of [`SeenFilter`](#shape-seenfilter) | `1` to `6` items; unique items; one name=value per element | |
| `arr` | query | no | array of [`Arr`](#shape-arr) | `1` to `2` items; unique items; one name=value per element | |
| `verdict` | query | no | array of [`Verdict`](#shape-verdict) | `1` to `9` items; unique items; one name=value per element | |
| `action` | query | no | array of [`Action`](#shape-action) | `1` to `10` items; unique items; one name=value per element | |

Answers of library.export

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value or bytes of `text/csv` or bytes of `text/markdown` |

Errors of library.export

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_query` | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 426 | `http11_required` | yes | yes | | [the error envelope](#the-error-envelope) | Retry over HTTP/1.1 or HTTP/2. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/library` library.get

The library

One page of the copies the query matches, in its order, each with its judgement, offers, current grab, its dismissal while one is in force and whether it is new since the owner's mark. need, seen, arr, verdict and action are given once per value; alt absent reads the owner's Display setting. With q and no sort the rows come by rank\: an equal AniList id, then a title prefix, then other matches.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of library.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `sort` | query | no | [`LibrarySort`](#shape-librarysort) | | |
| `q` | query | no | string | at most `200` bytes | |
| `alt` | query | no | [`Flag`](#shape-flag) | | |
| `special` | query | no | [`Flag`](#shape-flag) | | |
| `monitored` | query | no | [`Flag`](#shape-flag) | | |
| `ignored` | query | no | [`Only`](#shape-only) | | |
| `dismissed` | query | no | [`Only`](#shape-only) | | |
| `hidden` | query | no | [`Only`](#shape-only) | | |
| `changes` | query | no | integer | `0` to `9007199254740991` | |
| `need` | query | no | array of [`NeedFilter`](#shape-needfilter) | `1` to `5` items; unique items; one name=value per element | |
| `seen` | query | no | array of [`SeenFilter`](#shape-seenfilter) | `1` to `6` items; unique items; one name=value per element | |
| `arr` | query | no | array of [`Arr`](#shape-arr) | `1` to `2` items; unique items; one name=value per element | |
| `verdict` | query | no | array of [`Verdict`](#shape-verdict) | `1` to `9` items; unique items; one name=value per element | |
| `action` | query | no | array of [`Action`](#shape-action) | `1` to `10` items; unique items; one name=value per element | |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of library.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Library`](#shape-library) |

Errors of library.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_query` | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| 400 | `cursor_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Read the list again from its first page, without a cursor. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `sealing_key_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the server's sealing key to load, then retry. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `meta`

The API's own description, for a program and for a person, readable with no credential.

### `GET /api/openapi.json` meta.openapi

Read the API document

Answers the OpenAPI document this API checks its requests and answers against.

Access\: public\: no credential

Answers of meta.openapi

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value |

Errors of meta.openapi

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 426 | `http11_required` | yes | yes | | [the error envelope](#the-error-envelope) | Retry over HTTP/1.1 or HTTP/2. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |

### `GET /api/reference` meta.reference

Read the API reference

Answers the reference page rendered from this API's OpenAPI document.

Access\: public\: no credential

Answers of meta.reference

| Status | Answer |
| --- | --- |
| 200 OK | bytes of `text/html` |

Errors of meta.reference

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 426 | `http11_required` | yes | yes | | [the error envelope](#the-error-envelope) | Retry over HTTP/1.1 or HTTP/2. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |

## Area `overrides`

The mapping overrides\: listing, previewing, saving and removing one, and exporting or importing them as overrides.json.

### `DELETE /api/overrides/{al_id}` overrides.delete

Remove an override

Removes the override at the tag If-Match names, else 412 stale\_version, and judges every copy again in the same transaction; changed counts the copies that changed. 404 not\_found when the id has no override.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Parameters of overrides.delete

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.delete

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverrideRemoved`](#shape-overrideremoved) |

Errors of overrides.delete

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `if_match_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Send If-Match as the quoted tag a read of the row returned. |
| 400 | `overrides_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the records listed in fields and resend. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `overrides_too_large` | yes | no | | [the error envelope](#the-error-envelope) | Send an overrides.json file of at most 4 MiB. |
| 428 | `if_match_required` | yes | yes | | [the error envelope](#the-error-envelope) | Read the row, then resend with If-Match set to the tag the read returned. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/overrides/export` overrides.export

Export the overrides as overrides.json

Every override in the overrides.json shape, by AniList id and one record per line, as an attachment named overrides.json. POST /api/overrides/import reads it back as the same set.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of overrides.export

| Status | Answer |
| --- | --- |
| 200 OK | JSON any JSON value |

Errors of overrides.export

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 426 | `http11_required` | yes | yes | | [the error envelope](#the-error-envelope) | Retry over HTTP/1.1 or HTTP/2. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/overrides/import` overrides.import

Import an overrides.json file

Judges every record of overrides, an overrides.json file of at most 4 MiB and 50000 records, then saves all of them or none, merging by AniList id, or with replace removing every override the file does not name. A record equal to the stored one keeps its version. Every copy is judged again in the same transaction. 400 overrides\_invalid lists each refused record as `overrides[i]`, its message naming the AniList id when the record names one; 413 overrides\_too\_large over 4 MiB. dry\_run answers the counts and writes nothing.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Request body\: JSON [`OverridesImport`](#shape-overridesimport)

Parameters of overrides.import

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.import

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverridesImported`](#shape-overridesimported) |

Errors of overrides.import

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 400 | `overrides_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the records listed in fields and resend. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 413 | `overrides_too_large` | yes | no | | [the error envelope](#the-error-envelope) | Send an overrides.json file of at most 4 MiB. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `GET /api/overrides` overrides.list

The mapping overrides

Every override by AniList id, with its mapping, version, tag and saved-at time.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of overrides.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Overrides`](#shape-overrides) |

Errors of overrides.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/overrides/{al_id}/preview` overrides.preview

Preview an override

Judges the entry's copies from the stored inputs twice, under the stored overrides and with record, a draft in the overrides.json shape naming the path's AniList id, in place of the entry's own, and answers each copy whose judgement the draft changes, before and after. It writes nothing. 400 overrides\_invalid lists each refused key under record, as a save does.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Request body\: JSON [`OverrideBody`](#shape-overridebody)

Parameters of overrides.preview

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.preview

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverridePreview`](#shape-overridepreview) |

Errors of overrides.preview

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 400 | `overrides_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the records listed in fields and resend. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 413 | `overrides_too_large` | yes | no | | [the error envelope](#the-error-envelope) | Send an overrides.json file of at most 4 MiB. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `PUT /api/overrides/{al_id}` overrides.save

Save an override

Judges record, one override in the overrides.json shape naming the path's AniList id, by the mapping rules, and saves it with its version raised; If-Match names the tag it was read with, the entry's override\_tag for a new override, else 412 stale\_version. Every copy is judged again in the same transaction; changed counts the copies that changed. 400 overrides\_invalid lists each refused key under record.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Request body\: JSON [`OverrideBody`](#shape-overridebody)

Parameters of overrides.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `al_id` | path | yes | integer | `1` to `2147483647` | |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of overrides.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`OverrideSaved`](#shape-overridesaved) |

Errors of overrides.save

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `if_match_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Send If-Match as the quoted tag a read of the row returned. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 400 | `overrides_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the records listed in fields and resend. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 413 | `overrides_too_large` | yes | no | | [the error envelope](#the-error-envelope) | Send an overrides.json file of at most 4 MiB. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 428 | `if_match_required` | yes | yes | | [the error envelope](#the-error-envelope) | Read the row, then resend with If-Match set to the tag the read returned. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `passes`

Starting and cancelling a check pass.

### `DELETE /api/passes/{id}` passes.cancel

Cancel a pass

A queued pass is taken off the queue and finishes cancelled without running (state dropped). A running pass stops at its next cancellation check, publishes nothing and finishes cancelled at the phase and step it reached (state stopping); a repeat before it finishes answers stopping again. The run row records who cancelled. No cancel waits on a write. 409 pass\_publishing while the pass publishes; 404 pass\_not\_found for a finished or unknown id, a dropped one included.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Parameters of passes.cancel

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `id` | path | yes | integer | `1` to `9007199254740991` | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of passes.cancel

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`PassCancelled`](#shape-passcancelled) |

Errors of passes.cancel

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 404 | `pass_not_found` | yes | no | | [the error envelope](#the-error-envelope) | The pass has ended or never existed; read GET /api/activity. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `job_running` | yes | no | | [the error envelope](#the-error-envelope) | Retry once the conflicting job finishes. |
| 409 | `pass_publishing` | yes | no | | [the error envelope](#the-error-envelope) | The pass is publishing, which a cancel does not stop; read GET /api/activity for its result. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `queue_full` | yes | no | | [the error envelope](#the-error-envelope) | Retry after the running passes finish. |

### `POST /api/passes` passes.start

Start a pass

Queues a quick check (tick), full check (reconcile) or re-evaluate and answers 202. position counts the requests ahead of it. Progress arrives as run\_progress frames, which GET /api/health's work answers, and the start and the result as runs changes. 409 job\_running, with no pass in the body and nothing queued, while a pass of that kind or a full check is queued or running; GET /api/health's work names it. 503 queue\_full when the queue holds 16 requests.

Access\: an API key with scope `operate`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `operate` or `api_key` (HTTP bearer) with scope `operate`

Request body\: JSON [`PassStart`](#shape-passstart)

Parameters of passes.start

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of passes.start

| Status | Answer |
| --- | --- |
| 202 Accepted | JSON [`PassStarted`](#shape-passstarted) |

Errors of passes.start

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 404 | `pass_not_found` | yes | no | | [the error envelope](#the-error-envelope) | The pass has ended or never existed; read GET /api/activity. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `job_running` | yes | no | | [the error envelope](#the-error-envelope) | Retry once the conflicting job finishes. |
| 409 | `pass_publishing` | yes | no | | [the error envelope](#the-error-envelope) | The pass is publishing, which a cancel does not stop; read GET /api/activity for its result. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `queue_full` | yes | no | | [the error envelope](#the-error-envelope) | Retry after the running passes finish. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `releases`

The releases the feed served, with each one's grab state, newest first, one page at a time.

### `GET /api/releases` releases.list

The releases the feed served

Feed items of the last 14 days with each copy they are for and that arr's current grab, newest first, one page at a time; total and offset are counted over the same filters. A copy is unknown while its arr has not answered. A status naming no grab state, not\_grabbed or unknown answers 400 bad\_query.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Parameters of releases.list

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `q` | query | no | string | at most `200` bytes | |
| `tracker` | query | no | [`TrackerFilter`](#shape-trackerfilter) | | |
| `library` | query | no | [`LibraryFilter`](#shape-libraryfilter) | | |
| `status` | query | no | array of [`ReleaseStatus`](#shape-releasestatus) | `1` to `15` items; unique items; one name=value per element | |
| `arr` | query | no | [`Arr`](#shape-arr) | | |
| `seadex` | query | no | [`SeaDexFilter`](#shape-seadexfilter) | | |
| `cursor` | query | no | string | at most `1416` bytes | |
| `limit` | query | no | integer | `1` to `200` | |

Answers of releases.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Releases`](#shape-releases) |

Errors of releases.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_query` | yes | no | | [the error envelope](#the-error-envelope) | Fix the query parameters as the fields describe, then resend the request. |
| 400 | `cursor_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Read the list again from its first page, without a cursor. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `sealing_key_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the server's sealing key to load, then retry. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `settings`

Reading and saving the settings parts, and the log level until the next restart.

### `GET /api/settings/{part}` settings.get

One settings part

The part with its version, tag and saved-at time; secrets cross as states, never as values. 404 not\_found for a name that is no part.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Parameters of settings.get

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `part` | path | yes | string | `1` to `16` bytes | |

Answers of settings.get

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Settings`](#shape-settings) |

Errors of settings.get

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `PUT /api/log-level` settings.log\_level

Set the log level until restart

Sets the level of every line logged from the next one on, until the process restarts and reads LOG\_LEVEL again.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Request body\: JSON [`LogLevelSet`](#shape-loglevelset)

Parameters of settings.log\_level

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.log\_level

| Status | Answer |
| --- | --- |
| 204 No Content | no body |

Errors of settings.log\_level

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |

### `PUT /api/settings/{part}` settings.save

Save a settings part

Validates the whole part, sent in the body's field named by the path, and saves it with its version raised; If-Match names the tag the part was read with, else 412 stale\_version. Answers the part as GET /api/settings/{part} then answers it; a Filters save that changed the judgement, and a Connections save that turned an arr on or off, adds changed, the copies its re-judge changed, and seq, the state\_seq they carry. 422 settings\_invalid lists the refused fields. An API key's Connections or Indexer save that sets or clears a stored secret, or changes a URL one is sent to, answers 403 person\_required, reason secret\_retarget, fields naming each such secret or URL by its path in the part; any Security save by a key, reason security\_part. A Security save that would leave no working sign-in method answers 409 last\_method; one that would end the owner's passkeys answers 409 rp\_id\_moves unless confirm\_rp\_id\_move is true. Turning require\_second\_factor on answers 403 auth\_second\_factor\_required, reason enable\_without\_second\_factor, while the saving account holds no second factor; 409 auth\_last\_method, reason owner\_needs\_break\_glass, while the owner would hold no password with an authenticator app or a recovery code; and 403 auth\_recent\_auth\_required, reason full\_sign\_in, from a session whose last proof is a code step-up. 422 settings\_invalid on oidc.multi\_factor\_claim answers a claim other than amr or acr, values with no claim, and a save that newly requires a second factor with no claim named; on oidc.multi\_factor\_values, a claim with no values. 404 not\_found for display, whose route is PUT /api/me/display, and for a name that is no part.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; never by an API key. Actions\: `secret_retarget`, `security_part`.

Request body\: JSON [`SettingsSave`](#shape-settingssave)

Parameters of settings.save

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `part` | path | yes | string | `1` to `16` bytes | |
| `If-Match` | header | yes | string | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.save

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`SettingsSaved`](#shape-settingssaved) |

Errors of settings.save

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `if_match_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Send If-Match as the quoted tag a read of the row returned. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_recent_auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Confirm your identity through step-up, then resend; read reason when step-up does not help. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `auth_second_factor_required` | yes | no | | [the error envelope](#the-error-envelope) | Confirm the sign-in with your second factor. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 403 | `person_required` | yes | yes | | [the error envelope](#the-error-envelope) | Do this from a signed-in session; an API key cannot. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `auth_last_method` | yes | no | | [the error envelope](#the-error-envelope) | Add another sign-in method before removing this one. |
| 409 | `last_method` | yes | no | | [the error envelope](#the-error-envelope) | Keep another working sign-in method before this change. |
| 409 | `rp_id_moves` | yes | no | | [the error envelope](#the-error-envelope) | Resend the save with confirm\_rp\_id\_move true to end the passkeys the message names, or keep the public URL's host. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 412 | `stale_version` | yes | no | | [the error envelope](#the-error-envelope) | Read the row again, reapply the change, and resend with the new tag. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `settings_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the settings listed in fields and save again. |
| 428 | `if_match_required` | yes | yes | | [the error envelope](#the-error-envelope) | Read the row, then resend with If-Match set to the tag the read returned. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

### `POST /api/settings/connections/{arr}/test` settings.test\_connection

Test an arr's connection

Tests the arr with its saved API key\: the arr's connection check reads its version and API generation, then, once that passed, its series or movie list for the count, all under a deadline 25 seconds after the check starts, the step it cuts failing as arr\_timeout; the wait for the arr's slot and the gate's attempt to clear the key's records after a pass stop 27 seconds after it. A test that passes the checks below and the cooldown logs one line naming the arr and, when its host is a plain name or IP address and the text holds no secret the process holds, the tested address as scheme, host and port, before it sends anything; a line it cannot write sends nothing. url, when set, is an address to test in place of the saved URL; one a Connections save would refuse answers 422 settings\_invalid on url. An API key's test of an address other than the saved one answers 403 person\_required, reason secret\_retarget, its field url, and sends nothing; from a session it needs a full sign-in within the last 10 minutes, else 403 auth\_recent\_auth\_required, reason full\_sign\_in. A test of the saved URL runs through the arr's upstream gate, so a pass turns a refused key back on, unless the list still has the key refused, and a failure counts nothing against it. outcome connected carries the version, the API generation and, for Sonarr, anime\_ids, then items or list\_failure; outcome failed carries failure and, when the arr's check named what to fix, reason\: key, base\_path, url, wrong\_app, unsupported, not\_arr\_api or server (none for a gate refusal or a check the budget cut). It changes no setting. 404 not\_found when no URL is saved and none is sent, or when the arr's API key is not set, before anything is logged or counted; 429 cooldown\_active for a second test of the same arr within 10 seconds.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; never by an API key. Actions\: `secret_retarget`.

Request body\: JSON [`ConnectionTest`](#shape-connectiontest)

Parameters of settings.test\_connection

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `arr` | path | yes | [`Arr`](#shape-arr) | | |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of settings.test\_connection

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`ConnectionCheck`](#shape-connectioncheck) |

Errors of settings.test\_connection

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `bad_body` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request body as the fields describe, then resend it. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 400 | `invalid_body` | yes | no | | [the error envelope](#the-error-envelope) | Fix the fields the error names, then send the request again. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_recent_auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Confirm your identity through step-up, then resend; read reason when step-up does not help. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 403 | `person_required` | yes | yes | | [the error envelope](#the-error-envelope) | Do this from a signed-in session; an API key cannot. |
| 404 | `invalid_path` | yes | no | | [the error envelope](#the-error-envelope) | Check the path's values; nothing is served at them. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 413 | `body_too_large` | yes | yes | | [the error envelope](#the-error-envelope) | Send a smaller request body. |
| 415 | `unsupported_media_type` | yes | yes | | [the error envelope](#the-error-envelope) | Send the body as JSON, with Content-Type\: application/json. |
| 422 | `settings_invalid` | yes | no | | [the error envelope](#the-error-envelope) | Fix the settings listed in fields and save again. |
| 429 | `cooldown_active` | yes | no | | [the error envelope](#the-error-envelope) | Wait for retry\_after\_ms; this action ran on this item recently. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |

## Area `store`

A read-only check of the store, and a backup download, which needs a recent sign-in.

### `GET /api/store/backup` store.backup

Download a backup of the store

A consistent copy of the store, taken now, as an attachment named `seadex-scout-<UTC>.db`\: the settings, the overrides, the dismissals, the feed and the history, and each feed key's name, hash and first and last characters. It holds no account and no sign-in, which lie in a file of their own, no stored secret, and nothing the next full check reads again. Only the owner's session, signed in or confirmed within the last 10 minutes, may download it. One verify or backup download runs at a time; a download waits for the running one.

Access\: a signed-in session, authenticated recently, a person's own session and never an API key

Credentials\: `session` (cookie `__Host-ssc_session`)

Person only\: Reachable only by a person's own session, stepped up where the row requires recent authentication, or by the owner's admin principal; never by an API key.

Answers of store.backup

| Status | Answer |
| --- | --- |
| 200 OK | bytes of `application/octet-stream` |

Errors of store.backup

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_recent_auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Confirm your identity through step-up, then resend; read reason when step-up does not help. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 403 | `person_required` | yes | yes | | [the error envelope](#the-error-envelope) | Do this from a signed-in session; an API key cannot. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 426 | `http11_required` | yes | yes | | [the error envelope](#the-error-envelope) | Retry over HTTP/1.1 or HTTP/2. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |

### `POST /api/store/verify` store.verify

Verify the store

Reads the whole store and lists each fault it finds, none in a sound one, repairing nothing. One verify or backup download runs at a time\: a verify sent while one runs answers 409 job\_running at once and changes nothing.

Access\: an API key with scope `admin`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `admin` or `api_key` (HTTP bearer) with scope `admin`

Parameters of store.verify

| Name | In | Required | Type | Constraints | Description |
| --- | --- | --- | --- | --- | --- |
| `Wire-Version` | header | no | string | exactly `16` characters; pattern `"^[\\x20-\\x7E]*$"` | |
| `Account-Expect` | header | no | string | at least `2` characters; pattern `"^[\\x20-\\x7E]*$"` | The account the request was built for, as an RFC 9651 String\: the Account-Hint of the answer the screen was built from, "" signed out. Required on a write by a signed-in session; a write with no principal may omit it. A request authenticated by anything but a session must omit it. A malformed value, or one naming another account, is refused account\_mismatch. |

Answers of store.verify

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`StoreVerify`](#shape-storeverify) |

Errors of store.verify

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `cross_origin_refused` | yes | yes | | [the error envelope](#the-error-envelope) | Send the request from a page served by this server's own origin. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 409 | `job_running` | yes | no | | [the error envelope](#the-error-envelope) | Retry once the conflicting job finishes. |
| 409 | `wire_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Reload the client\: the server's API changed since it loaded. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Area `tags`

Every SeaDex tag with its torrent count and state.

### `GET /api/tags` tags.list

SeaDex's tags

Every SeaDex tag with its torrent count and state, most used first, and each tag the filters name.

Access\: an API key with scope `read`

Credentials\: `session` (cookie `__Host-ssc_session`) with scope `read` or `api_key` (HTTP bearer) with scope `read`

Answers of tags.list

| Status | Answer |
| --- | --- |
| 200 OK | JSON [`Tags`](#shape-tags) |

Errors of tags.list

| Status | Code | No effect | Before lookup | Adapter | Body | Remediation |
| --- | --- | --- | --- | --- | --- | --- |
| 400 | `auth_bad_request` | yes | yes | | [the error envelope](#the-error-envelope) | Fix the request part reason names and resend. |
| 400 | `idempotency_key_unsupported` | yes | yes | | [the error envelope](#the-error-envelope) | Resend without the Idempotency-Key header; this endpoint does not take one. |
| 401 | `auth_invalid_credentials` | yes | yes | | [the error envelope](#the-error-envelope) | Check the username and password, or the passkey, and try again. |
| 401 | `auth_key_invalid` | yes | yes | | [the error envelope](#the-error-envelope) | Mint a new API key\: this one is unknown, revoked or expired. |
| 401 | `auth_required` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in, or send Authorization\: Bearer \<key\>. |
| 401 | `auth_session_expired` | yes | yes | | [the error envelope](#the-error-envelope) | Sign in again. |
| 403 | `auth_https_required` | yes | yes | | [the error envelope](#the-error-envelope) | Open the app at its HTTPS address\: setup, sign-in, step-up and every credential change need it. |
| 403 | `auth_scope_required` | yes | yes | | [the error envelope](#the-error-envelope) | Use a key with the scope this endpoint lists. |
| 403 | `host_not_allowed` | yes | no | | [the error envelope](#the-error-envelope) | Add this request's host name to SEADEX\_SCOUT\_ALLOWED\_HOSTS or the public URL in Settings, or use a host name they list. |
| 404 | `not_found` | yes | no | | [the error envelope](#the-error-envelope) | Check the path; nothing is served at it. |
| 405 | `method_not_allowed` | no | no | | [the error envelope](#the-error-envelope) | Resend with a method the Allow header lists. |
| 409 | `account_mismatch` | yes | yes | | [the error envelope](#the-error-envelope) | Another account is signed in on this server now; reload, then act again as that account or sign in again. |
| 429 | `rate_limited` | yes | yes | | [the error envelope](#the-error-envelope) | Wait for the Retry-After delay, then retry. |
| 500 | `internal_error` | no | no | | [the error envelope](#the-error-envelope) | The request may have run\: check its result before sending it again; if it fails again, report its request id. |
| 500 | `internal_not_run` | yes | yes | | [the error envelope](#the-error-envelope) | The server failed before running the request, and nothing ran. Retry it; if it fails again, report its request id. |
| 502 | `outcome_unknown` | no | no | | [the error envelope](#the-error-envelope) | The write may have been saved\: check its result once seadex-scout is back before you send it again. |
| 503 | `auth_unavailable` | yes | yes | | [the error envelope](#the-error-envelope) | Retry after the Retry-After delay; the account store did not answer. |
| 503 | `store_corrupt` | yes | no | | [the error envelope](#the-error-envelope) | Stop the container and restore a backup of the store. |
| 503 | `store_unavailable` | yes | no | | [the error envelope](#the-error-envelope) | Wait for the server's data store to open, then retry. |

## Shapes

### Shape `Action`

Type\: one of `"better_release"`, `"newer_revision"`, `"mixed_group_manual"`, `"unverifiable"`, `"incomplete"`, `"theoretical_best"`, `"none_at_best"`, `"none_filtered"`, `"none_unobtainable"`, `"none_not_judged"`

### Shape `Activity`

An answer may carry members not listed here; a client ignores them.

Members of Activity

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `items` | array of [`ActivityRow`](#shape-activityrow) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `total` | integer | yes | `0` to `999999999999999` |
| `totals` | [`ActivityTotals`](#shape-activitytotals) | no | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ActivityFilter`

Type\: one of `"pass"`, `"grab"`

### Shape `ActivityKind`

Type\: one of `"pass"`, `"grab"`

### Shape `ActivityRow`

An answer may carry members not listed here; a client ignores them.

Members of ActivityRow

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `kind` | [`ActivityKind`](#shape-activitykind) | yes | |
| `run` | [`RunRow`](#shape-runrow) | no | |

### Shape `ActivityTotals`

An answer may carry members not listed here; a client ignores them.

Members of ActivityTotals

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `copies_removed` | integer | yes | `0` to `9007199254740991` |
| `grabs` | integer | yes | `0` to `9007199254740991` |

### Shape `Arr`

Type\: one of `"sonarr"`, `"radarr"`

### Shape `ArrAPI`

Type\: one of `"v3"`, `"v5"`

### Shape `ArrConnection`

An answer may carry members not listed here; a client ignores them.

Members of ArrConnection

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `enabled` | boolean | yes | |
| `public_url` | string | yes | |
| `url` | string | yes | |

### Shape `ArrConnectionSave`

A member not listed here is refused.

Members of ArrConnectionSave

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `api_key` | string | no | |
| `enabled` | boolean | yes | |
| `public_url` | string | yes | |
| `url` | string | yes | |

### Shape `ArrFailure`

Type\: one of [`ArrFailure.arr_changed`](#shape-arrfailurearr_changed), [`ArrFailure.arr_unsupported`](#shape-arrfailurearr_unsupported), [`ArrFailure.arr_unauthorized`](#shape-arrfailurearr_unauthorized), [`ArrFailure.arr_status`](#shape-arrfailurearr_status), [`ArrFailure.arr_bad_answer`](#shape-arrfailurearr_bad_answer), [`ArrFailure.arr_timeout`](#shape-arrfailurearr_timeout), [`ArrFailure.arr_unreachable`](#shape-arrfailurearr_unreachable), [`ArrFailure.arr_episodes_failed`](#shape-arrfailurearr_episodes_failed), [`ArrFailure.arr_not_sent`](#shape-arrfailurearr_not_sent) by `code`

### Shape `ArrFailure.arr_bad_answer`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_bad\_answer

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_bad_answer"` | yes | |

### Shape `ArrFailure.arr_changed`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_changed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_changed"` | yes | |

### Shape `ArrFailure.arr_episodes_failed`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_episodes\_failed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_episodes_failed"` | yes | |
| `failed` | integer | no | `0` to `9007199254740991` |
| `kept` | integer | no | `0` to `9007199254740991` |

### Shape `ArrFailure.arr_not_sent`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_not\_sent

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_not_sent"` | yes | |
| `reason` | [`ArrFailureReason`](#shape-arrfailurereason) | no | |
| `until` | string | no | format `"date-time"` |

### Shape `ArrFailure.arr_status`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_status

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_status"` | yes | |
| `detail` | string | no | |
| `may_have_run` | boolean | no | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |
| `transient` | boolean | no | |

### Shape `ArrFailure.arr_timeout`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_timeout

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_timeout"` | yes | |
| `deadline_ms` | integer | no | `0` to `9007199254740991` |

### Shape `ArrFailure.arr_unauthorized`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_unauthorized

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | `"arr_unauthorized"` | yes | |
| `detail` | string | no | |
| `status` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `ArrFailure.arr_unreachable`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_unreachable

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `cause` | [`UnreachableCause`](#shape-unreachablecause) | no | |
| `code` | `"arr_unreachable"` | yes | |

### Shape `ArrFailure.arr_unsupported`

An answer may carry members not listed here; a client ignores them.

Members of ArrFailure.arr\_unsupported

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `app` | string | no | |
| `code` | `"arr_unsupported"` | yes | |
| `current` | string | no | |
| `reason` | [`ArrFailureReason`](#shape-arrfailurereason) | no | |
| `version` | string | no | |

### Shape `ArrFailureCode`

Type\: one of `"arr_changed"`, `"arr_unsupported"`, `"arr_unauthorized"`, `"arr_status"`, `"arr_bad_answer"`, `"arr_timeout"`, `"arr_unreachable"`, `"arr_episodes_failed"`, `"arr_not_sent"`

### Shape `ArrFailureReason`

Type\: one of `"v5_unreachable"`, `"unsupported_version"`, `"unknown_generation"`, `"wrong_app"`, `"not_api"`, `"no_version_header"`, `"unknown"`, `"upstream_held"`, `"upstream_cooling"`, `"upstream_credential_wait"`, `"upstream_credential_disabled"`, `"destination_refused"`, `"key_missing"`

### Shape `ArrItem`

An answer may carry members not listed here; a client ignores them.

Members of ArrItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `alt_titles` | array of string or null | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `groups` | array of string or null | yes | |
| `has_file` | boolean | yes | |
| `id` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `title` | string | yes | |
| `tmdb_id` | integer | no | `-9007199254740991` to `9007199254740991` |
| `tvdb_id` | integer | no | `-9007199254740991` to `9007199254740991` |
| `url` | string | no | |
| `year` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `ArrTag`

An answer may carry members not listed here; a client ignores them.

Members of ArrTag

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arrs` | array of [`Arr`](#shape-arr) or null | yes | |
| `label` | string | yes | |

### Shape `ArrTags`

An answer may carry members not listed here; a client ignores them.

Members of ArrTags

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `tags` | array of [`ArrTag`](#shape-arrtag) or null | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ArrWalkDetail`

An answer may carry members not listed here; a client ignores them.

Members of ArrWalkDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `unread` | array of [`UnreadSeries`](#shape-unreadseries) or null | yes | |
| `unread_more` | integer | yes | `0` to `9007199254740991` |

### Shape `Bootstrap`

An answer may carry members not listed here; a client ignores them.

Members of Bootstrap

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `deadline_at` | string | no | format `"date-time"` |
| `display` | [`DisplaySettings`](#shape-displaysettings) | yes | |
| `last_seen` | [`LastSeen`](#shape-lastseen) | yes | |
| `public_origin` | string | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `CancelState`

Type\: one of `"dropped"`, `"stopping"`

### Shape `ChangeKind`

Type\: one of `"copy"`, `"entry"`, `"dismissal"`, `"grabs"`, `"grab_batch"`, `"runs"`, `"health"`, `"last_seen"`, `"settings"`, `"overrides"`, `"feed_keys"`, `"security_log"`, `"feed"`, `"upstream"`, `"arr_tags"`, `"store_health"`, `"run_progress"`, `"gate_state"`

### Shape `Changed`

An answer may carry members not listed here; a client ignores them.

Members of Changed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `kinds` | array of [`ChangeKind`](#shape-changekind) or null | yes | |
| `rev` | integer | no | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |

### Shape `ChecksSettings`

An answer may carry members not listed here; a client ignores them.

Members of ChecksSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `quick_interval_minutes` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `trigger_only` | boolean | yes | |

### Shape `ChecksSettingsInput`

A member not listed here is refused.

Members of ChecksSettingsInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `quick_interval_minutes` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `trigger_only` | boolean | yes | |

### Shape `Component`

An answer may carry members not listed here; a client ignores them.

Members of Component

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | no | |
| `condition` | string | no | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `gate` | [`GateState`](#shape-gatestate) | no | |
| `id` | string | yes | |
| `kind` | [`ComponentKind`](#shape-componentkind) | yes | |
| `reason` | string | no | |
| `since` | string | no | format `"date-time"` |
| `state` | [`HealthState`](#shape-healthstate) | yes | |

### Shape `ComponentKind`

Type\: one of `"scout"`, `"arr"`, `"arr_watch"`, `"seadex"`, `"anilist"`, `"mapping"`, `"indexer"`, `"prowlarr"`, `"store"`, `"credentials"`

### Shape `ConnectionCheck`

Type\: one of [`ConnectionCheck.connected`](#shape-connectioncheckconnected), [`ConnectionCheck.failed`](#shape-connectioncheckfailed) by `outcome`

### Shape `ConnectionCheck.connected`

An answer may carry members not listed here; a client ignores them.

Members of ConnectionCheck.connected

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `anime_ids` | boolean | no | |
| `api` | [`ArrAPI`](#shape-arrapi) | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `items` | integer | no | `0` to `9007199254740991` |
| `list_failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `outcome` | `"connected"` | yes | |
| `version` | string | yes | |

### Shape `ConnectionCheck.failed`

An answer may carry members not listed here; a client ignores them.

Members of ConnectionCheck.failed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | yes | |
| `outcome` | `"failed"` | yes | |
| `reason` | [`ConnectionReason`](#shape-connectionreason) | no | |

### Shape `ConnectionOutcome`

Type\: one of `"connected"`, `"failed"`

### Shape `ConnectionReason`

Type\: one of `"key"`, `"base_path"`, `"url"`, `"wrong_app"`, `"unsupported"`, `"not_arr_api"`, `"server"`

### Shape `ConnectionTest`

A member not listed here is refused.

Members of ConnectionTest

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `url` | string | no | |

### Shape `ConnectionsSave`

A member not listed here is refused.

Members of ConnectionsSave

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `radarr` | [`ArrConnectionSave`](#shape-arrconnectionsave) | yes | |
| `sonarr` | [`ArrConnectionSave`](#shape-arrconnectionsave) | yes | |

### Shape `ConnectionsSettings`

An answer may carry members not listed here; a client ignores them.

Members of ConnectionsSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `radarr` | [`ArrConnection`](#shape-arrconnection) | yes | |
| `sonarr` | [`ArrConnection`](#shape-arrconnection) | yes | |

### Shape `Copy`

An answer may carry members not listed here; a client ignores them.

Members of Copy

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `action_reason` | string | no | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `alt_titles` | array of string or null | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `baseline` | boolean | yes | |
| `by_size` | boolean | yes | |
| `filter` | string | no | |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `hidden_reason` | [`HiddenReason`](#shape-hiddenreason) | no | |
| `holds` | [`Holds`](#shape-holds) | yes | |
| `id` | string | yes | |
| `item` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `kept_from` | string | no | format `"date-time"` |
| `kept_reason` | string | no | |
| `last_change` | [`LastChange`](#shape-lastchange) | yes | |
| `matched_by` | [`MatchedBy`](#shape-matchedby) | no | |
| `monitored` | boolean | no | |
| `numbering` | [`Numbering`](#shape-numbering) | no | |
| `offers` | [`CopyOffers`](#shape-copyoffers) | yes | |
| `order_name` | string | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `release_key` | string | no | |
| `releases` | array of [`CopyRelease`](#shape-copyrelease) or null | yes | |
| `scope` | [`CopyScope`](#shape-copyscope) | yes | |
| `seadex` | array of [`SeaDexRelease`](#shape-seadexrelease) or null | yes | |
| `shape` | [`CopyShape`](#shape-copyshape) | yes | |
| `stale_inputs` | string | no | format `"date-time"` |
| `state_seq` | integer | yes | `0` to `9007199254740991` |
| `state_since` | string | yes | format `"date-time"` |
| `tier` | string | no | |
| `title` | string | yes | |
| `verdict` | [`Verdict`](#shape-verdict) | no | |
| `version` | integer | yes | `0` to `9007199254740991` |
| `withheld` | string | no | |
| `year` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `CopyChecked`

Type\: one of [`CopyChecked.same`](#shape-copycheckedsame), [`CopyChecked.updated`](#shape-copycheckedupdated), [`CopyChecked.gone`](#shape-copycheckedgone), [`CopyChecked.error`](#shape-copycheckederror) by `answer`

### Shape `CopyChecked.error`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.error

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"error"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | yes | |

### Shape `CopyChecked.gone`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.gone

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"gone"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |

### Shape `CopyChecked.same`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.same

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"same"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |

### Shape `CopyChecked.updated`

An answer may carry members not listed here; a client ignores them.

Members of CopyChecked.updated

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `answer` | `"updated"` | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `item` | [`ArrItem`](#shape-arritem) | no | |

### Shape `CopyDismissal`

An answer may carry members not listed here; a client ignores them.

Members of CopyDismissal

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `at` | string | yes | format `"date-time"` |
| `held_groups` | array of string or null | yes | |
| `release_key` | string | yes | |

### Shape `CopyGrabs`

An answer may carry members not listed here; a client ignores them.

Members of CopyGrabs

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `records` | array of [`GrabRecord`](#shape-grabrecord) or null | yes | |

### Shape `CopyHistory`

An answer may carry members not listed here; a client ignores them.

Members of CopyHistory

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `history_unavailable` | boolean | yes | |
| `records` | array of [`GrabRecord`](#shape-grabrecord) or null | yes | |

### Shape `CopyJudgement`

An answer may carry members not listed here; a client ignores them.

Members of CopyJudgement

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `hidden_reason` | [`HiddenReason`](#shape-hiddenreason) | no | |
| `item` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `matched_by` | [`MatchedBy`](#shape-matchedby) | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `scope` | [`CopyScope`](#shape-copyscope) | yes | |
| `shape` | [`CopyShape`](#shape-copyshape) | yes | |
| `verdict` | [`Verdict`](#shape-verdict) | no | |
| `withheld` | string | no | |

### Shape `CopyOffers`

An answer may carry members not listed here; a client ignores them.

Members of CopyOffers

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `grab` | boolean | yes | |
| `search` | boolean | yes | |

### Shape `CopyPreview`

An answer may carry members not listed here; a client ignores them.

Members of CopyPreview

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `after` | [`CopyJudgement`](#shape-copyjudgement) | no | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `before` | [`CopyJudgement`](#shape-copyjudgement) | no | |

### Shape `CopyRelease`

An answer may carry members not listed here; a client ignores them.

Members of CopyRelease

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `category` | integer | no | `-9007199254740991` to `9007199254740991` |
| `release_key` | string | yes | |
| `title` | string | no | |
| `withheld` | string | no | |

### Shape `CopyScope`

An answer may carry members not listed here; a client ignores them.

Members of CopyScope

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `episodes` | array of [`EpisodeRef`](#shape-episoderef) | no | |
| `kind` | [`Scope`](#shape-scope) | no | |
| `of` | integer | no | `0` to `9007199254740991` |
| `placed` | integer | no | `0` to `9007199254740991` |
| `season` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `CopyShape`

Type\: one of `"judged"`, `"hidden"`, `"kept"`

### Shape `CredentialSecret`

An answer may carry members not listed here; a client ignores them.

Members of CredentialSecret

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `disabled_at` | string | no | format `"date-time"` |
| `not_in_use` | boolean | no | |
| `part` | string | yes | |
| `path` | string | yes | |
| `state` | [`SecretState`](#shape-secretstate) | yes | |
| `until` | string | no | format `"date-time"` |
| `upstream` | string | no | |
| `verdict` | [`KeyVerdict`](#shape-keyverdict) | no | |

### Shape `CredentialsDetail`

An answer may carry members not listed here; a client ignores them.

Members of CredentialsDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `allowed_hosts_refused` | array of integer | no | |
| `feed_refused` | integer | yes | `0` to `9007199254740991` |
| `feed_refused_at` | string | no | format `"date-time"` |
| `outside_sign_in` | string | no | |
| `secrets` | array of [`CredentialSecret`](#shape-credentialsecret) or null | yes | |

### Shape `Dismissal`

An answer may carry members not listed here; a client ignores them.

Members of Dismissal

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `at` | string | yes | format `"date-time"` |
| `groups` | array of string or null | yes | |
| `id` | string | yes | |
| `release_key` | string | yes | |

### Shape `DismissalBulkClear`

A member not listed here is refused.

Members of DismissalBulkClear

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`RestoreItem`](#shape-restoreitem) | yes | `1` to `500` items |

### Shape `DismissalBulkResult`

An answer may carry members not listed here; a client ignores them.

Members of DismissalBulkResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`DismissalResult`](#shape-dismissalresult) or null | yes | |
| `skipped` | integer | yes | `0` to `9007199254740991` |

### Shape `DismissalBulkSet`

A member not listed here is refused.

Members of DismissalBulkSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `items` | array of [`DismissalItem`](#shape-dismissalitem) | yes | `1` to `500` items |

### Shape `DismissalItem`

A member not listed here is refused.

Members of DismissalItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `release_key` | string | yes | exactly `32` bytes |

### Shape `DismissalOutcome`

Type\: one of `"dismissed"`, `"restored"`, `"changed"`, `"nothing_to_dismiss"`, `"not_found"`

### Shape `DismissalResult`

An answer may carry members not listed here; a client ignores them.

Members of DismissalResult

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `outcome` | [`DismissalOutcome`](#shape-dismissaloutcome) | yes | |

### Shape `DismissalSet`

A member not listed here is refused.

Members of DismissalSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `release_key` | string | yes | exactly `32` bytes |

### Shape `DisplaySettings`

An answer may carry members not listed here; a client ignores them.

Members of DisplaySettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `columns` | array of string or null | yes | |
| `include_alt_upgrades` | boolean | yes | |
| `shortcuts_off` | boolean | yes | |

### Shape `DisplaySettingsInput`

A member not listed here is refused.

Members of DisplaySettingsInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `columns` | array of string or null | yes | |
| `include_alt_upgrades` | boolean | yes | |
| `shortcuts_off` | boolean | yes | |

### Shape `Entry`

An answer may carry members not listed here; a client ignores them.

Members of Entry

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `build` | string | yes | |
| `copies` | array of [`Copy`](#shape-copy) or null | yes | |
| `dismissals` | array of [`Dismissal`](#shape-dismissal) or null | yes | |
| `grabs` | array of [`CopyGrabs`](#shape-copygrabs) or null | yes | |
| `items` | array of [`ArrItem`](#shape-arritem) or null | yes | |
| `mapping` | [`Mapping`](#shape-mapping) | no | |
| `override` | [`Override`](#shape-override) | no | |
| `override_tag` | string | yes | |
| `report_url` | string | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seadex` | [`SeaDexRecord`](#shape-seadexrecord) | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `EntryChecked`

An answer may carry members not listed here; a client ignores them.

Members of EntryChecked

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `copies` | array of [`CopyChecked`](#shape-copychecked) or null | yes | |

### Shape `EntryGrabs`

An answer may carry members not listed here; a client ignores them.

Members of EntryGrabs

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `build` | string | yes | |
| `grabs` | array of [`CopyHistory`](#shape-copyhistory) or null | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `EnvelopeField`

An answer may carry members not listed here; a client ignores them.

Members of EnvelopeField

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | string | yes | |
| `message` | string | yes | |
| `path` | string | yes | |
| `range` | [`EnvelopeRange`](#shape-enveloperange) | no | |

### Shape `EnvelopeRange`

An answer may carry members not listed here; a client ignores them.

Members of EnvelopeRange

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `max` | integer | no | `-9007199254740991` to `9007199254740991` |
| `min` | integer | no | `-9007199254740991` to `9007199254740991` |
| `of` | [`RangeUnit`](#shape-rangeunit) | yes | |

### Shape `EpisodeRef`

An answer may carry members not listed here; a client ignores them.

Members of EpisodeRef

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `episode` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `season` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `ExportFormat`

Type\: one of `"md"`, `"csv"`, `"json"`

### Shape `Feed`

An answer may carry members not listed here; a client ignores them.

Members of Feed

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `generation` | integer | yes | `0` to `9007199254740991` |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `scopes` | array of [`FeedScope`](#shape-feedscope) or null | yes | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `FeedKey`

An answer may carry members not listed here; a client ignores them.

Members of FeedKey

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `created_at` | string | yes | format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `last_used` | string | no | format `"date-time"` |
| `name` | string | yes | |
| `prefix` | string | yes | |
| `revoked_at` | string | no | format `"date-time"` |
| `suffix` | string | yes | |

### Shape `FeedKeyCreated`

An answer may carry members not listed here; a client ignores them.

Members of FeedKeyCreated

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `created_at` | string | yes | format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `key` | string | yes | |
| `last_used` | string | no | format `"date-time"` |
| `name` | string | yes | |
| `prefix` | string | yes | |
| `revoked_at` | string | no | format `"date-time"` |
| `suffix` | string | yes | |

### Shape `FeedKeyName`

A member not listed here is refused.

Members of FeedKeyName

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `name` | string | yes | |

### Shape `FeedKeys`

An answer may carry members not listed here; a client ignores them.

Members of FeedKeys

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `keys` | array of [`FeedKey`](#shape-feedkey) or null | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `FeedScope`

An answer may carry members not listed here; a client ignores them.

Members of FeedScope

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `configured` | boolean | yes | |
| `scope` | string | yes | |
| `served` | integer | yes | `0` to `9007199254740991` |

### Shape `FeedWithheld`

Type\: one of `"no_stated_run"`, `"series_not_in_sonarr"`, `"no_mapping"`, `"filtered"`, `"unobtainable"`

### Shape `FiltersSettings`

An answer may carry members not listed here; a client ignores them.

Members of FiltersSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `animebytes` | boolean | yes | |
| `arr_tags_exclude` | array of string or null | yes | |
| `arr_tags_include` | array of string or null | yes | |
| `exclude_remux` | boolean | yes | |
| `exclude_specials` | boolean | yes | |
| `exclude_tags` | map of string to array of string or null or null | yes | |
| `ignore` | array of integer or null | yes | |
| `require_dual_audio` | boolean | yes | |

### Shape `FiltersSettingsInput`

A member not listed here is refused.

Members of FiltersSettingsInput

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `animebytes` | boolean | yes | |
| `arr_tags_exclude` | array of string or null | yes | |
| `arr_tags_include` | array of string or null | yes | |
| `exclude_remux` | boolean | yes | |
| `exclude_specials` | boolean | yes | |
| `exclude_tags` | map of string to array of string or null or null | yes | |
| `ignore` | array of integer or null | yes | |
| `require_dual_audio` | boolean | yes | |

### Shape `Finding`

An answer may carry members not listed here; a client ignores them.

Members of Finding

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | yes | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `announced_at` | string | yes | format `"date-time"` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `arr_url` | string | no | |
| `build` | string | yes | |
| `finding` | string | yes | exactly `12` bytes |
| `held_groups` | array of string or null | yes | |
| `links` | array of [`FindingLink`](#shape-findinglink) or null | yes | |
| `order_name` | string | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `recommended_group` | string | yes | |
| `resolved_at` | string | no | format `"date-time"` |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seadex_url` | string | yes | |
| `season` | integer | no | `-9007199254740991` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `tags` | array of string or null | yes | |
| `title` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `FindingLink`

An answer may carry members not listed here; a client ignores them.

Members of FindingLink

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `tracker` | string | yes | |
| `url` | string | yes | |

### Shape `Flag`

Type\: one of `"1"`, `"0"`

### Shape `GateCode`

Type\: one of `"held"`, `"slowed"`, `"unreachable"`, `"credential_wait"`, `"credential_disabled"`, `"paced"`

### Shape `GateHealth`

Type\: one of `"ok"`, `"degraded"`, `"disabled"`

### Shape `GatePool`

An answer may carry members not listed here; a client ignores them.

Members of GatePool

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `limit` | integer | yes | `0` to `9007199254740991` |
| `remaining` | integer | yes | `0` to `9007199254740991` |
| `reported` | boolean | yes | |
| `reset` | string | no | format `"date-time"` |

### Shape `GateState`

An answer may carry members not listed here; a client ignores them.

Members of GateState

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `code` | [`GateCode`](#shape-gatecode) | no | |
| `health` | [`GateHealth`](#shape-gatehealth) | yes | |
| `pool` | [`GatePool`](#shape-gatepool) | no | |
| `until` | string | no | format `"date-time"` |

### Shape `GrabRecord`

An answer may carry members not listed here; a client ignores them.

Members of GrabRecord

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | no | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `at` | string | no | format `"date-time"` |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `grabbed_at` | string | no | format `"date-time"` |
| `id` | string | yes | |
| `in_progress` | boolean | yes | |
| `indexer` | string | no | |
| `item` | integer | no | `-9007199254740991` to `9007199254740991` |
| `message` | string | no | |
| `progress` | integer | no | `-9007199254740991` to `9007199254740991` |
| `rejections` | array of string | no | |
| `source` | [`GrabSource`](#shape-grabsource) | yes | |
| `state` | [`GrabState`](#shape-grabstate) | yes | |
| `step_message` | array of string | no | |
| `tier` | string | no | |
| `title` | string | yes | |

### Shape `GrabSource`

Type\: one of `"ui"`, `"feed"`, `"arr"`

### Shape `GrabState`

Type\: one of `"sending"`, `"unconfirmed"`, `"grabbed"`, `"downloading"`, `"downloaded"`, `"import_blocked"`, `"download_failed"`, `"not_in_queue"`, `"imported"`, `"failed"`, `"ignored"`, `"refused"`, `"not_seen"`

### Shape `HarvestLatch`

Type\: one of `"malformed"`, `"rejected"`, `"no_progress"`

### Shape `Health`

An answer may carry members not listed here; a client ignores them.

Members of Health

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `components` | array of [`Component`](#shape-component) or null | yes | |
| `notices` | array of [`Notice`](#shape-notice) or null | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `work` | [`Work`](#shape-work) | yes | |

### Shape `HealthDetail`

An answer may carry members not listed here; a client ignores them.

Members of HealthDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `component` | [`Component`](#shape-component) | yes | |
| `credentials` | [`CredentialsDetail`](#shape-credentialsdetail) | no | |
| `prowlarr` | [`ProwlarrDetail`](#shape-prowlarrdetail) | no | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `walk` | [`ArrWalkDetail`](#shape-arrwalkdetail) | no | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `HealthState`

Type\: one of `"ok"`, `"degraded"`, `"failing"`, `"unknown"`, `"not_configured"`

### Shape `HiddenReason`

Type\: one of `"specials_off"`, `"not_placed_in_series"`, `"other_copy_judged"`

### Shape `Holds`

An answer may carry members not listed here; a client ignores them.

Members of Holds

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `episodes` | integer | no | `0` to `9007199254740991` |
| `groups` | array of string or null | yes | |
| `revision` | string | no | |
| `specials` | integer | no | `0` to `9007199254740991` |

### Shape `IgnoreSaved`

An answer may carry members not listed here; a client ignores them.

Members of IgnoreSaved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `version` | integer | yes | `0` to `9007199254740991` |

### Shape `IndexerSave`

A member not listed here is refused.

Members of IndexerSave

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ab_passkey` | string | no | |
| `ab_torznab_url` | string | yes | |
| `clear` | array of string or null | no | |
| `nyaa_torznab_url` | string | yes | |
| `prowlarr_key` | string | no | |

### Shape `IndexerSettings`

An answer may carry members not listed here; a client ignores them.

Members of IndexerSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `ab_torznab_url` | string | yes | |
| `nyaa_torznab_url` | string | yes | |

### Shape `KeyVerdict`

Type\: one of `"accepted"`, `"credential_wait"`, `"credential_disabled"`

### Shape `LastChange`

Type\: one of `"added"`, `"found"`, `"resolved"`, `"cleared"`, `"verdict"`, `"hidden"`, `"kept"`

### Shape `LastSeen`

An answer may carry members not listed here; a client ignores them.

Members of LastSeen

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | no | format `"date-time"` |
| `seq` | integer | yes | `0` to `9007199254740991` |

### Shape `LastSeenSet`

A member not listed here is refused.

Members of LastSeenSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `seq` | integer | yes | `0` to `9007199254740991` |

### Shape `LastSeenUndo`

A member not listed here is refused.

Members of LastSeenUndo

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `undo_of` | integer | yes | `0` to `9007199254740991` |

### Shape `Library`

An answer may carry members not listed here; a client ignores them.

Members of Library

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `items` | array of [`LibraryCopy`](#shape-librarycopy) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `total` | integer | yes | `0` to `999999999999999` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `LibraryCopy`

An answer may carry members not listed here; a client ignores them.

Members of LibraryCopy

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | [`Action`](#shape-action) | no | |
| `action_reason` | string | no | |
| `al_id` | integer | yes | `1` to `2147483647` |
| `alt_titles` | array of string or null | yes | |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `baseline` | boolean | yes | |
| `by_size` | boolean | yes | |
| `dismissal` | [`CopyDismissal`](#shape-copydismissal) | no | |
| `filter` | string | no | |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `hidden_reason` | [`HiddenReason`](#shape-hiddenreason) | no | |
| `holds` | [`Holds`](#shape-holds) | yes | |
| `id` | string | yes | |
| `item` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `kept_from` | string | no | format `"date-time"` |
| `kept_reason` | string | no | |
| `last_change` | [`LastChange`](#shape-lastchange) | yes | |
| `matched_by` | [`MatchedBy`](#shape-matchedby) | no | |
| `monitored` | boolean | no | |
| `new` | boolean | yes | |
| `numbering` | [`Numbering`](#shape-numbering) | no | |
| `offers` | [`CopyOffers`](#shape-copyoffers) | yes | |
| `order_name` | string | no | |
| `place_cause` | [`PlaceCause`](#shape-placecause) | no | |
| `release_key` | string | no | |
| `releases` | array of [`CopyRelease`](#shape-copyrelease) or null | yes | |
| `scope` | [`CopyScope`](#shape-copyscope) | yes | |
| `seadex` | array of [`SeaDexRelease`](#shape-seadexrelease) or null | yes | |
| `shape` | [`CopyShape`](#shape-copyshape) | yes | |
| `stale_inputs` | string | no | format `"date-time"` |
| `state_seq` | integer | yes | `0` to `9007199254740991` |
| `state_since` | string | yes | format `"date-time"` |
| `tier` | string | no | |
| `title` | string | yes | |
| `verdict` | [`Verdict`](#shape-verdict) | no | |
| `version` | integer | yes | `0` to `9007199254740991` |
| `withheld` | string | no | |
| `year` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `LibraryCounts`

An answer may carry members not listed here; a client ignores them.

Members of LibraryCounts

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `facets` | [`LibraryFacets`](#shape-libraryfacets) | yes | |
| `matched` | integer | yes | `0` to `9007199254740991` |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `total` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `LibraryFacets`

An answer may carry members not listed here; a client ignores them.

Members of LibraryFacets

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `action` | map of string to integer or null | yes | |
| `arr` | map of string to integer or null | yes | |
| `dismissed` | map of string to integer or null | yes | |
| `hidden` | map of string to integer or null | yes | |
| `ignored` | map of string to integer or null | yes | |
| `monitored` | map of string to integer or null | yes | |
| `need` | map of string to integer or null | yes | |
| `seen` | map of string to integer or null | yes | |
| `special` | map of string to integer or null | yes | |
| `verdict` | map of string to integer or null | yes | |

### Shape `LibraryFilter`

Type\: one of `"in"`, `"out"`, `"unmonitored"`

### Shape `LibrarySort`

Type\: one of `"title"`, `"-title"`, `"arr"`, `"-arr"`, `"verdict"`, `"-verdict"`, `"action"`, `"-action"`, `"size"`, `"-size"`, `"change"`, `"-change"`, `"special"`, `"-special"`

### Shape `LogLevel`

Type\: one of `"debug"`, `"info"`, `"warn"`, `"error"`

### Shape `LogLevelSet`

A member not listed here is refused.

Members of LogLevelSet

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `level` | [`LogLevel`](#shape-loglevel) | yes | |

### Shape `Mapping`

An answer may carry members not listed here; a client ignores them.

Members of Mapping

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `anidb_id` | integer | no | `-9007199254740991` to `9007199254740991` |
| `season_kind` | string | no | |
| `season_tvdb` | integer | no | `-9007199254740991` to `9007199254740991` |
| `tmdb_movies` | array of integer | no | |
| `tvdb_id` | integer | no | `-9007199254740991` to `9007199254740991` |

### Shape `MatchedBy`

Type\: one of `"mapping"`, `"title"`

### Shape `NeedFilter`

Type\: one of `"any"`, `"upgrade"`, `"manual"`, `"maybe"`, `"withheld"`

### Shape `Notice`

An answer may carry members not listed here; a client ignores them.

Members of Notice

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `at` | string | no | format `"date-time"` |
| `backup_at` | string | no | format `"date-time"` |
| `kind` | [`NoticeKind`](#shape-noticekind) | yes | |

### Shape `NoticeKind`

Type\: one of `"store_restored"`

### Shape `Numbering`

Type\: one of `"same"`, `"differs"`

### Shape `OIDCHeld`

Type\: one of `"oidc_multi_factor_unset"`

### Shape `OIDCSave`

A member not listed here is refused.

Members of OIDCSave

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `client_id` | string | yes | |
| `client_secret` | string | no | |
| `enabled` | boolean | yes | |
| `issuer` | string | yes | |
| `label` | string | yes | |
| `multi_factor_claim` | string | yes | |
| `multi_factor_values` | array of string or null | yes | |

### Shape `OIDCSettings`

An answer may carry members not listed here; a client ignores them.

Members of OIDCSettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `client_id` | string | yes | |
| `enabled` | boolean | yes | |
| `issuer` | string | yes | |
| `label` | string | yes | |
| `multi_factor_claim` | string | yes | |
| `multi_factor_values` | array of string or null | yes | |

### Shape `OfferVerdict`

Type\: one of `"approved"`, `"rejected"`, `"temporarily_rejected"`

### Shape `Only`

Type\: one of `"1"`

### Shape `OpenCheck`

Type\: one of `"same"`, `"updated"`, `"gone"`, `"error"`

### Shape `Override`

An answer may carry members not listed here; a client ignores them.

Members of Override

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `mapping` | [`Mapping`](#shape-mapping) | yes | |
| `saved_at` | string | yes | format `"date-time"` |
| `version` | integer | yes | `0` to `9007199254740991` |

### Shape `OverrideBody`

A member not listed here is refused.

Members of OverrideBody

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `record` | any JSON value | yes | |

### Shape `OverridePreview`

An answer may carry members not listed here; a client ignores them.

Members of OverridePreview

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `copies` | array of [`CopyPreview`](#shape-copypreview) or null | yes | |

### Shape `OverrideRemoved`

An answer may carry members not listed here; a client ignores them.

Members of OverrideRemoved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |

### Shape `OverrideRow`

An answer may carry members not listed here; a client ignores them.

Members of OverrideRow

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `override` | [`Override`](#shape-override) | yes | |
| `tag` | string | yes | |

### Shape `OverrideSaved`

An answer may carry members not listed here; a client ignores them.

Members of OverrideSaved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `saved_at` | string | yes | format `"date-time"` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `tag` | string | yes | |
| `version` | integer | yes | `0` to `9007199254740991` |

### Shape `Overrides`

An answer may carry members not listed here; a client ignores them.

Members of Overrides

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `overrides` | array of [`OverrideRow`](#shape-overriderow) or null | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `OverridesImport`

A member not listed here is refused.

Members of OverridesImport

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `dry_run` | boolean | yes | |
| `overrides` | any JSON value | yes | |
| `replace` | boolean | yes | |

### Shape `OverridesImported`

An answer may carry members not listed here; a client ignores them.

Members of OverridesImported

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `added` | integer | yes | `0` to `9007199254740991` |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `removed` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `unchanged` | integer | yes | `0` to `9007199254740991` |
| `updated` | integer | yes | `0` to `9007199254740991` |

### Shape `PassCancelled`

An answer may carry members not listed here; a client ignores them.

Members of PassCancelled

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `pass_id` | integer | yes | `1` to `9007199254740991` |
| `state` | [`CancelState`](#shape-cancelstate) | yes | |

### Shape `PassKind`

Type\: one of `"reconcile"`, `"tick"`, `"reevaluate"`, `"entry"`

### Shape `PassPhase`

Type\: one of `"queued"`, `"started"`, `"probing"`, `"walking_sonarr"`, `"walking_radarr"`, `"checking_mapping"`, `"fetching_catalogue"`, `"fetching_window"`, `"fetching_entries"`, `"reading_items"`, `"building_feed"`, `"advancing_feed"`, `"matching"`, `"publishing"`

### Shape `PassStart`

A member not listed here is refused.

Members of PassStart

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `kind` | [`StartKind`](#shape-startkind) | yes | |

### Shape `PassStarted`

An answer may carry members not listed here; a client ignores them.

Members of PassStarted

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `pass_id` | integer | yes | `1` to `9007199254740991` |
| `position` | integer | yes | `0` to `9007199254740991` |

### Shape `PhaseDuration`

An answer may carry members not listed here; a client ignores them.

Members of PhaseDuration

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `duration_ms` | integer | yes | `0` to `9007199254740991` |
| `phase` | [`PassPhase`](#shape-passphase) | yes | |

### Shape `PlaceCause`

Type\: one of `"not_placed"`, `"order_no_mapping_id"`, `"order_no_sonarr_id"`, `"order_not_in_order"`

### Shape `ProwlarrClass`

Type\: one of `"credentials"`, `"rate_limited"`, `"malformed"`, `"rejected"`, `"unavailable"`

### Shape `ProwlarrDetail`

An answer may carry members not listed here; a client ignores them.

Members of ProwlarrDetail

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `failures` | array of [`ProwlarrFailures`](#shape-prowlarrfailures) or null | yes | |
| `harvest_latch` | [`HarvestLatch`](#shape-harvestlatch) | no | |
| `last_at` | string | no | format `"date-time"` |
| `last_class` | [`ProwlarrClass`](#shape-prowlarrclass) | no | |
| `last_error` | string | no | |
| `latency_ms` | integer | yes | `0` to `9007199254740991` |
| `successes` | integer | yes | `0` to `9007199254740991` |

### Shape `ProwlarrFailures`

An answer may carry members not listed here; a client ignores them.

Members of ProwlarrFailures

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `class` | [`ProwlarrClass`](#shape-prowlarrclass) | yes | |
| `count` | integer | yes | `0` to `9007199254740991` |

### Shape `QueuedPass`

An answer may carry members not listed here; a client ignores them.

Members of QueuedPass

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `id` | integer | yes | `1` to `9007199254740991` |
| `kind` | [`PassKind`](#shape-passkind) | yes | |

### Shape `RangeUnit`

Type\: one of `"value"`, `"characters"`, `"bytes"`, `"items"`

### Shape `ReleaseCopy`

An answer may carry members not listed here; a client ignores them.

Members of ReleaseCopy

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `grab` | [`GrabRecord`](#shape-grabrecord) | no | |
| `id` | string | no | |
| `monitored` | boolean | no | |
| `title` | string | no | |

### Shape `ReleaseItem`

An answer may carry members not listed here; a client ignores them.

Members of ReleaseItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | no | `1` to `2147483647` |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `copies` | array of [`ReleaseCopy`](#shape-releasecopy) or null | yes | |
| `first_seen` | string | yes | format `"date-time"` |
| `key` | string | yes | |
| `seadex` | string | no | |
| `title` | string | yes | |
| `tracker` | string | yes | |

### Shape `ReleaseStatus`

Type\: one of `"not_grabbed"`, `"sending"`, `"unconfirmed"`, `"grabbed"`, `"downloading"`, `"downloaded"`, `"import_blocked"`, `"download_failed"`, `"not_in_queue"`, `"imported"`, `"failed"`, `"ignored"`, `"refused"`, `"not_seen"`, `"unknown"`

### Shape `Releases`

An answer may carry members not listed here; a client ignores them.

Members of Releases

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `items` | array of [`ReleaseItem`](#shape-releaseitem) or null | yes | |
| `next_cursor` | string | no | |
| `offset` | integer | yes | `0` to `999999999999999` |
| `prev_cursor` | string | no | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `total` | integer | yes | `0` to `999999999999999` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `RestoreItem`

A member not listed here is refused.

Members of RestoreItem

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `al_id` | integer | yes | `1` to `2147483647` |
| `arr` | [`Arr`](#shape-arr) | yes | |

### Shape `RunOutcome`

Type\: one of `"ok"`, `"degraded"`, `"failed"`, `"cancelled"`, `"skipped"`, `"interrupted"`

### Shape `RunRow`

An answer may carry members not listed here; a client ignores them.

Members of RunRow

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `baseline` | boolean | yes | |
| `changed` | integer | yes | `0` to `9007199254740991` |
| `class` | string | no | |
| `findings` | integer | yes | `0` to `9007199254740991` |
| `finished` | string | no | format `"date-time"` |
| `id` | integer | yes | `1` to `9007199254740991` |
| `judged` | integer | yes | `0` to `9007199254740991` |
| `kind` | [`PassKind`](#shape-passkind) | yes | |
| `new_items` | integer | yes | `0` to `9007199254740991` |
| `outcome` | [`RunOutcome`](#shape-runoutcome) | no | |
| `phase` | [`PassPhase`](#shape-passphase) | yes | |
| `phase_durations` | array of [`PhaseDuration`](#shape-phaseduration) | no | |
| `queued` | string | yes | format `"date-time"` |
| `reasons` | array of string | no | |
| `removed` | integer | yes | `0` to `9007199254740991` |
| `skipped` | array of [`SkippedArr`](#shape-skippedarr) | no | |
| `started` | string | no | format `"date-time"` |
| `step` | integer | no | `0` to `9007199254740991` |
| `steps` | integer | no | `0` to `9007199254740991` |
| `trigger` | string | yes | |

### Shape `RunningPass`

An answer may carry members not listed here; a client ignores them.

Members of RunningPass

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `id` | integer | yes | `1` to `9007199254740991` |
| `kind` | [`PassKind`](#shape-passkind) | yes | |
| `phase` | [`PassPhase`](#shape-passphase) | yes | |
| `started` | string | yes | format `"date-time"` |
| `step` | integer | no | `0` to `9007199254740991` |
| `steps` | integer | no | `0` to `9007199254740991` |

### Shape `Scope`

Type\: one of `"season"`, `"episodes"`

### Shape `SeaDexFilter`

Type\: one of `"best"`, `"alt"`

### Shape `SeaDexRecord`

An answer may carry members not listed here; a client ignores them.

Members of SeaDexRecord

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `incomplete` | boolean | yes | |
| `notes` | string | yes | |
| `theoretical_best` | string | no | |
| `url` | string | yes | |

### Shape `SeaDexRelease`

An answer may carry members not listed here; a client ignores them.

Members of SeaDexRelease

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `best` | boolean | yes | |
| `bytes` | integer | no | `0` to `9007199254740991` |
| `current_bytes` | integer | no | `0` to `9007199254740991` |
| `group` | string | yes | |
| `tracker` | string | yes | |
| `url` | string | no | |

### Shape `SearchNote`

Type\: one of `"anime_season_query"`, `"single_episode_season"`, `"absolute_special"`

### Shape `SecretChange`

Type\: one of `"kept"`, `"replaced"`, `"cleared"`

### Shape `SecretEntry`

An answer may carry members not listed here; a client ignores them.

Members of SecretEntry

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `change` | [`SecretChange`](#shape-secretchange) | no | |
| `state` | [`SecretState`](#shape-secretstate) | yes | |

### Shape `SecretState`

Type\: one of `"set"`, `"not_set"`, `"unreadable"`

### Shape `SecurityLogKind`

Type\: one of `"public_url_changed"`, `"oidc_provider_changed"`, `"second_factor_changed"`, `"session_limits_changed"`

### Shape `SecuritySave`

A member not listed here is refused.

Members of SecuritySave

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `clear` | array of string or null | no | |
| `confirm_rp_id_move` | boolean | no | |
| `oidc` | [`OIDCSave`](#shape-oidcsave) | yes | |
| `public_url` | string | yes | |
| `require_second_factor` | boolean | yes | |
| `session_absolute_minutes` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `session_idle_minutes` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `SecuritySettings`

An answer may carry members not listed here; a client ignores them.

Members of SecuritySettings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `oidc` | [`OIDCSettings`](#shape-oidcsettings) | yes | |
| `oidc_error` | string | yes | |
| `oidc_held` | [`OIDCHeld`](#shape-oidcheld) | no | |
| `public_url` | string | yes | |
| `require_second_factor` | boolean | yes | |
| `session_absolute_minutes` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `session_idle_minutes` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `SeenFilter`

Type\: one of `"new"`, `"changed"`, `"resolved"`, `"verdict"`, `"cleared"`, `"added"`, `"hidden"`, `"kept"`

### Shape `Settings`

An answer may carry members not listed here; a client ignores them.

Members of Settings

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `checks` | [`ChecksSettings`](#shape-checkssettings) | no | |
| `connections` | [`ConnectionsSettings`](#shape-connectionssettings) | no | |
| `display` | [`DisplaySettings`](#shape-displaysettings) | no | |
| `filters` | [`FiltersSettings`](#shape-filterssettings) | no | |
| `indexer` | [`IndexerSettings`](#shape-indexersettings) | no | |
| `part` | string | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `saved_at` | string | no | format `"date-time"` |
| `secrets` | map of string to [`SecretEntry`](#shape-secretentry) | no | |
| `security` | [`SecuritySettings`](#shape-securitysettings) | no | |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `tag` | string | yes | |
| `version` | integer | yes | `0` to `9007199254740991` |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `SettingsSave`

A member not listed here is refused.

Members of SettingsSave

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `checks` | [`ChecksSettingsInput`](#shape-checkssettingsinput) | no | |
| `connections` | [`ConnectionsSave`](#shape-connectionssave) | no | |
| `filters` | [`FiltersSettingsInput`](#shape-filterssettingsinput) | no | |
| `indexer` | [`IndexerSave`](#shape-indexersave) | no | |
| `security` | [`SecuritySave`](#shape-securitysave) | no | |

### Shape `SettingsSaved`

An answer may carry members not listed here; a client ignores them.

Members of SettingsSaved

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `changed` | integer | no | `0` to `9007199254740991` |
| `checks` | [`ChecksSettings`](#shape-checkssettings) | no | |
| `connections` | [`ConnectionsSettings`](#shape-connectionssettings) | no | |
| `display` | [`DisplaySettings`](#shape-displaysettings) | no | |
| `filters` | [`FiltersSettings`](#shape-filterssettings) | no | |
| `indexer` | [`IndexerSettings`](#shape-indexersettings) | no | |
| `part` | string | yes | |
| `saved_at` | string | no | format `"date-time"` |
| `secrets` | map of string to [`SecretEntry`](#shape-secretentry) | no | |
| `security` | [`SecuritySettings`](#shape-securitysettings) | no | |
| `seq` | integer | no | `0` to `9007199254740991` |
| `tag` | string | yes | |
| `version` | integer | yes | `0` to `9007199254740991` |

### Shape `SinceMark`

Type\: one of `"mark"`

### Shape `SkippedArr`

An answer may carry members not listed here; a client ignores them.

Members of SkippedArr

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr` | [`Arr`](#shape-arr) | yes | |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |
| `reason` | string | yes | |

### Shape `StartKind`

Type\: one of `"tick"`, `"reconcile"`, `"reevaluate"`

### Shape `StoreVerify`

An answer may carry members not listed here; a client ignores them.

Members of StoreVerify

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `faults` | array of string or null | yes | |

### Shape `Tag`

An answer may carry members not listed here; a client ignores them.

Members of Tag

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `count` | integer | yes | `0` to `9007199254740991` |
| `label` | string | yes | |
| `state` | [`TagState`](#shape-tagstate) | yes | |
| `tag` | string | yes | |

### Shape `TagState`

Type\: one of `"in_use"`, `"not_in_seadex"`

### Shape `Tags`

An answer may carry members not listed here; a client ignores them.

Members of Tags

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `build` | string | yes | |
| `rev` | integer | yes | `0` to `9007199254740991` |
| `seq` | integer | yes | `0` to `9007199254740991` |
| `store_epoch` | string | yes | |
| `tags` | array of [`Tag`](#shape-tag) or null | yes | |
| `wire` | integer | yes | `-9007199254740991` to `9007199254740991` |

### Shape `TrackerFilter`

Type\: one of `"nyaa"`, `"ab"`

### Shape `UnreachableCause`

Type\: one of `"dns"`, `"refused"`, `"reset"`, `"tls"`, `"unknown"`

### Shape `UnreadSeries`

An answer may carry members not listed here; a client ignores them.

Members of UnreadSeries

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `arr_id` | integer | yes | `-9007199254740991` to `9007199254740991` |
| `failure` | [`ArrFailure`](#shape-arrfailure) | no | |

### Shape `Upstream`

An answer may carry members not listed here; a client ignores them.

Members of Upstream

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `message` | string | yes | |
| `service` | string | yes | |
| `status` | integer | no | `100` to `599` |

### Shape `Verdict`

Type\: one of `"have_best"`, `"have_alt"`, `"have_older_revision"`, `"have_unlisted"`, `"unverified"`, `"unattributed"`, `"withheld"`, `"no_file"`, `"not_on_seadex"`

### Shape `Work`

An answer may carry members not listed here; a client ignores them.

Members of Work

| Member | Type | Required | Constraints |
| --- | --- | --- | --- |
| `queued` | array of [`QueuedPass`](#shape-queuedpass) or null | yes | |
| `running` | [`RunningPass`](#shape-runningpass) | no | |

Generated by wiregen from the OpenAPI document; wire version `cf9367709a5a8bff`.
