# Configuration

This page lists every seadex-scout setting and environment variable, and shows how to run its checks from an outside scheduler.

## Where settings live

Settings live in seadex-scout's store, `/config/seadex-scout.db`, in six parts: Connections, Checks, Filters, Display, Indexer and Security. Each part is saved on its own and has its own page under Settings in the web UI. The first start fills Connections from `SONARR_URL` and `RADARR_URL`, and on an upgrade from v2 it also copies the v2 settings, as [Upgrading from v2](#upgrading-from-v2) describes. Otherwise a part reads as the defaults below until it is first saved, so a new install serves no feed.

A save is checked before anything is stored. A value that fails a check is refused with an error naming the field, and the part keeps its stored value. A save made from a page loaded before another save of the same part is refused as stale, so two tabs never overwrite each other's change unseen.

A part whose stored row cannot be read never stops the container from starting. The log names the part and `user.settings`, and Settings, Data names the damaged table. While Connections cannot be read, every full check skips both arrs and keeps their last library and copies. While Checks cannot be read, the default schedule applies, and while Indexer cannot be read, the feed is not served. A check that needs the Filters part, or the overrides, and finds them unreadable after a restart fails as `store-corrupt` and changes nothing. A save that judges the copies again is refused while either is unreadable. Restore the store from a backup to clear it.

A save takes effect without a restart:

- A Filters save judges every copy again in the same write, so the library never shows a new filter beside a verdict made under the old one.
- A Connections save, or a change to the arr tags, applies from the next check. A save that turns an arr on or off judges every copy again in the same write, so a turned-off arr's copies go at once; its stored library goes when the next full check that walks an arr finishes.
- A check that is running when a Filters, Connections or override save commits stores nothing it fetched. It finishes `skipped` with the reason `settings-changed`, and a re-evaluate follows at once, judging the stored library and catalogue under the saved settings without calling an arr or SeaDex. The next scheduled check fetches again.
- A Checks save moves the schedule, and the check deadline the alert rules read, at once. A restart keeps both.
- A new Sonarr or Radarr API key applies from the next check. A new OIDC client secret starts a rebuild of the sign-in provider in the background, and applies once the provider is ready.
- An Indexer save, its Prowlarr API key and AnimeBytes passkey included, applies from the next feed request and the next check. A search or title harvest already running finishes on the settings it started with, or stops at its next Prowlarr call when the save moved its URL or key; a refusal of the old key then turns nothing off.

An API key with the `admin` scope saves settings over the HTTP API as the web UI does, with three exceptions. It cannot change any Security setting, it cannot set or clear a secret, and it cannot change an address seadex-scout sends a secret to: `sonarr.url`, `radarr.url`, `nyaa_torznab_url` and `ab_torznab_url`. Such a save is refused with `403` and `person_required`, with the reason `secret_retarget` and the fields named, or `security_part`, and changes nothing ([The HTTP API](api.md#person-only-changes)). Make those changes signed in to the web UI.

The addresses of SeaDex, animap and AniList, how often they are asked, and the file locations under `/config` are fixed. They are not settings.

## Environment variables

The five secrets, the Sonarr, Radarr and Prowlarr API keys, the AnimeBytes passkey and the OIDC client secret, are write-only fields of their Settings part, sealed in the store with the key file. A read shows each one as set, not set, or unreadable: stored, but its seal does not open, for example because the row was sealed with another key file. A value is 1 to 4096 bytes of valid UTF-8 with no control character and no white space at either end, and an API key or the passkey holds only ASCII letters, digits, `.`, `_` and `-`. A save keeps a secret it leaves out, replaces it with a value, and clears it only when its field is listed in `clear`; an empty value is refused. Changing an address a secret is sent to keeps the secret and seals it for the new address, unless the stored secret is unreadable: then enter it again or clear it first.

Each secret's variable below seeds it at a start while its field was never saved or cleared, read from the variable or from the file that the same name with `_FILE` added points to, such as `SONARR_API_KEY_FILE` for a Docker secret. The `_FILE` form wins when both are set. The start's log names each secret it seeded and the variable it came from. Once the field is written, the variable is not read again: a start that still finds it set logs a warning naming it, and the secret is changed in Settings. seadex-scout never logs a secret. A setting URL that carries a credential, as a `user:password@` or a query parameter such as `apikey=`, is refused with "must not carry a credential; enter it in its own secret field".

| Variable | Description | Default |
| --- | --- | --- |
| `SONARR_URL` | Read for the setting at the first start only: Sonarr's address, which turns Sonarr on in Connections when no v2 `config.yaml` sets a Sonarr URL. After that, Connections holds the address and later starts ignore the variable, so remove it and change the address in Settings → Connections. | _(unset)_ |
| `RADARR_URL` | The same, for Radarr. | _(unset)_ |
| `SONARR_API_KEY` | Seeds Sonarr's API key in Settings, Connections. Sonarr is walked only while it is on in Connections, has a URL, and its key is set. | _(unset)_ |
| `RADARR_API_KEY` | Seeds Radarr's API key the same way. | _(unset)_ |
| `SEADEX_SCOUT_FEED_KEY` | Optional. A feed key the Torznab feed accepts beside the ones made in Settings, Indexer, for a deployment set up from files. It is held in memory and never stored. | _(unset)_ |
| `SEADEX_SCOUT_PROWLARR_KEY` | Seeds Prowlarr's API key in Settings, Indexer, sent in a request header to the Torznab URLs. Not set is valid when Prowlarr's authentication is off for local addresses. | _(unset)_ |
| `SEADEX_SCOUT_AB_PASSKEY` | Seeds the AnimeBytes passkey in Settings, Indexer, for the AnimeBytes RSS download links. Not set turns AnimeBytes RSS off. Nyaa needs none. | _(unset)_ |
| `SEADEX_SCOUT_ALLOWED_HOSTS` | Optional. Extra host names the web UI, the indexer, `/healthz`, `/readyz` and `/metrics` answer on, separated by commas, such as `nas.lan`. An IP address, `localhost` and the host of the Security part's `public_url` need no entry. A Sonarr, Radarr or Prowlarr that calls the indexer by container name, such as `http://seadex-scout:9118/nyaa`, or by a host name such as `nyaa.example.com`, needs that name here, and so does a scraper or uptime probe that calls the container by name, such as `seadex-scout:8119`. | _(unset)_ |
| `OPS_LISTEN_ADDR` | The address of `/healthz`, `/readyz` and `/metrics`, as `host:port`, such as `127.0.0.1:9200`. `seadex-scout health`, the image's healthcheck, probes the same address. Spaces at either end are cut, and a blank value uses the default. | `:8119` |
| `SEADEX_SCOUT_TRUSTED_PROXIES` | Optional. The reverse proxies, as IP addresses separated by commas, whose `X-Forwarded-For` header names the client. Each entry is one address; a range, such as a container network's subnet, is ignored with an error. A listed proxy is the only peer whose `X-Forwarded-Proto: https` counts. Behind an HTTPS proxy that is not listed, every request reads as plain HTTP, so setup, sign-in, Settings and the API are refused. | _(unset)_ |
| `SEADEX_SCOUT_KEY_PATH` | The key file, as an absolute path. It seals the accounts' failure key and derives the device key, so a store file opens nothing without it. The first start writes it at mode 0600 in a 0700 directory and logs its path. A backup of `/config` carries the key with the values it seals, as an export carries them decrypted, so encrypt it with the same tools. An older copy of the store file needs the key that sealed it, so keep a protected copy of the key, apart from that store copy, after the first start and after every rotation. Losing every copy loses every stored secret; an export carries them decrypted and needs no key file. A path that is not absolute stops the start with an error naming the variable. Spaces at either end are cut. | `/config/keys/seadex-scout.key` |
| `LOG_LEVEL` | `debug`, `info`, `warn` or `error`, the level at start. A level set in the web UI applies from the next log line and lasts until a restart. No alert rule reads the log. | `info` |
| `LOG_FORMAT` | `json` or `text`. | `json` |

An unrecognized `LOG_LEVEL` or `LOG_FORMAT` logs a warning naming the variable and uses the default. A secret file that cannot be read logs an error naming the variable, and seeds nothing. An entry of `SEADEX_SCOUT_ALLOWED_HOSTS` that is not a host name is ignored with an error naming the variable and the entry's position, never the entry itself, and the Credentials health component is Degraded with `host_setting_refused` until a restart. An entry of `SEADEX_SCOUT_TRUSTED_PROXIES` that is not one IP address, a range included, is ignored with an error too. None of these stops the start. A change to any variable needs a restart.

The web UI and the Torznab feed share the fixed port `9118`. It is not a setting. `/healthz`, `/readyz` and `/metrics` answer only on the ops port, `OPS_LISTEN_ADDR`. An `OPS_LISTEN_ADDR` on port `9118`, such as `:9118` or `0.0.0.0:9118`, stops the start with an error naming both settings. No other variable's value stops it, but a port another program holds does, as [Monitoring and alerts](monitoring.md#knowing-the-app-is-alive) describes.

## Every setting

### Connections

seadex-scout reads one Sonarr and one Radarr. For more instances, run one seadex-scout per instance, each with its own config folder (and so its own store) and, with the indexer on, its own published port.

| Setting | Default | Description |
| --- | --- | --- |
| `sonarr.enabled` | off | Turns Sonarr on. It is walked only with a `url` and `SONARR_API_KEY` set. An enabled Sonarr with no key logs an error naming the variable and is left off. |
| `sonarr.url` | _(empty)_ | Where seadex-scout reaches Sonarr, an `http` or `https` address with no query. |
| `sonarr.public_url` | _(empty)_ | The Sonarr address your browser uses, for links. Empty reuses `sonarr.url`. |
| `radarr.*` | off, empty | The same three settings for Radarr. |

Turning an arr off also clears its problems, so a disabled arr never shows as failing.

### Checks

| Setting | Default | Description |
| --- | --- | --- |
| `quick_interval_minutes` | `15` | How often to check SeaDex for changes, from 15 minutes to 30 days. |
| `trigger_only` | off | On hands the quick checks to an outside scheduler, as [Scheduling](#scheduling) shows. |

The daily full check is fixed and is not a setting.

### Filters

| Setting | Default | Description |
| --- | --- | --- |
| `animebytes` | off | Turn on when you have an AnimeBytes account, to hear about releases only AnimeBytes has, with their links. A release you already hold counts either way. |
| `exclude_remux` | off | Leave out releases classified as remux. |
| `require_dual_audio` | off | Leave out releases that are not dual audio. |
| `exclude_specials` | off | Leave out the Sonarr copy of entries that land only in a series' season 0, such as specials and films TVDB lists there. Their Radarr copy stays. |
| `exclude_tags` | none | SeaDex tags to drop, each with the places to drop it from, out of `findings`, `report` and `feed`. At most 32 tags of up to 64 bytes. |
| `ignore` | none | AniList IDs of shows to stop warning about, at most 512. They still appear in the library and the indexer. |
| `arr_tags_include` | none | Check only items with one of these Sonarr or Radarr tags. None checks everything. |
| `arr_tags_exclude` | none | Never check items with one of these tags. An exclude wins over an include. |

With no `exclude_tags`, nothing is filtered. A release SeaDex tagged `Broken` is then still a finding, still counts as a best, and is still served by the indexer. To drop a tag, give it with the places to drop it from, such as `Broken` from findings, the report and the feed, and `Incomplete` from the feed only. Tag matching is exact and ignores case. An unknown place, or a tag with no places, is refused.

### Display

| Setting | Default | Description |
| --- | --- | --- |
| `columns` | the default set | The Library columns to show, out of `title`, `arr`, `scope`, `verdict`, `action`, `group`, `size`, `monitored` and `since`. |
| `include_alt_upgrades` | off | Also list upgrades for copies that hold a SeaDex alt. |
| `shortcuts_off` | off | Turns the keyboard shortcuts off. |

### Indexer

| Setting | Default | Description |
| --- | --- | --- |
| `nyaa_torznab_url` | _(empty)_ | Prowlarr's Nyaa Torznab URL, such as `http://192.0.2.10:9696/1/api`. Empty turns Nyaa off. |
| `ab_torznab_url` | _(empty)_ | Prowlarr's AnimeBytes Torznab URL. Empty turns AnimeBytes off. |
| `expected_callers` | none | For each arr, the route it reads the feed by (`direct` or `prowlarr`) and the feed key it sends, so a missed read can be noticed. |

The feed is served while either Torznab URL is set. A request needs a feed key: one made in the Indexer page's key list, which also renames and revokes them, or `SEADEX_SCOUT_FEED_KEY`. With neither, the feed answers with an "API Disabled" error saying no feed key is set. A request with a wrong or revoked key gets `<error code="100" description="Incorrect user credentials"/>`, which Sonarr, Radarr and Prowlarr show as an invalid API key. [The Torznab guide](torznab-indexer.md#when-the-feed-refuses-a-request) lists every refusal and the order the checks run in. A key created or revoked counts from the next request, with no restart. Clearing a Torznab URL also clears that Prowlarr indexer's problems.

### Security

| Setting | Default | Description |
| --- | --- | --- |
| `public_url` | _(empty)_ | The address you open seadex-scout at, for sign-in and links. The web UI answers on its host from the next request after a save. A host starting with `nyaa.` or `ab.` is refused, because those names belong to the Torznab feed. |
| `oidc` | off | Single sign-on: `enabled`, the provider's `issuer` and `client_id`, and the button's `label`, at most 64 characters. All three are required while it is on. `multi_factor_claim` (`amr`, `acr` or empty) and `multi_factor_values` name the ID token's evidence of a multi-factor sign-in, which single sign-on needs while Require a second factor is on: Authelia and authentik send `amr` with `mfa`; Keycloak sends in `acr` the level its flow reached, so map the level whose flow asks for a code or a security key to a name and list that name. |
| `session_idle_minutes` | `60` (1 hour) | Sign out after this much inactivity, from 5 minutes to 30 days. Over 1 hour only while `require_second_factor` is on: turning it off lowers a longer limit to 1 hour ([Sessions](hardening.md#sessions)). |
| `session_absolute_minutes` | `1440` (24 hours) | Sign out this long after sign-in, from the idle timeout to 30 days. |
| `require_second_factor` | on | Every password sign-in also asks for an authenticator code, a passkey or the recovery code. Turn it off only while seadex-scout is reachable from your own network alone ([The second factor](hardening.md#the-second-factor)). |

Password sign-in is always on, whatever else is set here. The owner account has no settings of its own here. From inside the container, `seadex-scout admin` prints a one-time password for the owner (`temporary-password`) and issues a setup token (`setup-token`). Settings, sign-in and API keys work only at an HTTPS address ([HTTPS only](hardening.md#https-only)). [Security](hardening.md#commands-from-inside-the-container) describes each command.

## Calls to the arrs, Prowlarr and the other services

seadex-scout sends each call to Sonarr, Radarr, Prowlarr, SeaDex, AniList and GitHub once, and never repeats a failed one by itself. The next check, or the next minute's read of an arr's download queue, tries again. When a service asks for a pause, with a `429` or with a `503` that carries `Retry-After`, seadex-scout sends it nothing until the time it asked for. Five temporary failures within 10 minutes (a refused or reset connection, a timeout, a `502`, `503` or `504`) start a pause of 1 minute, which doubles each time it starts again, up to 15 minutes, and a call the service answers starts the count over. While a service is paused, a call that would go to it fails at once with nothing sent, and the web UI's status shows the pause and when it ends.

An API key a service refuses with `401` is turned off at once when Sonarr or Radarr itself sent the refusal, and after three refusals in a row otherwise, with 5 and then 30 minutes between them; [Monitoring and alerts](monitoring.md#notes-on-each-alert) explains how to tell the two apart. A turned-off key is never sent again, across restarts too, until Test connection passes or you save a new key in Settings, Connections or Indexer.

seadex-scout sends a call only under the address you entered. With `sonarr.url` set to `http://192.0.2.10:8989/sonarr`, it reaches `/sonarr/api/v3/` and nothing beside it, and a redirect to any other path fails with nothing sent there. A `sonarr.url`, `radarr.url` or Torznab URL with a `.` or `..` path segment, written out or encoded as `%2e`, is refused when saved, with "must not contain a "." or ".." path segment". An address stored before this rule that it would refuse leaves the start running, and that connection shows as failing with `destination_refused` until a save corrects it.

## Scheduling

By default, seadex-scout runs its own schedule. `quick_interval_minutes` sets how often it checks SeaDex for changes, 15 minutes by default and at least 15. Once a day it also runs a full pass that rereads the whole SeaDex list and your library. That daily pass is fixed and is not a setting. [How seadex-scout works](how-it-works.md#checks-and-full-passes) explains the two kinds of pass.

To run each check from an outside scheduler instead, turn on `trigger_only` in Checks. The container keeps running and still runs the daily full pass itself, and the scheduler runs the `poll` subcommand in it for each check. `poll` asks the running container to run the check, waits for it, and exits with `0` when the check succeeded or `1` when it failed. `poll --full` asks for a full pass instead. With no running container, `poll` exits with `1` and logs that no seadex-scout daemon is listening. With [Ofelia](https://github.com/mcuadros/ofelia), label the service:

```yaml
    labels:
      ofelia.enabled: "true"
      ofelia.job-exec.seadex-poll.schedule: "@every 1h"
      ofelia.job-exec.seadex-poll.command: "/seadex-scout poll"
      ofelia.job-exec.seadex-poll.user: "1000:1000"
```

Any scheduler works. The whole contract is `docker exec --user <PUID>:<PGID> seadex-scout /seadex-scout poll`. The `--user` must match the user the container runs as: the check runs over an owner-only socket in `/config/run`, and `poll` as another user exits with `1` and says the socket refused it. Ofelia's `job-exec` runs as `root` unless `user` is set.

seadex-scout creates `/config/run`, which holds the sockets and the setup token, at mode 0700. When it already exists, it must be owned by the user the container runs as and open to that user alone. A `/config/run` that grants group or other access, or that another user owns, never stops the start: the container runs without the trigger and admin sockets, so `poll` and `seadex-scout admin` cannot reach it, the setup token file is not written, and an `error` line names each socket and gives the reason in `error_kind`: `filesafe.ErrModeTooOpen` for a folder open to group or other users, `filesafe.ErrNotOwned` for one another user owns. Run `chmod 700` on the directory, or `chown` it to the container's user, then restart.

In this mode each check still runs in the container, so its log lines go to the container's log as usual, and only `poll`'s own exit line goes to the scheduler. The alert rules need no change for an outside scheduler. With `trigger_only` set, the check deadline they read is 27 hours after the last full check, as [Monitoring and alerts](monitoring.md#notes-on-each-alert) explains.

## Upgrading from v2

v2 kept its settings in `/config/config.yaml` and its match corrections in `/config/overrides.json`. At the first start of v3 on a new store, before the first check, seadex-scout copies them into its settings once. A headless install therefore keeps checking and serving the indexer as before, without anyone opening the web UI. v3 reads nothing else v2 left: the first full check rebuilds the library and the findings, and the indexer's RSS list starts empty and grows from releases SeaDex adds afterwards.

v3 also writes a key file that v2 did not have. The first start makes it at `/config/keys/seadex-scout.key`, unless [`SEADEX_SCOUT_KEY_PATH`](#environment-variables) moves it, so the upgrade needs no new volume ([Security](hardening.md#the-key-file)).

The copy runs once per store. A start that finds settings, or a store that already ran it, never runs it again, so editing `config.yaml` afterwards changes nothing. A store made by `seadex-scout store reset`, or put back from a backup, never runs it either.

What it copies:

- `sonarr` and `radarr` into Connections, with `${SONARR_URL}`-style references expanded as v2 did. For an arr whose URL `config.yaml` does not set, or with no `config.yaml` at all, `SONARR_URL` and `RADARR_URL` give the address. An arr with an address is turned on, unless its section says `enabled: false`.
- `poll_interval` into Checks: `off`, `disabled` or `0` turn on `trigger_only`, and a duration of whole minutes, such as `30m` or `1h`, from 15 minutes to 30 days becomes `quick_interval_minutes`.
- `filters` into Filters, and the indexer's Torznab URLs into Indexer.
- Each record of `overrides.json` as an override.

Each value is checked as a save from the web UI is. A value v3 refuses is left at its default, and the start goes on. One example is a `poll_interval` under 15 minutes, which v2 raised to its minimum. An override record v3 refuses is skipped, and the other records are kept.

API keys are never copied from `config.yaml`. The first start seeds each key into Settings from its fixed environment variable, and from then on Settings holds it. A key written as `${SONARR_API_KEY}` needs nothing more. A key written out in `config.yaml`, or through another variable, has to be set in its fixed variable, such as `RADARR_API_KEY`, before the first start, or entered in Settings, Connections afterwards. The `feed_api_key` your Sonarr and Radarr already send keeps working. When it equals `SEADEX_SCOUT_FEED_KEY`, that variable carries it and nothing is stored. Otherwise it is kept as a hash, never as text, and listed in Settings, Indexer as `from config.yaml`, where it can be revoked.

The copy writes every settings part, each at its default where v2 set nothing. The start logs one `v2 seed applied` line, which names no secret value. It is a `WARN` line when v3 refused a value or a key has to be set in its fixed variable, and an `INFO` line otherwise:

| Attribute | Meaning |
| --- | --- |
| `files` | Each v2 file read, as `<name>:read` or `<name>:unreadable`. |
| `parts` | The settings parts written. |
| `overrides` | The AniList ids of the overrides written. |
| `refused` | Each value v3 refused and left at its default, by part and field with the reason's code, such as `checks.quick_interval_minutes:out_of_range`. |
| `feed_key` | `env` when `feed_api_key` is `SEADEX_SCOUT_FEED_KEY`'s value, `stored` when it was kept as a hash, empty when `config.yaml` sets none. |
| `env_urls` | The URL variables that gave an address. |
| `secrets_to_set` | The fixed variables to set for keys `config.yaml` did not reference by those names. |

A v2 file that does not parse never stops the start. The log says `v2 file unreadable; nothing from it is seeded` and names the file, and `SONARR_URL` and `RADARR_URL` still fill Connections. If the store cannot be written, the log says `v2 seed failed; the start continues and the next start seeds again`.

seadex-scout never changes, renames or deletes a v2 file, so a v2 image started on the same `/config` finds them as it left them. Delete `state.json`, `feed.json`, `config.yaml`, `overrides.json`, `cycle.lock`, `cycle.queued` and `reports/` once you no longer plan to go back to v2. Remove `SONARR_URL` and `RADARR_URL` after the first start: from then on the app reads the addresses only from Settings → Connections, where you change them.

This copy is temporary. A release one to two months after v3.0.0 removes it, and from then on a v2 install starts with empty settings.
