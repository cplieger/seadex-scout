# The HTTP API

The web UI reads and changes everything through seadex-scout's HTTP API, and a script can use the same API with an API key. This page covers how a request is admitted. The OpenAPI document lists every route, its parameters, its answers and the error codes each route can answer.

## Where it is

The API is on port `9118`, under `/api/`, and answers only on the host names the web UI answers on ([Security](hardening.md#what-the-ports-expose)). The sign-in and account routes are under `/api/auth/`. The API describes itself with no sign-in: `/api/reference` is a page to read, the same as [this one](api-reference.md), and `/api/openapi.json` is the OpenAPI document for a program. Every API answer names both in a `Link` header. The ops port, `8119`, serves only `/healthz`, `/readyz` and `/metrics`, and has no API routes and no OpenAPI document.

Every request that signs in, a browser session or an API key, works only at an HTTPS address. Over plain HTTP it gets `403` with the code `auth_https_required` ([HTTPS only](hardening.md#https-only)).

## Signing a request

A request carries one of two credentials:

- **A browser session**, the `__Host-ssc_session` cookie that signing in to the web UI sets.
- **An API key**, sent as `Authorization: Bearer <key>`. Make one in Settings, Account, with the scope `read`, `operate` or `admin`. An API key never reaches the sign-in and account routes under `/api/auth/`, and a feed key is not an API key.

## The classes

Each route belongs to one class, which the OpenAPI document names:

| Class | Who may call it | Routes |
| --- | --- | --- |
| `public` | anyone, with no credential | the reference page and the OpenAPI document |
| `read` | the owner's session, or a key of any scope | every read: the library, an entry, activity, releases, the feed, health, tags, the overrides and their export, an override preview, the live events |
| `operate` | the owner's session, or an `operate` or `admin` key | starting and cancelling checks, re-checking and verifying an entry, dismissals, the ignore list, the last-seen mark |
| `admin` | the owner's session, or an `admin` key | reading and saving settings, the log level, saving, removing and importing overrides, the feed keys, the store check |
| `person` | the owner's session alone, signed in or confirmed within the last 10 minutes | the store backup download |

A key below the route's class gets `403` `auth_scope_required`. Any key on a `person` route gets `403` `person_required`, and a session that has not signed in or confirmed its identity within 10 minutes gets `403` `auth_recent_auth_required`; confirm it in the web UI and resend.

## Person-only changes

Some changes go through an `admin` route but only a person may make them, because they change where a stored secret is sent or how anyone signs in. A settings save makes one when it:

- changes an address seadex-scout sends a secret to: `sonarr.url`, `radarr.url`, `nyaa_torznab_url` or `ab_torznab_url`;
- sets or clears a secret: `sonarr.api_key`, `radarr.api_key`, `prowlarr_key` or `ab_passkey`;
- changes anything in the Security part.

A connection test (`POST /api/settings/connections/{arr}/test`) that names a `url` other than the arr's saved one is person-only for the same reason, since it sends the arr's API key to that address.

An API key's save that makes one gets `403` `person_required`, with `reason` `secret_retarget` and `fields` naming each address or secret, or `reason` `security_part`, and saves nothing. The same save with those addresses and secrets unchanged goes through. From a session, the change needs a sign-in within the last 10 minutes; a confirmation by an authenticator code alone is not enough, and the save answers `403` `auth_recent_auth_required` with `reason` `full_sign_in`.

## Secrets in settings

A settings part's secrets never cross in an answer. The Connections, Indexer and Security parts answer a `secrets` object keyed by each secret's path, such as `sonarr.api_key`, giving its `state`: `set`, `not_set`, or `unreadable` when the stored value is sealed with another key file. A save's answer adds each one's `change`: `kept`, `replaced` or `cleared`. A save sends a secret in its write-only field, such as `connections.sonarr.api_key`, and leaves the field out to keep it. To clear one, list its path in the part's `clear` array. An empty value, `null`, a `clear` entry that is no secret of the part, and a secret both sent and cleared are each refused with a field error, and the whole save with them.

## Refusals

A request the gate refuses runs nothing:

| Status | Code | When |
| --- | --- | --- |
| `401` | `auth_required` | no session and no key. The answer carries `WWW-Authenticate` |
| `401` | `auth_session_expired` | the session ended |
| `401` | `auth_key_invalid` | the key is unknown, revoked or expired |
| `403` | `auth_scope_required` | the key's scope is below the route's class |
| `403` | `person_required` | a key on a `person` route or a person-only change |
| `403` | `auth_recent_auth_required` | the session has not signed in recently enough |
| `403` | `auth_https_required` | a plain HTTP request |
| `429` | `rate_limited` | the key is over its request rate. Wait the `Retry-After` delay |
| `429` | `held_limit` | the live events stream only: 16 streams are already open for this session or key, or 64 in all. Close one, then reconnect |
| `503` | `auth_unavailable` | the account store did not answer. Retry after `Retry-After`, 5 seconds |

Every error answer is JSON in one shape: `code`, `message`, `remediation` and `request_id`, plus `reason`, `fields`, `retry_after_ms` or `detail` where the code has them. In the OpenAPI document, each route's error answers list the codes it can answer, with their status and remediation, under `x-error-codes`.

## Lists

The activity log (`GET /api/activity`) and the releases list (`GET /api/releases`) answer one page at a time, newest first. `limit` sets the page size, 1 to 200, and is 50 when absent. A page answers:

- `items`, the page's rows;
- `offset`, the number of rows before the page's first, and `total`, the number matching the query, both counted in the same read as the page;
- `next_cursor`, absent on the last page, and `prev_cursor`, absent on the first.

To read the next or the previous page, send the same query with `cursor` set to that value. Rows added while you page, and rows that change (a grab whose state moves on), arrive above the first page; the pages you follow never repeat a row. A cursor opens only on the list and the query it was read for, for the owner's sessions or the key that read it, and stops opening when seadex-scout restarts and after 24 hours. Any other cursor gets `400` `cursor_invalid`: read the list again without one.

The activity log's `kind` takes `pass` or `grab`, one `kind=` per kind, in any order: `kind=pass&kind=grab` keeps runs and grab records. A value outside these, or a parameter the route does not list, gets `400` `bad_query`. The releases list's `status` works the same way, one `status=` per status: `status=not_grabbed&status=unknown` keeps copies with no grab record and copies whose arr's history cannot be read.

## The library

`GET /api/library` answers the copies a query matches, one page at a time, in the same page shape as the lists above. Each row is a copy with its judgement, its offers, its grab record, its dismissal while one is in force, and `new`, whether it changed since your last-visit mark. Its `monitored` is `true` when Sonarr or Radarr monitors the title and something of what the copy covers: the movie, its season or an episode of it, one of its own episodes or specials, or for a whole series one of its seasons. It is `false` when the title or all of that is not monitored, and absent when no check has read it, as on a hidden copy. It never changes a verdict or a finding. The query takes these parameters, each optional; a list-valued one takes one parameter per value, in any order:

| Parameter | Values | Absent means |
| --- | --- | --- |
| `need` | `any`, or one `need=` per group: `upgrade`, `manual`, `maybe`, `withheld` | every copy |
| `alt` | `1` or `0`: count an upgrade over a copy you hold as an alt | your Display setting |
| `seen` | `new` or `changed` since your last-visit mark, or one `seen=` per change: `resolved`, `verdict`, `cleared`, `added`, `hidden`, `kept` | no last-visit filter |
| `q` | text matched against titles, alt titles and release groups, or an exact AniList id | no text filter |
| `arr`, `verdict`, `action` | one code per parameter | any |
| `special` | `1` or `0` | any |
| `monitored` | `true` or `false`; neither lists a copy whose `monitored` is absent | any |
| `ignored`, `dismissed` | `1`: only the copies of ignored entries, or only the copies with a dismissal in force | listed, and left out of every `need` group and of `seen=new` |
| `hidden` | `1`: only the copies the matcher hides | left out |
| `changes` | a `seq` a settings or override save answered: the copies that save changed and no later write changed again | no such filter |
| `sort` | `title`, `arr`, `verdict`, `action`, `size`, `change` or `special`, with a `-` prefix for descending | the most actionable first: by verdict then title, or with `need` set, new copies first, then newer revisions, then the larger size change. With `q` set: an equal AniList id first, then titles starting with the text |

`GET /api/library/counts` takes the same query without `sort`, `limit` or `cursor`, and answers `total`, the copies the matcher does not hide, `matched`, the copies the query matches, and `facets`: for each filter group, the count each of its values would match with that group's own filter replaced by the value and every other filter kept. A page's `total` at a facet value's query equals that facet's count in the same read.

`GET /api/library/export` answers every copy the query matches, in its order, as one file download. It takes the query with `sort` but no `limit` or `cursor`, and `format`, required: `csv` (codes), `md` (a Markdown table in the on-screen words) or `json` (`{"copies": [...], "schema_version": 1}`). `with_hidden=1` adds, after them, the copies `hidden=1` lists under the same query, each with its `hidden_reason`.

## Saves and tags

A settings part, the display settings and each override are saved against the copy you read, so a save never overwrites a change made since. The read answers a `tag`: each settings part (`GET /api/settings/{part}`), each row of `GET /api/overrides`, and an entry's `override_tag` (`GET /api/entries/{al_id}`), which a new override's first save sends. Each save answers the new tag. Send the tag back quoted in `If-Match`, such as `If-Match: "9f86d081884c7d65.2"`, on `PUT /api/settings/{part}`, `PUT /api/me/display`, `PUT /api/overrides/{al_id}` and `DELETE /api/overrides/{al_id}`. A tag is opaque text: compare it whole and never build one.

| Status | Code | When |
| --- | --- | --- |
| `428` | `if_match_required` | the save sent no `If-Match` |
| `400` | `if_match_invalid` | `If-Match` is not one quoted tag |
| `412` | `stale_version` | the row changed since the read, or seadex-scout restarted since. Read it again, reapply the change and resend |

A refused save changes nothing.

## Writes from a script

A key sends no `Account-Expect` header. The web UI sends one with each write, naming the account its page was read for, so a page left open while another account signs in on that browser is refused `409` `account_mismatch` instead of acting as the new account.

A write may name the API version it was built against in `Wire-Version`. A write naming another version than the server's gets `409` `wire_mismatch` and runs nothing; a write naming none runs.

Verifying an entry (`POST /api/entries/{al_id}/verify`) only reads. It asks the arrs for each of the entry's items and stores nothing. When an item changed or is gone, it queues the entry's re-check, and that pass stores the change. If that re-check or a full check is already waiting or running, nothing new is queued and the answer is still `200`; open the entry again once a running check ends.

Testing a connection (`POST /api/settings/connections/{arr}/test`) changes no setting. Send `{}` to test the saved URL, or `{"url": "..."}` to test another address before you save it. The detection and the list stop at a deadline 25 seconds after the check starts; the wait for the arr's connection slot, and the attempt to clear the key's records after a pass, stop 27 seconds after it. A test that is let through writes one log line before anything is sent, whatever the log level. It names the arr and, as scheme, host and port, the address, unless its host is not a plain name or IP address or the text holds a secret seadex-scout holds; when the line cannot be written, nothing is sent. A test answers `404` `not_found` when the arr has no saved URL and none is sent, or when its API key is not set. The answer's `outcome` is `connected`, with the arr's `version`, its API generation and the size of its library in `items` (or `list_failure` when the list call failed), or `failed`, with the `failure` and, when the arr's check named one, the `reason` that says what to fix: `key`, `base_path`, `url`, `wrong_app`, `unsupported`, `not_arr_api` or `server`. A passing test of the saved URL also clears a key seadex-scout had stopped sending after the arr refused it, unless the list call still has the key refused. A second test of the same arr within 10 seconds gets `429` `cooldown_active`.
