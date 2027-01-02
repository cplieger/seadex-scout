# Configuration

This page lists every seadex-scout setting and environment variable, and shows how to run its checks from an outside scheduler.

## Where settings live

Settings live in seadex-scout's store, the folder `/data/sqlite-live`, in nine sections: Sonarr, Radarr, Indexer, Checks, Filters, Display, Log, General and Backups. Each section is saved on its own. It reads as the defaults below until it is first saved, so a new install serves no feed.

A save is checked before anything is stored. A value that fails a check is refused with an error naming the field and why, and the section keeps what it has. A save made from a page loaded before another save of the same section is refused as stale, so two tabs never overwrite each other's change unseen. seadex-scout keeps the last 1,000 changes, each with who made it, when, and which fields, never a value.

A section that cannot be read never stops the container from starting. The log names it, and the Store component of the web UI does. While seadex-scout runs, the values from before go on counting, and finished checks are no longer deleted while the number of days in Checks cannot be read. After a restart nobody knows those values. While Sonarr, Radarr, Filters, Indexer or the overrides cannot be read then, every check fails and changes nothing, and a save that judges the copies again is refused. While Checks cannot be read, the default schedule applies, and while Indexer cannot be read, the feed is not served either. Save the section again, or restore the store from a backup, to clear it.

How you sign in has settings of its own beside your account: the address of seadex-scout, the second factor, and how long a sign-in lasts ([The settings of the sign-in](api-reference.md#the-settings-of-the-sign-in)).

You can take all settings away as one file and bring them into another installation ([The HTTP API](api-reference.md#the-settings)). The file holds no key: you type those again there.

A save takes effect without a restart:

- A Filters save judges every copy again in the same write, so the library never shows a new filter beside a verdict made under the old one.
- A save of Sonarr or Radarr, or a change to the arr tags, applies from the next check, whoever starts it, which is a full one. It starts by itself within about a minute, or 15 minutes after the last full check began when that is later. A save that turns an arr on or off judges every copy again in the same write, so a turned-off arr's copies go at once; its stored library goes when the next full check that walks an arr finishes.
- A check that is running when Filters, Sonarr, Radarr or an override is saved stores nothing it fetched. It finishes `skipped` with the reason `settings_changed`, and a re-evaluate follows at once, judging the stored library and catalogue under the saved settings without calling an arr or SeaDex. A skipped full check starts again by itself 15 minutes after it began, and a skipped quick check comes again at its next turn. A full check that you cancel is not repeated: the next one is the daily one, and it starts 15 minutes after the cancel at the earliest. A full check that a save asked for, and the first one after a restore, come again 15 minutes after the cancel.
- A Checks save moves the schedule, and the check deadline the alert rules read, at once. A restart keeps both.
- A new Sonarr or Radarr API key applies from the next check.
- A Log save applies from the next log line and holds across restarts.
- An Indexer save, its Prowlarr API key and AnimeBytes passkey included, applies from the next feed request and the next check. A check already running stores what it fetched, and its feed follows the saved settings. A search or title harvest already running finishes on the settings it started with, or stops at its next Prowlarr call when the save moved its URL or key; a refusal of the old key then turns nothing off. That tracker's Prowlarr status starts anew too: from the next check it reads Unknown until a search or title harvest reaches the saved URL. A save that turns a tracker on or off, or sets or clears the passkey, also starts a re-evaluate, so each copy shows what the feed offers now.

An API key saves settings over the HTTP API as you do in the web UI, with the right for it: `connections` for Sonarr, Radarr and Indexer, and `settings` for the others ([The HTTP API](api-reference.md)).

The addresses of SeaDex, animap and AniList, how often they are asked, and the file locations under `/data` are fixed. They are not settings.

## Environment variables

The four secrets, the Sonarr, Radarr and Prowlarr API keys and the AnimeBytes passkey, are write-only fields of their section, sealed in the store with the key file. A read shows each one as set, not set, or to be typed again, because it was sealed with another key file or came with a backup. A key holds only ASCII letters, digits, `.`, `_` and `-`, and at most 4096 of them. A save keeps a secret it leaves out, and changing an address keeps the key and sends it to the new address from then on. The history notes that.

seadex-scout never logs a secret. A setting URL that carries a credential, as a `user:password@` or a query parameter such as `apikey=`, is refused. Enter it in the field of its own.

The environment holds only what seadex-scout needs before anyone can sign in:

| Variable | Description | Default |
| --- | --- | --- |
| `LISTEN_ADDR` | The address of the web UI and the API over HTTPS, as `host:port`. | `:29300` |
| `PLAIN_LISTEN_ADDR` | The address of the feed over plain HTTP. Everything else there leads to HTTPS. | `:29302` |
| `OPS_LISTEN_ADDR` | The address of `/healthz`, `/readyz` and `/metrics`, such as `127.0.0.1:29301`. `seadex-scout health`, the image's healthcheck, asks the same address. | `:29301` |
| `ALLOWED_HOSTS` | Optional. The names seadex-scout answers to beside its IP address and `localhost`, separated by commas, such as `seadex-scout,nas.lan`. It needs the name of the web UI behind a reverse proxy, the container's name when Sonarr, Radarr or Prowlarr calls the feed by it, such as `http://seadex-scout:29302/nyaa`, and the name a scraper or an uptime probe uses. | _(unset)_ |
| `TRUSTED_PROXIES` | Optional. The IP address of your reverse proxy, such as `192.0.2.10`, or several separated by commas. Only what a listed proxy says about its caller counts. For a proxy in the same Docker network, see [Security](hardening.md#behind-a-reverse-proxy). `0.0.0.0/0` and the like are refused. | _(unset)_ |
| `DATA_DIR` | The folder in the container that holds everything seadex-scout keeps, as an absolute path. Mount your folder there. A container with nothing mounted there stops at its start, because everything in it would be gone at the next update. A volume without a name counts as nothing. To try seadex-scout without keeping anything, mount a `tmpfs`. When you move the folder, move everything in it, the key file too, because seadex-scout starts empty in an empty folder. | `/data` |
| `KEY_PATH` | The key file, as an absolute path. It seals the secrets in the settings and in the accounts. The first start writes it at mode 0600 in a 0700 directory and logs its path. Keep a protected copy apart from your backups: losing every copy loses every stored secret ([When the key file is gone](hardening.md#when-the-key-file-is-gone)). A start with this file and without a store counts as a loss: the container is unhealthy until you have brought a backup back or set seadex-scout up anew. | `keys/seadex-scout.key` in `DATA_DIR` |
| `ADMIN_SOCKET` | The socket of the [admin commands](hardening.md#when-you-cannot-sign-in). The socket of `poll` lies beside it. seadex-scout makes the folder. | `admin/admin.sock` in `DATA_DIR` |
| `TZ` | Optional. The clock of the container, such as `Europe/Paris`. It gives the hour of the nightly backup while General, `time_zone` is empty. The log stays in UTC. | `UTC` |

Spaces at either end of a value are cut. A `DATA_DIR` or `KEY_PATH` that is not absolute stops the start with an error naming the variable. An entry of `ALLOWED_HOSTS` or `TRUSTED_PROXIES` that cannot be used is ignored with an error naming the variable and the entry's position, never the entry itself, and the status page shows it under Access until a restart. A change to any variable needs a restart.

Two of the three addresses on one port stop the start with an error naming both variables. So does a port another program holds, as [Monitoring and alerts](monitoring.md#knowing-the-app-is-alive) describes.

With 5,600 titles in Sonarr and Radarr together, a full check needs up to about 280 MiB of memory. If you limit the container's memory, give it at least 512 MiB. seadex-scout reads that limit at its start and cleans up its memory in time. Set `GOMEMLIMIT` to choose the limit for its own memory yourself.

## Every setting

### Sonarr and Radarr

seadex-scout reads one Sonarr and one Radarr. For more instances, run one seadex-scout per instance, each with its own config folder (and so its own store) and its own published ports. Both sections have the same settings:

| Setting | Default | Description |
| --- | --- | --- |
| `enabled` | off | Turns Sonarr or Radarr on. It needs a `url`. With no API key it logs an error and is not walked. |
| `url` | _(empty)_ | Where seadex-scout reaches it, an `http` or `https` address with no query. |
| `public_url` | _(empty)_ | The address your browser uses, for links. Empty reuses `url`. |

Turning one off also clears its problems, so it never shows as failing.

### Checks

| Setting | Default | Description |
| --- | --- | --- |
| `quick_interval_minutes` | `15` | How often to check SeaDex for changes, from 15 minutes to 30 days. |
| `keep_days` | `90` | How many days a finished check stays in the activity log, from 7 days to 3 years. A shorter time deletes the older ones, the first of them a day after the save, so it takes you, signed in a moment ago, and no API key. After a restore nothing is deleted before you have confirmed the settings, and for a day after that ([The HTTP API](api-reference.md#the-settings)). |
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

The feed is served while either Torznab URL is set. A request needs a feed key, made in the Indexer page's key list, which also renames and revokes them. With none, the feed answers with an "API Disabled" error saying no feed key is set. A request with a wrong or revoked key gets `<error code="100" description="Incorrect user credentials"/>`, which Sonarr, Radarr and Prowlarr show as an invalid API key. [The Torznab guide](torznab-indexer.md#when-the-feed-refuses-a-request) lists every refusal and the order the checks run in. A key created or revoked counts from the next request, with no restart. Clearing a Torznab URL also clears that Prowlarr indexer's problems.

### Log

| Setting | Default | Description |
| --- | --- | --- |
| `level` | `info` | How much the log says: `debug`, `info`, `warn` or `error`. Until the store is open at a start, it is `info`. Above `info`, some of the [alerts from the log](monitoring.md#alerts-from-the-log) no longer work. |
| `format` | `json` | The form of each line: `json`, or `text` for a person who reads the log. A save counts from the next line on. Until the store is open at a start, it is `json`. |

It belongs to this installation, so an imported file does not change it.

### General

| Setting | Default | Description |
| --- | --- | --- |
| `time_zone` | _(empty)_ | Your time zone, such as `Europe/Paris`, for the hour of the nightly backup. Empty is the clock of the container, which `TZ` sets. |

### Backups

| Setting | Default | Description |
| --- | --- | --- |
| `hour` | `2` | The hour of the nightly backup, from 0 to 23. |
| `nightly` | `7` | How many nightly backups stay. `0` makes none. |
| `by_hand` | `7` | How many of those stay that you make by hand. |
| `by_key` | `3` | How many of those stay that a script makes with an API key. |

An API key with the right `view` may read these settings. One with `view` and `settings` may change them too, as long as no backup goes for it: it sets the hour, chooses the folder and keeps more. Fewer backups, none, or a kind that you switch on again after `0` take you, signed in a moment ago. After a save with fewer, all backups stay for one more day. The folder of the backups is no setting: seadex-scout remembers it beside the data, so it still knows it when the store is lost. The README's [Backups](../README.md#backups) shows how to mount one. The section belongs to this installation, so neither an imported file nor a restore changes it.

### Sign-in

Your account and its API keys are no settings. [Security](hardening.md#your-account) describes them. How long a sign-in lasts, whether a second factor is asked for, and the address of seadex-scout are [settings of the sign-in](api-reference.md#the-settings-of-the-sign-in). Single sign-on is not part of this version.

## Calls to the arrs, Prowlarr and the other services

A check sends each read of Sonarr, Radarr, SeaDex, AniList and GitHub up to three times, a few seconds apart, when the failure can pass by itself. The read of a download queue is sent once, because it comes again a minute later. A search through Prowlarr is also sent up to three times, within 90 seconds, but not after one that got no answer within 60 seconds, because Sonarr and Radarr stop using an indexer whose searches keep failing. When a service asks for a pause, with a `429` or with a `503` that carries `Retry-After`, seadex-scout sends it nothing until the time it asked for. Five temporary failures within 10 minutes (a refused or reset connection, a timeout, a `502`, `503` or `504`) start a pause of 1 minute, which doubles each time it starts again, up to 15 minutes, and a call the service answers starts the count over. While a service is paused, a call that would go to it fails at once with nothing sent, and the web UI's status shows the pause and when it ends.

An API key that a service refuses with `401` waits: seadex-scout sends it again after 5 minutes, then after 30 minutes, and turns it off at the third refusal in a row. The web UI shows until when it waits. A turned-off key is never sent again, across restarts too, until a test of the connection passes or you save a new key in Settings.

seadex-scout sends a call only under the address you entered. With the `url` of Sonarr set to `http://192.0.2.10:8989/sonarr`, it reaches `/sonarr/api/v3/` and nothing beside it, and a redirect to any other path fails with nothing sent there. An address is refused when saved, with what to change, if its path has a `.` or `..` segment, a backslash or an encoded slash (`%2F`), or if it holds a user name. seadex-scout keeps it as its calls use it, so `http://NAS:80/tv shows/` is shown as `http://nas/tv%20shows`, and an `@` in the path as `%40`. An address stored before this rule that it would refuse leaves the start running, and that connection shows as failing with `destination_refused` until a save corrects it.

## Scheduling

By default, seadex-scout runs its own schedule. `quick_interval_minutes` sets how often it checks SeaDex for changes, 15 minutes by default and at least 15. At each start, and once a day after that, it also runs a full pass that rereads the whole SeaDex list and your library. That daily pass is fixed and is not a setting. [How seadex-scout works](how-it-works.md#checks-and-full-passes) explains the two kinds of pass.

To run each check from an outside scheduler instead, turn on `trigger_only` in Checks. The container keeps running and still runs the daily full pass itself, but repeats none that could not read everything. A `poll` that comes when one is due runs it. The scheduler runs the `poll` subcommand in it for each check. `poll` asks the running container to run the check, waits for it, and exits with `0` when the check succeeded or `1` when it failed. `poll --full` asks for a full pass instead. With no running container, `poll` exits with `1` and logs `poll.socket.unanswered`. With [Ofelia](https://github.com/mcuadros/ofelia), label the service:

```yaml
    labels:
      ofelia.enabled: "true"
      ofelia.job-exec.seadex-poll.schedule: "@every 1h"
      ofelia.job-exec.seadex-poll.command: "/seadex-scout poll"
      ofelia.job-exec.seadex-poll.user: "1000:1000"
```

Any scheduler works. The whole contract is `docker exec --user <PUID>:<PGID> seadex-scout /seadex-scout poll`. The `--user` must match the user the container runs as: the check runs over an owner-only socket in `/data/admin`, and `poll` as another user exits with `1` and says the socket refused it. Ofelia's `job-exec` runs as `root` unless `user` is set.

The folder `/data/admin` holds the sockets of `poll` and of the admin commands. seadex-scout makes it for the user the container runs as. When it cannot put a socket there, everything else goes on and one `warn` line says so: `the app's own commands do not work until its next start`, with the reason in `error_type`. That is so for `unsupported`, a folder that takes no sockets, such as one shared from Windows or macOS by Docker Desktop. Let `ADMIN_SOCKET` name a place inside the container then, such as `/tmp/seadex-scout/admin.sock`. It moves both sockets. In a container with `read_only: true`, that place needs a writable mount, such as `tmpfs: ["/tmp:mode=1777"]`. If others can change `/data`, one warning says so and the commands work, because seadex-scout checks who is at the other end.

`docker exec seadex-scout /seadex-scout help` lists every command, and with the name of one after it, such as `help poll`, it says what that one does. `docker exec seadex-scout /seadex-scout version` prints the version.

In this mode each check still runs in the container, so its log lines go to the container's log as usual, and only `poll`'s own exit line goes to the scheduler. The rules in `alerts/promql.yaml` need no change for an outside scheduler. In `alerts/logql.yaml`, `SeadexScoutScanStalled` needs a [wider window](monitoring.md#alerts-from-the-log) when the checks come less often than once an hour. With `trigger_only` set, the check deadline they read is 27 hours after the last full check, as [Monitoring and alerts](monitoring.md#notes-on-each-alert) explains.

## Upgrading from v2

v3 keeps everything in a new folder, `/data`. Mount one there, and leave the old folder, `/config`, where it is: v3 does not read it, and you need it to go back to v2.

The indexer moved from port `9118` to `29302`, so change the port in the address that Sonarr, Radarr or Prowlarr has for it. Publishing `"9118:29302"` keeps the old address for other machines alone. Inside a Docker network the container's own port counts: change the address there, or set `PLAIN_LISTEN_ADDR` to `:9118`.

v3 starts empty. Enter your addresses, keys and choices once in Settings. A match correction from v2's `overrides.json` can be brought over with [Import](fixing-a-mapping.md#importing-and-exporting-overridesjson), which reads the same form. Once you no longer plan to go back to v2, delete the old folder. Its `config.yaml` and `feed.json` can hold keys.

The first check of v3 raises no alert for what it finds, so the release alerts that stand today end with the change. The web UI lists everything that is open. If Loki has v2's `alerts/logql.yaml`, put v3's file in its place, because the old one reads lines that are gone.

The container of v2 turned unhealthy when Sonarr or Radarr could not be read. That of v3 does not, because its health is about the program itself. It turns unhealthy when seadex-scout cannot save to `/data`, cannot write a backup to the folder you chose, or cannot use its accounts or its key file. If Docker's health was all that told you, load the [alert rules](monitoring.md#alerting), where `SeadexScoutArrUnavailable` and `SeadexScoutFault` tell it.

v3 also writes a key file that v2 did not have. The first start makes it at `/data/keys/seadex-scout.key`, unless [`KEY_PATH`](#environment-variables) moves it ([Security](hardening.md#the-key-file)).
