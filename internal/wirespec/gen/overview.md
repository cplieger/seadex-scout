The web UI reads and changes everything through this API, and a script can use the same API with an API key. This part says how a request is admitted and how the calls work together. Below it stands every route with its parameters, its answers and the error codes it can answer.

# Where it is

The API is on port `29300`, under `/api/`, over HTTPS alone. It answers to the names the web UI answers to ([Security](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#what-the-ports-expose)). Over plain HTTP, on port `29302`, a request with a credential or a change gets `403` with the code `auth_https_required`, in the home network too.

The certificate is seadex-scout's own, so a script has to trust it. Give it the file `/data/tls-public/bundle.pem`, such as `curl --cacert bundle.pem`.

The API describes itself with no sign-in: `/api/reference` is this page, and `/api/openapi.json` is the OpenAPI document for a program. `/.well-known/api-catalog` leads to both, and every API answer names them in a `Link` header.

# Signing a request

A request carries one of two credentials, never both:

- **A browser session**, the `__Host-seadex_scout_session` cookie that signing in to the web UI sets.
- **An API key**, sent as `Authorization: Bearer <key>`. The owner makes one on the account page, a key with the right `api_keys` makes others, or the server prints one with [`admin create-key`](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#when-you-cannot-sign-in). A feed key is not an API key.

# Rights

The owner may do everything. An API key has the rights ticked for it and no others. Each route asks for one of them, which stands with the route below:

- `view`: every read but those of the settings, an override preview and the live lists. Of the backups it reads the state, which also says when one is made and how many stay. A key reads the last-visit mark in `GET /api/bootstrap`, and only a person sets it.
- `triage`: starting and cancelling checks, checking an entry again, dismissing, hiding, saving, removing and importing overrides.
- `settings`: reading and saving the sections `checks`, `filters`, `display`, `log`, `general` and `backups`, the history and the file of the settings, the check of the store, the list of the backups, making one, and choosing their folder.
- `connections`: reading and saving the sections `sonarr`, `radarr` and `indexer`, their connection tests and the feed keys.
- `api_keys`: listing, making, renaming and deleting API keys, and the security log.

A request without the right gets `403` with the code `auth_right_required`, which names the right. A right that is taken away counts from the next request. Bringing a backup back, deleting one and saving fewer of them take the owner, who signed in a moment ago, and never a key. A key that saves a smaller number in the section `backups`, or switches a kind of backup on again after `0`, gets `person_required`, and `fields` names each of these numbers. The owner's own account, such as the password, the sessions and the known browsers, takes the owner too. `GET /api/auth/apikeys/self` tells a key what it may do and when it ends, with any right.

# The settings

The settings are nine sections: `sonarr`, `radarr`, `indexer`, `checks`, `filters`, `display`, `log`, `general` and `backups`. [Configuration](https://github.com/cplieger/seadex-scout/blob/main/docs/configuration.md#every-setting) lists their fields. Each section has calls of its own, which for `sonarr` are:

- `GET /api/settings/sonarr`: answers the section's `value`, its `tag`, how each secret is, and who saved it last.
- `PUT /api/settings/sonarr`: saves the section whole, against its tag, as "Saves and tags" says.
- `POST /api/settings/sonarr/check`: says what the save would refuse, and saves nothing.
- `POST /api/settings/sonarr/test`: tests the connection as the save would leave it, as "Testing a connection" says. Only `sonarr`, `radarr` and `indexer` have it.

These are for all sections:

- `GET /api/settings/sections`: lists the sections that were saved, and in `missing` what seadex-scout cannot work without: one of `sonarr` and `radarr`. `confirmed` is `false` while somebody has to confirm the settings.
- `POST /api/settings/confirm`: says that the settings are right, under the `tag` of that list. Only the owner can, signed in a moment ago. An API key gets `person_required`.
- `GET /api/settings/changes`: answers who changed which fields and when, newest first, the last 1,000 changes. It never has a value.
- `GET /api/settings/export`: answers all sections as one JSON file, with no secret in it. It asks for both `settings` and `connections`.
- `POST /api/settings/import/check`: says what such a file would change, and saves nothing. It asks for both rights too.
- `POST /api/settings/import`: takes such a file, all of it or nothing. It asks for both rights too.

A save sends every field of the section:

```json
{
  "value": { "enabled": true, "url": "http://192.0.2.10:8989", "public_url": "" },
  "secrets": { "api_key": "..." }
}
```

A secret never comes back in an answer. `secrets` says how each one is: `not_set`, `usable`, or `again`, which means that you have to type it again, because it was sealed with another key file or the settings came from a backup. A save that leaves a secret out keeps it. `"clear": ["api_key"]` removes it.

A field that is refused is named in `fields` with its path and a code, such as `value.url` with `address_user_info` for an address with a user name in it.

Ask the check first, with the same file. `changed` and `after` have the fields that would be new with their values, `fields` what the import would refuse, and `warnings` what the app would delete by the new values. Its `tag` goes with the import, as `?tag=`. Then an import of another file, or after somebody has saved something in between, answers `stale_version`, and you check once more.

An import takes the values of the file in the place of those that are there. The sections `log` and `backups` belong to the installation, so an import leaves them as they are and offers the file's values: `GET /api/settings/log` answers them as `offered` until the next save. The file says which secrets there were, and the answer lists in `secrets_missing` those you have to type. The version of seadex-scout that wrote it takes it, and so does every newer one. A file of a newer version is refused with `settings_file_newer`.

Fewer `keep_days` delete the older finished checks, so such a save takes a person who has signed in or confirmed it a moment ago. An API key is refused with `person_required`, and `fields` names `value.keep_days`. A key may keep them for a longer time. `POST /api/settings/checks/check` says before the save what goes, as the warning `save_deletes` with a `count` and the oldest in `oldest_at`. The first of them goes a day after the save, so a mistyped number can be set right.

After a restore, in a new seadex-scout that finds backups, and after an update that goes by a new number of days, seadex-scout deletes no finished check and no old backup before you have confirmed the settings, and for a day after that. Read `GET /api/settings/sections`, look at the values, then send its `tag` in `If-Match` to `POST /api/settings/confirm`. How many backups stay is not among what comes back: `GET /api/settings/backups` has the numbers of the backup in `offered`, and they count once you save them. Beside each section that deletes, `deletes` in that list says how many things go and how old the oldest is. When a value has changed since that list, the answer is `stale_version` and nothing is confirmed.

# The settings of the sign-in

How you sign in has settings of its own, which lie beside your account and stay as they are when a backup comes back:

- `GET` and `PUT /api/signin/address`: `address`, where you open seadex-scout, or empty, and `aliases`, the further names it answers to.
- `GET` and `PUT /api/signin/factors`: `second_factor`, whether everybody needs one, `true` at first, and `owner_passwords_only`, which changes nothing in an app with one owner.
- `GET` and `PUT /api/signin/reach`: `trusted_proxies`, the reverse proxies in front of seadex-scout, `monitoring_names`, the names your monitoring calls port `29301` by, and `certificate_path` with `key_path`, [a certificate of your own](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#a-certificate-of-your-own), both empty for none.
- `GET` and `PUT /api/signin/stay`: `trusted_days`, 7 at first, and `other_minutes`, 30 at first: how long a sign-in lasts without use.

They are read and saved like the sections above, with a tag, a `check` before the save, `GET /api/signin/changes` for the history, and `GET /api/signin/sections`. A key with the right `settings` reads them. Only the owner saves them, signed in a moment ago, and never a key.

A new `address` is refused with `address_opened_elsewhere` at its field unless you send it from a page that was opened there, so a mistyped name never shuts you out. [Security](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#the-address-of-seadex-scout) says what the address is for.

# What is wrong now

`GET /api/status` answers with a key that has the right `view`, and also while the store cannot be opened. `conditions` lists what is wrong now, and is empty while nothing is:

```json
{
  "conditions": [
    { "code": "walk_failed", "id": "sonarr", "level": "problem", "since": "2026-11-09T12:00:00Z" }
  ]
}
```

- `code` says what is wrong, and `level` whether it is a `problem` or a `warning`. Problems come first. A later version can have more codes, so let a program show one it does not know as it is.
- `id` names what it is about, such as `sonarr`, and is empty where there is only one.
- `since` is when it began. `facts` has numbers and times where a code has some, such as the room left on a disk.

`GET /api/status/codes/all` lists every code with its meaning. The metric `seadex_scout_condition` is at `1` for each code that stands, but for the two about late checks. `deadline_passed` stands once the time in `seadex_scout_scan_deadline_timestamp_seconds` is over, and `full_check_stale` three days after the time in `seadex_scout_last_full_check_timestamp_seconds`. The alerts compare [these two](https://github.com/cplieger/seadex-scout/blob/main/docs/monitoring.md#metrics) with the clock.

`components` has the state of each part, such as Sonarr's library or the indexer, also while it is fine or only degraded. `GET /api/status/components/{component}` adds its details. `time_zone` is the time zone that seadex-scout goes by. `notices` tells of a restore in the last week, and `work` what runs now and when the next full check comes.

# The backups

- `GET /api/backups/runs`: lists the backups, the newest first, with what is in each, what no backup holds, and in `asks` what you have to agree to before it comes back.
- `GET /api/backups/state`: says when the last good one was made, what is wrong, in `settings` at which hour one is made and how many stay, and in `change` how the last restore went.
- `POST /api/backups/make`: begins a backup and answers the name of the attempt. An API key makes one in 5 minutes.
- `GET /api/backups/attempts/{attempt}`: says whether that backup is made.
- `POST /api/backups/restore`: brings a backup back.
- `POST /api/backups/settings`: brings only the settings of a backup back. The rest stays, and nothing restarts.
- `GET /api/backups/replaced` and `POST /api/backups/back`: list what an update, a restore or a reset has replaced, and go back to it.
- `POST /api/backups/withdraw`: takes a restore back that still waits for the restart.
- `DELETE /api/backups/runs/{run}`: deletes a backup.
- `GET /api/backups/folders` and `POST /api/backups/move`: list the folders below `/backups`, and choose one for the backups.

A script makes a backup before an update with a key that has the right `settings`, and reads the attempt until it has `ended`:

```sh
curl --cacert bundle.pem -H "Authorization: Bearer $KEY" -X POST https://192.0.2.10:29300/api/backups/make
```

A restore replaces what was saved since the backup, as the README's [Backups](https://github.com/cplieger/seadex-scout/blob/main/README.md#backups) lists. Send the `run` of the list and a random `wish` of 16 to 64 characters. The answer is `202` with the time in `asked`. seadex-scout then ends, and its next start brings the backup back before it opens the store, so the container needs a restart policy. After that `change` in the state has your `wish` and an `ended`. With `refused` nothing has changed, and the word says why. For a week after a restore `GET /api/status` has a notice `store_restored`. Its `feed_keys_off` says that the feed keys of the backup are off, because the store of that day could not say which of them were revoked since: make a new one and put it into Sonarr and Radarr.

When the key file went away while seadex-scout runs, only its memory still has the key, and a restart would lose it. So a restore and a way back answer `409` `backup_key_file_gone` until the file is at its path again ([When the key file goes away while seadex-scout runs](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#when-the-key-file-goes-away-while-seadex-scout-runs)).

When the store of today is damaged, `asks` in the list has `today_unreadable:seadex-scout`: what only that store holds is lost with the restore. To agree, send the same text in `agreed`. Without it the answer is `409` `backup_not_agreed`, and seadex-scout does not end. When the damage shows only at the next start, `refused` says `today_unreadable`. Then send the call again with that text in `agreed` and a new `wish`.

The calls work while the store of the findings cannot be opened, too, so you can bring a backup back then without the command on the server. Type the API keys of Sonarr, Radarr and Prowlarr again after that, because no backup holds a key. `GET /api/status` answers then as well, with what is wrong with the store in `conditions`.

## A backup in the first setup

While nobody has set seadex-scout up, five of these calls work with the setup code alone. They lie below `/api/backups/setup/`: `runs`, `state`, `folders`, `move` and `restore`. So you can bring a backup back on a new server without stopping the container. Print the code on the server and send it in the header `X-Auth-Setup-Token`. The calls that set up the account also want `Sec-Fetch-Site`, which a browser sends by itself. The function `setup` sends both here:

```sh
URL=https://192.0.2.10:29300
CODE=$(docker exec seadex-scout /seadex-scout admin setup-token)
setup() { curl --cacert bundle.pem -H "X-Auth-Setup-Token: $CODE" -H "Sec-Fetch-Site: same-origin" -H "Content-Type: application/json" "$@"; }
```

Read the folders first, and choose the one with your backups, such as `nas`. New backups go there too. Leave this step out if they lie in `data/backups`.

```sh
setup $URL/api/backups/setup/folders
setup -d '{"folder":"nas"}' $URL/api/backups/setup/move
```

Then list the backups, and bring one back by its `run`. Another store made that backup, so you have to agree to `other_store`.

```sh
setup $URL/api/backups/setup/runs
setup -d '{"run":"<run>","wish":"<16 to 64 random characters>","agreed":["other_store"]}' $URL/api/backups/setup/restore
```

After the restart, print a new code, because a restore ends the old one. Then `change` in the state says how it went.

```sh
CODE=$(docker exec seadex-scout /seadex-scout admin setup-token)
setup $URL/api/backups/setup/state
```

At the end set up your account with the new code, in the web UI or with these calls. The first answers a `ticket`. The second takes it and answers the `uri` that you add to your authenticator app. The third takes the `ticket` and a code of the app, and answers your recovery code.

```sh
setup -d "{\"username\":\"anna@example.com\",\"password\":\"<your password>\",\"token\":\"$CODE\"}" $URL/api/auth/setup/password
setup -d '{"ticket":"<ticket>"}' $URL/api/auth/pending/totp/begin
setup -d '{"ticket":"<ticket>","code":"<code of the app>"}' $URL/api/auth/pending/totp/finish
```

A call without the code, or with a wrong one, gets `403` `auth_setup_refused`, and so does every call once seadex-scout has an account. `reason` says which it was. Do not send `Account-Expect` with these calls, because nobody has an account yet.

# Refusals

A request the gate refuses runs nothing:

- `401` `auth_required`: no session and no key. The answer carries `WWW-Authenticate`.
- `401` `auth_session_expired`: the session ended.
- `401` `auth_key_invalid`: the key is unknown, revoked or expired.
- `400` `auth_mixed_credentials`: a session and a key on one request.
- `403` `auth_right_required`: the key does not have the right.
- `403` `person_required`: a key on a route for the owner alone.
- `403` `auth_recent_auth_required`: the owner has not signed in recently enough.
- `403` `auth_setup_refused`: a call of the first setup without the right setup code, or after the setup.
- `403` `auth_https_required`: a credential or a change over plain HTTP.
- `429` `rate_limited`: the key is over its request rate. Wait the `Retry-After` delay.
- `429` `held_limit`: for the live lists only, 16 lines are already open for this session or key, or 64 in all. Close one, then reconnect.
- `503` `accounts_unavailable`: the accounts cannot be read. Retry after `Retry-After`.
- `503` `auth_second_factor_unavailable`: the key file is gone or cannot be used, so no code of an authenticator app can be checked. [Put it back](https://github.com/cplieger/seadex-scout/blob/main/docs/hardening.md#when-the-key-file-is-gone).

Every error answer is JSON in one shape: `code`, `message`, `remediation` and `request_id`, plus `reason`, `fields`, `retry_after_ms` or `detail` where the code has them. In the OpenAPI document, each route's error answers list the codes it can answer, with their status and remediation, under `x-error-codes`.

# Lists

The activity log (`GET /api/activity`) and the releases list (`GET /api/releases`) answer one page at a time, newest first. `limit` sets the page size, 1 to 200, and is 50 when absent. A page answers:

- `items`, the page's rows;
- `offset`, the number of rows before the page's first, and `total`, the number matching the query, both counted in the same read as the page;
- `next_cursor`, absent on the last page, and `prev_cursor`, absent on the first.

To read the next or the previous page, send the same query with `cursor` set to that value. Rows added while you page, and rows that change (a grab whose state moves on), arrive above the first page. The pages you follow never repeat a row. A cursor opens only on the list and the query it was read for, for the person or the key that read it, and stops opening when seadex-scout restarts and after 24 hours. Any other cursor gets `400` `cursor_invalid`: read the list again without one.

The activity log's `kind` takes `pass` or `grab`, one `kind=` per kind, in any order: `kind=pass&kind=grab` keeps runs and grab records. A value outside these, or a parameter the route does not list, gets `400` `bad_query`. The releases list's `status` works the same way, one `status=` per status: `status=not_grabbed&status=unknown` keeps copies with no grab record and copies whose arr's history cannot be read.

# The library

`GET /api/library` answers the copies a query matches, one page at a time, in the same page shape as the lists above. Each row is a copy with its judgement, its grab record, its dismissal while one is in force, and `new`, whether it changed since your last-visit mark. Its `monitored` is `true` when Sonarr or Radarr monitors the title and something of what the copy covers: the movie, its season or an episode of it, one of its own episodes or specials, or for a whole series one of its seasons. It is `false` when the title or all of that is not monitored, and absent when no check has read it, as on a hidden copy. It never changes a verdict or a finding. `upgrade` is the release a finding recommends: its `group`, `tracker`, `url`, `revision`, `kind`, `resolution` and `dual_audio`. Its `bytes` is the size of the whole download, which can be several torrents, and `current_bytes` the size of your files it replaces. A size that is not known is absent, and a copy without a finding has no `upgrade`. The query takes these parameters, each optional; a list-valued one takes one parameter per value, in any order:

- `need`: `any`, or one `need=` per group: `upgrade`, `manual`, `maybe`, `withheld`. Without it: every copy.
- `alt`: `1` or `0`, to count or not to count an upgrade over a copy you hold as an alt. Without it: your display settings.
- `seen`: `new` or `changed` since your last-visit mark, or one `seen=` per change: `resolved`, `verdict`, `cleared`, `added`, `hidden`, `kept`. Without it: no last-visit filter.
- `q`: words, each of which has to stand somewhere in the title, another title or a release group, without case and accents, or an exact AniList id. Words in double quotes are found as they stand. Without it: no text filter.
- `arr`, `verdict`, `action`: one code per parameter. Without it: any.
- `special`: `1` or `0`. Without it: any.
- `monitored`: `1` or `0`; neither lists a copy whose `monitored` is absent. Without it: any.
- `ignored`, `dismissed`: `1` for only the copies of ignored entries, or only the copies with a dismissal in force. Without it: listed, and left out of every `need` group and of `seen=new`.
- `hidden`: `1` for only the copies the matcher hides. Without it: left out.
- `changes`: a `seq` that the save of an override answered, for the copies that save changed and no later write changed again. Without it: no such filter.
- `sort`: `title`, `arr`, `verdict`, `action`, `size`, `change` or `special`, with a `-` prefix for descending. `size` is `bytes` less `current_bytes` of the `upgrade`, and copies where one is not known come last in either direction. Without it: the most actionable first: by verdict then title, or with `need` set, new copies first, then newer revisions, then the larger size change. With `q` set: an equal AniList id first, then titles starting with the text.

`GET /api/library/counts` takes the same query without `sort`, `limit` or `cursor`, and answers `total`, the copies the matcher does not hide, `matched`, the copies the query matches, and `facets`: for each filter group, the count each of its values would match with that group's own filter replaced by the value and every other filter kept. A page's `total` at a facet value's query equals that facet's count in the same read.

`GET /api/library/export` answers every copy the query matches, in its order, as one file download. Its name tells when it was made and when the last full check that compared your library ended, with `-partial` when that check could not read everything. It takes the query with `sort` but no `limit` or `cursor`, and `format`, required: `csv` (codes), `md` (a Markdown table in the on-screen words) or `json`. `with_hidden=1` adds, after them, the copies `hidden=1` lists under the same query, each with its `hidden_reason`.

- `json` is `{"generated_at": "...", "last_check": {"ended": "...", "outcome": "ok"}, "last_whole_check": "...", "copies": [...], "schema_version": 2}`. `last_check` is the last full check that compared your library. Its `outcome` is `ok`, or `degraded` when it could not read everything, with `reasons`, the codes of its row in the activity log, and `missing`, what it could not read: `seadex`, `map`, `anilist`, `library:sonarr` for a whole library, and `title:sonarr:7` for a title by its id there, or with the id `0` when it listed none. All of that stands as it was last read. `last_whole_check` is when the last full check ended that could read everything. `later_check` is there when a later full check ended without comparing anything. Each of them is absent when there was none, or when its row is older than the history you keep. Each copy has the fields `GET /api/library` answers for it, without `id`, `version`, `state_seq`, `grab` and `new`. It adds `special`, `arr_url`, the title's page in Sonarr or Radarr, and `seadex_url`, the entry's page on SeaDex.
- `csv` has one line for each copy, with the same codes. `seadex_best` lists the groups SeaDex recommends and `notes` what is wrong with each of them, both in the same order and separated by `;`. A group whose release has no note reads `none`, and `notes` is empty when no group has one. The columns that begin with `upgrade_` hold the fields of `upgrade`. `reason` says why a copy was not compared or not announced. A cell that a spreadsheet would run as a formula begins with `'`.
- `md` begins with when it was made, when the last full check ended, what that check could not read and, in that case, when the last whole one ended. Then comes the number of copies at each judgement, and a table for each judgement, the one with the most to do first, and explains its words at the end. Beside the group it recommends it says what the upgrade downloads and replaces, such as `(24 GB for 12 GB)`.

```json
{
  "copies": [
    {
      "arr_url": "http://192.0.2.10:8989/series/example-show",
      "seadex_url": "https://seadex.moe/1/",
      "title": "Example Show",
      "shape": "judged",
      "verdict": "have_older_revision",
      "action": "newer_revision",
      "arr": "sonarr",
      "matched_by": "mapping",
      "holds": { "bytes": 1503238553, "episodes": 1, "revision": "v1", "newest_revision": "v2", "groups": ["Group"] },
      "seadex": [
        { "group": "Group", "tracker": "Nyaa", "url": "https://nyaa.si/view/1", "best": true },
        { "group": "Other", "tracker": "Nyaa", "url": "https://nyaa.si/view/2", "notes": ["broken"], "best": true }
      ],
      "scope": { "kind": "episodes", "episodes": [{ "season": 0, "episode": 1 }, { "season": 0, "episode": 2 }], "missing": [{ "season": 0, "episode": 2 }] },
      "al_id": 1,
      "special": true
    }
  ],
  "schema_version": 2
}
```

The example leaves some fields out. What a copy says of the releases SeaDex lists:

- `seadex[].notes`: what is wrong with the release, left out when nothing is. `broken` and `incomplete` are SeaDex's own marks. `url_error` is an address in SeaDex's record that is no page of its tracker, and `unknown_tracker` a tracker this version does not know. `unobtainable` has no usable link, or is on a tracker you do not use. `filtered` has a tag that your filters keep out of the report.
- `hidden_animebytes`: how many of the best releases are left out because AnimeBytes is off in the filters.
- `holds.newest_revision`: the newest revision SeaDex lists of a group that you hold at the older `holds.revision`.
- `scope.missing`: the episodes of the entry without a file.
- `series_anilist_ids`: the AniList entries Sonarr links the series to, on a copy that is not compared because this entry is not among them.

# Saves and tags

Each section of the settings and each override is saved against the copy you read, so a save never overwrites a change made since. The read answers a `tag`: each section (such as `GET /api/settings/sonarr`), each row of `GET /api/overrides/all`, an entry's `override_tag` (`GET /api/entries/{al_id}`), and the preview of an override (`POST /api/overrides/{al_id}/preview`), which a new override's first save sends. Each save answers the new tag. Send the tag back quoted in `If-Match`, such as `If-Match: "VZGW6CP4Q7VC6XCIEQXDJXWTIZ"`, on the save of a section, such as `PUT /api/settings/sonarr`, on `PUT /api/overrides/{al_id}` and on `DELETE /api/overrides/{al_id}`. A tag is opaque text: compare it whole and never build one.

- `428` `if_match_required`: the save sent no `If-Match`.
- `400` `if_match_invalid`: `If-Match` is not one quoted tag.
- `412` `stale_version`: the row changed since the read. Read it again, reapply the change and resend.

A refused save changes nothing. The same save sent again after a lost answer is done once: seadex-scout answers it with what is stored now. A removal sent again answers `404`.

# Hearing that a list changed

Each read answers the header `List-Version`, which names the lists it shows and at which version each is. The OpenAPI document names the lists of each read under `x-changes`. `GET /api/lists/live?kind=library&kind=settings` holds a line open and says at which version these lists are: at once, after each change, and at least every 15 seconds. `GET /api/lists/now?kind=library&kind=settings` says it once. A list at another version than the one you read is read again. The line says that a list changed, never what in it. A list the caller may not read is missing. The line ends with its session or key, and when the caller's rights change.

The lists `library`, `activity` and `start` also move when the owner marks something as seen. Each section of the settings is a list of its own, such as `settings_sonarr`, which takes the right for that section. A save also moves `settings`, `library`, `start`, `feed`, `tags`, `arr_tags` and `health`.

# Writes from a script

A key sends no `Account-Expect` header. The web UI sends one with each write, naming the account its page was read for, so a page left open while another account signs in on that browser is refused `409` `account_mismatch` instead of acting as the new account.

A write may name the API version it was built against in `Wire-Version`. A write naming another version than the server's gets `409` `wire_mismatch` and runs nothing; a write naming none runs.

Verifying an entry (`POST /api/entries/{al_id}/verify`) only reads. It asks the arrs for each of the entry's items and stores nothing. When an item changed or is gone, it queues the entry's re-check, and that pass stores the change. If that re-check or a full check is already waiting or running, nothing new is queued and the answer is still `200`; open the entry again once a running check ends.

# Calls that failed

A failed call to Sonarr or Radarr is a `failure` with its `code` and, where the call itself failed, a `sentence` you can show as it is, such as `Nothing answers at the server's address and port.` It holds no address, no name and no key. Its words can change in any release, so let a program read `code`, `cause` and `status`. `GET /api/status` tells the last failed call to Prowlarr, SeaDex, AniList and animap the same way in `call`, with a `sentence` and, where it is known, the `cause`. Its `work.next_full_check` is when the next full check comes by itself, absent while one is due. After a check that could not read Sonarr, Radarr or SeaDex, one comes sooner once they answer again.

# Testing a connection

`POST /api/settings/sonarr/test`, `/api/settings/radarr/test` and `/api/settings/indexer/test` take what a save of the section takes, and save nothing. A key you leave out is the stored one, also for another address, because whoever may test may save that address too. A test with no address or no key gets `400` `invalid_body`, naming the field.

Each test writes one log line before anything is sent, whatever the log level. It names the section and each address as scheme, host and port, unless that text holds a secret seadex-scout holds. When the line cannot be written, nothing is sent. A second test of the same section within 10 seconds gets `429` `cooldown_active`.

For Sonarr and Radarr, the `outcome` is `connected`, with the `version`, the API generation and the size of the library in `items` (or `list_failure` when the list call failed), or `failed`, with the `failure` and, when the check named one, the `reason` that says what to fix: `key`, `base_path`, `url`, `wrong_app`, `unsupported`, `not_arr_api` or `server`. The detection and the list stop at a deadline 25 seconds after the check starts. The wait for the connection slot, and the attempt to clear the key's records after a pass, stop 27 seconds after it.

For the indexer, `checks` has one entry for each address you sent, with its `outcome` and, when it failed, a `class` (`credentials`, `rate_limited`, `malformed`, `rejected` or `unavailable`), the HTTP `status` and why the call failed in `call`. The test asks Prowlarr what the indexer can do, which asks no tracker.

A passing test of exactly what is saved also clears a key seadex-scout had stopped sending after it was refused, unless the arr's list call still has the key refused. A test of anything else keeps nothing it learned.
