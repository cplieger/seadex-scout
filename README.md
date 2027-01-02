# seadex-scout

[![Image Size](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/cplieger/seadex-scout/badges/size.json)](https://github.com/cplieger/seadex-scout/pkgs/container/seadex-scout) [![Platforms](https://img.shields.io/badge/platforms-amd64%20%7C%20arm64-blue)](https://github.com/cplieger/seadex-scout/pkgs/container/seadex-scout) [![base: Distroless](https://img.shields.io/badge/base-Distroless_nonroot-4285F4?logo=google)](https://github.com/cplieger/seadex-scout/blob/main/Dockerfile) [![Mutation](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/cplieger/seadex-scout/badges/mutation.json)](https://github.com/cplieger/seadex-scout/issues?q=label%3Agremlins-tracker) [![SBOM](https://img.shields.io/badge/SBOM-SPDX-1D4ED8)](https://github.com/cplieger/seadex-scout/releases)

This README may describe changes that are not released yet. For the newest stable release, follow the [README on the `main` branch](https://github.com/cplieger/seadex-scout/blob/main/README.md).

<!-- hub-overview BEGIN -->
seadex-scout keeps your Sonarr and Radarr anime library in sync with the best releases on [SeaDex](https://seadex.moe), the community list of the best release for each show. It shows where a better release exists and leaves downloads to Sonarr and Radarr.

## What it does

seadex-scout helps you keep your anime library on SeaDex's recommended releases:

- Tells you when SeaDex lists a better release than yours, or a newer v2 or REPACK of it.
- Shows those upgrades, and how much of your library matches SeaDex, in its web UI.
- Can offer SeaDex's picks to Sonarr and Radarr as an indexer, so they download them under your quality rules.

You can leave out remuxes, require dual audio, skip specials and add AnimeBytes releases.

## Who it is for

seadex-scout is built for people who keep an anime library in Sonarr or Radarr and want it on the releases SeaDex recommends. It compares the files you already have, one season, film or special at a time. Without it, you would open each show on SeaDex and compare its release groups with your files by hand.

You need a Sonarr instance, a Radarr instance or both, with anime in them. Sonarr 4 and Sonarr 5 both work. Behind a reverse proxy, the proxy must pass the `X-Application-Version` header, and Sonarr 5 must be reachable on `/api/v5`. A Sonarr 5 series set to another episode order than TheTVDB's aired one, such as a DVD or book order, is compared on that order's episodes by their TVDB episode IDs. Its alerts need a metric store such as Prometheus, and an Alertmanager. The [monitoring guide](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#the-starting-stack) sets them up. The optional indexer needs a Prowlarr instance with its Nyaa or AnimeBytes indexer.

seadex-scout is free software under the GPL-3.0-or-later license.
<!-- hub-overview END -->

## Quick start

The image is on GitHub Container Registry and on Docker Hub as `cplieger/seadex-scout`, for `amd64` and `arm64`. This is the [`compose.yaml`](compose.yaml) in this repository.

```yaml
services:
  seadex-scout:
    image: ghcr.io/cplieger/seadex-scout:dev
    container_name: seadex-scout
    restart: unless-stopped  # a failed store write restarts seadex-scout; a capped policy such as on-failure:3 leaves it down after its last retry
    # Create ./data and run "sudo chown 1000:1000 data" before the first start,
    # or the container restarts in a loop. If you set PUID and PGID in .env, use those numbers.
    user: "${PUID:-1000}:${PGID:-1000}"
    environment:
      - "ALLOWED_HOSTS=seadex-scout"  # the names it answers to beside its IP address, separated by commas. Add yours, such as nas.lan
      - TRUSTED_PROXIES  # optional, from .env, the IP address of your reverse proxy
    ports:
      - "29300:29300"  # the web UI, over HTTPS
      - "29302:29302"  # the indexer for Sonarr and Radarr, over plain HTTP
      # /healthz, /readyz and /metrics, for your monitoring. Keep this port off the internet:
      # bind it to a LAN address, such as "192.0.2.10:29301:29301".
      - "127.0.0.1:29301:29301"
    volumes:
      - "./data:/data"  # settings, accounts, their backups, the certificate and the key file
```

1. In the folder that holds `compose.yaml`, create the data folder: `mkdir data && sudo chown 1000:1000 data`. If your `.env` sets `PUID` and `PGID`, use those numbers instead of `1000`. The first start writes the key file `data/keys/seadex-scout.key`, which seals the secrets, so a backup of `data` carries the key with them: encrypt it ([Security](docs/hardening.md#the-key-file)).
2. Run `docker compose up -d`. Then open `https://<server>:29300` from a device in your home network, with the IP address of your server, such as `https://192.0.2.10:29300`. Your browser warns you, because seadex-scout made its certificate itself. To be sure it is the right one, run `docker exec seadex-scout /seadex-scout admin fingerprint` and compare the line `certificate` with the SHA-256 fingerprint the browser shows. Then accept the warning. You do this once.
3. Set up your account: a mail address as your user name, such as `anna@example.com`, a password, and an authenticator app as the second factor. seadex-scout sends no mail today. If the page asks for a setup code, run `docker exec seadex-scout /seadex-scout admin setup-token` on the server and enter the code it prints. It asks everybody who does not come straight from your home network by the IP address ([The first account](docs/hardening.md#the-first-account)).
4. In Settings, turn on Sonarr and enter its address and API key, then save. The address is the one you open Sonarr at from another device on your network, such as `http://192.0.2.10:8989`, not `localhost`. The API key is on Sonarr's Settings, General page. Add Radarr the same way.
5. To get a message for each new upgrade, publish port `29301` to your monitoring network as the comment in `compose.yaml` shows, scrape `http://<host>:29301/metrics`, load [`alerts/promql.yaml`](alerts/promql.yaml) into your metric store, and add the [release route](docs/monitoring.md#the-release-route) to your Alertmanager. With Loki and no metric store, load [`alerts/logql.yaml`](alerts/logql.yaml) in its place and leave out the port. This step is optional.

The findings appear in the web UI once the next check finishes. If **Test** in Settings fails, the address or the key is wrong, or Sonarr is down.

On Unraid, open the **Apps** tab, search for seadex-scout and click **Install**. Then start it and continue with step 2.

The web UI supports the current and the previous release of Chrome, Edge and the other Chromium browsers, Firefox and Safari, on desktop and mobile. Every browser on iOS runs Safari's engine, so on an iPhone or iPad the Safari release is what counts.

## Reading the results

The web UI's Overview counts the upgrades and the findings to check by hand, and shows how much of your library is at SeaDex's best or alt. The Library lists every upgrade with links to the release and to the show in Sonarr or Radarr. Each row shows the download size and the size change when they are known.

With the rules and the route from step 5, your Alertmanager sends each new upgrade once, to Discord, email or any receiver it supports, with a link to the release. To stop the messages for one show, add its `al_id` to the ignore list in Settings, Filters.

## Adding the indexer

The indexer is off until you set it up. It offers SeaDex's picks to Sonarr and Radarr as a Torznab indexer, marked so a Custom Format can score them. It finds releases by searching through the Nyaa and AnimeBytes indexers you already have in Prowlarr.

You set the Prowlarr Torznab URLs in Settings, Indexer, create a feed key there, and add the feed, on port `29302`, to Sonarr and Radarr as a Torznab indexer. Give it category `5070` in Sonarr and `2000` in Radarr, because the indexer tells the two apart by them. Then you create two Custom Formats, one for SeaDex's best picks and one for its alternatives. Score them in the quality profile your anime uses, tick **Upgrades Allowed** there and set **Upgrade Until Custom Format Score**, as the [setup guide](docs/torznab-indexer.md#5-score-them-on-your-anime-quality-profile) shows. Without both, neither app replaces a file for its score. In that indexer's settings in Sonarr, tick **Anime Standard Format Search**. Without it, Sonarr asks only for single episodes, which the indexer answers only for specials, and you get nothing else.

An entry with a TMDB movie ID reaches Radarr under its own title, and one with a TVDB ID reaches Sonarr. A film or special that TVDB files under a series, or on episodes of one of its seasons, reaches Sonarr under that series' title and episodes, such as `Code Geass S00E04` or `Initial D S03E01`. A film the map cannot name that way is offered to Radarr only, so Sonarr never has to guess which episode it is. It reaches Sonarr once animap places its episodes on TVDB.

Right after setup, the indexer's RSS list is empty. It lists only picks SeaDex adds from then on. Sonarr and Radarr find the older ones when they search. [Torznab feed setup](docs/torznab-indexer.md) has every click.

## Configuration reference

Settings live in seadex-scout's store, the folder `/data/sqlite-live`, and each section is saved on its own. A save takes effect without a restart. A section reads as its defaults until it is first saved, so a new install checks nothing and serves no feed. The Sonarr, Radarr and Prowlarr API keys and the AnimeBytes passkey are write-only fields: nobody reads them back. The environment holds only what seadex-scout needs before you can sign in.

| Variable | Description | Default |
| --- | --- | --- |
| `ALLOWED_HOSTS` | Optional. The names seadex-scout answers to beside its IP address and `localhost`, separated by commas, such as `seadex-scout,nas.lan`. It needs the name of the web UI behind a reverse proxy, the container's name when Sonarr, Radarr or Prowlarr calls the feed by it, such as `http://seadex-scout:29302/nyaa`, and the name a scraper or an uptime probe uses. | _(unset)_ |
| `TRUSTED_PROXIES` | Optional. The IP address of your reverse proxy, such as `192.0.2.10`, or several separated by commas. Only what a listed proxy says about its caller counts. For a proxy in the same Docker network, see [Security](docs/hardening.md#behind-a-reverse-proxy). `0.0.0.0/0` and the like are refused. | _(unset)_ |
| `LISTEN_ADDR` | The address of the web UI and the API over HTTPS, as `host:port`. | `:29300` |
| `PLAIN_LISTEN_ADDR` | The address of the feed over plain HTTP. Everything else there leads to HTTPS. | `:29302` |
| `OPS_LISTEN_ADDR` | The address of `/healthz`, `/readyz` and `/metrics`, such as `127.0.0.1:29301`. `seadex-scout health`, the image's healthcheck, asks the same address. | `:29301` |
| `DATA_DIR` | The folder in the container that holds everything seadex-scout keeps, as an absolute path. Mount your folder there. A container with nothing mounted there stops at its start, because everything in it would be gone at the next update. A volume without a name counts as nothing. To try seadex-scout without keeping anything, mount a `tmpfs`. | `/data` |
| `TZ` | Optional. The clock of the container, such as `Europe/Paris`. It gives the hour of the nightly backup while General, `time_zone` is empty. The log stays in UTC. | `UTC` |

The settings most people change:

| Setting | Default | Description |
| --- | --- | --- |
| Sonarr and Radarr, `enabled` | off | Each has its `url`, and `public_url`, the address your browser uses for links. |
| Checks, `quick_interval_minutes` | `15` | How often to check SeaDex for changes, at least 15 minutes. `trigger_only` hands scheduling to an outside tool. |
| Checks, `keep_days` | `90` | How many days a finished check stays in the activity log. |
| Filters, `animebytes` | off | Turn on when you have an AnimeBytes account, to hear about releases only AnimeBytes has, with their links. A release you already hold counts either way. |
| Filters, `exclude_remux` | off | Leave out releases classified as remux. |
| Filters, `require_dual_audio` | off | Leave out releases that are not dual audio. |
| Filters, `exclude_specials` | off | Leave out the Sonarr copy of entries that land only in a series' season 0, such as specials and films TVDB lists there. Their Radarr copy stays. |
| Filters, `ignore` | none | AniList IDs of shows to stop warning about. They still appear in the library and the indexer. |
| Filters, `arr_tags_include` and `arr_tags_exclude` | none | Check only items with one of the include tags, and never items with an exclude tag. An exclude wins. |
| Log, `level` | `info` | How much the log says: `debug`, `info`, `warn` or `error`. |
| Log, `format` | `json` | The form of each line of the log: `json` or `text`. |
| General, `time_zone` | _(empty)_ | Your time zone, such as `Europe/Paris`, for the hour of the nightly backup. Empty is the clock of the container. |
| Backups, `hour` | `2` | The hour of the nightly backup. `nightly`, `by_hand` and `by_key` say how many of each kind stay. |

[Configuration](docs/configuration.md) lists every setting, including the indexer's, and shows how to run checks from an outside scheduler.

| Mount | Description |
| --- | --- |
| `/data` | The folder `sqlite-live` with two files, `seadex-scout.db` for the settings, the overrides and the feed, and `accounts.db` for your account. Their backups in `backups`, the certificate in `tls`, its public half in `tls-public`, the key file `keys/seadex-scout.key`, which `KEY_PATH` moves, and `admin` with the sockets of `poll` and of the admin commands. It has to lie on a disk of the server, not on a network share: SQLite needs file locks that a share does not keep. |
| `/backups/<name>` | Optional. A folder of your own for the [backups](#backups), which may be a network share. |

| Port | Description |
| --- | --- |
| `29300` | Web UI and API, over HTTPS. The feed answers here too. |
| `29302` | The feed over plain HTTP, for Sonarr and Radarr in your home network. Everything else leads to `29300`. |
| `29301` | `/healthz`, `/readyz` and `/metrics`, which need no sign-in. Publish it only to your monitoring network. `OPS_LISTEN_ADDR` moves it. |

## Upgrading from v2

v3 keeps everything in a new folder, `/data`, so mount one there, as the quick start shows. The old folder, `/config`, stays where it is. v3 does not read it, and you can keep it to go back to v2.

v3 starts empty, so enter your addresses, keys and choices once in Settings, as on a new install. The feed key your Sonarr and Radarr send has to be made again in Settings, Indexer.

v3 has ports of its own, so the indexer moved from port `9118` to `29302`. Change the port in the address that Sonarr, Radarr or Prowlarr has for seadex-scout. To keep that address for other machines, publish the new port under the old number with `"9118:29302"` in `ports`. Inside a Docker network the container's own port counts, so a Sonarr that asks `http://seadex-scout:9118` needs the new port in its address, or you set `PLAIN_LISTEN_ADDR` to `:9118`. The web UI is new. It is on port `29300`, over HTTPS.

`/healthz` and `/metrics` are new too, on port `29301`. Publish it to your monitoring network only, as the comment in the quick start's `compose.yaml` shows. v2 wrote its health into the file `/tmp/.healthy`, which v3 does not have, so let a probe of your own ask `/healthz`. The Docker healthcheck follows by itself. On Unraid, an existing install keeps the ports and the path it saved. Add a path for the container path `/data` and port mappings for the container ports `29300` and `29301`, and set the container port of the indexer to `29302`, all by hand.

The indexer now answers only to the names in `ALLOWED_HOSTS`. A Torznab URL by IP address keeps working from another machine. For a Sonarr on the same server it does not: [the Torznab guide](docs/torznab-indexer.md#when-sonarr-runs-on-the-same-server) shows which address to use there. One that names the container, such as `http://seadex-scout:29302/nyaa`, or a host name such as `nyaa.example.com`, needs that name in `ALLOWED_HOSTS`, then a restart. Until then the indexer answers it with an error that names both remedies, which Sonarr, Radarr and Prowlarr show as the indexer's error. A name per tracker, such as `nyaa.example.com`, now leads to the feed only through your reverse proxy or over HTTPS. On port `29302` take the path, such as `http://192.0.2.10:29302/nyaa`.

## Security

seadex-scout serves its web UI and API over HTTPS alone, on port `29300`, with a certificate it makes itself. It has one account, yours, and you sign in with a password and a second factor. A script gets an API key with the rights you tick. A program uses an API key with rights of its own ([Security](docs/hardening.md)).

The indexer, under `/nyaa` and `/ab`, serves only requests that carry a feed key made in Settings, Indexer. Sonarr, Radarr and Prowlarr show a missing or wrong key as an invalid API key, and a feed with no feed key or no Prowlarr Torznab URL as "API Disabled". [The Torznab guide](docs/torznab-indexer.md#when-the-feed-refuses-a-request) lists every refusal. An API key never reads the indexer, and a feed key opens nothing else.

seadex-scout answers only when the address names it: an IP address, `localhost`, or a name in `ALLOWED_HOSTS`. That stops a web page on another site from reaching it through a name of its own. Keep port `29301` off the internet, because the metrics name your shows, your Sonarr and Radarr addresses and your AnimeBytes links.

Keep the indexer on your local network, because its answers hold secrets. The AnimeBytes links it serves for RSS and for special searches contain your AnimeBytes passkey. The download links of Prowlarr's search results are passed on as Prowlarr gives them, and each contains your Prowlarr API key. Anyone who has a feed key can read both, so give a feed key only to a program you trust with your Prowlarr.

seadex-scout never logs an API key, and sends the Prowlarr key in a request header rather than in a URL. The image runs as a non-root user on a distroless base, which has no shell. [Security](docs/hardening.md) has a hardened compose setup. If nobody can sign in, [Security](docs/hardening.md#when-you-cannot-sign-in) shows the way back.

## Troubleshooting

The image has a Docker healthcheck. [Knowing the app is alive](docs/monitoring.md#knowing-the-app-is-alive) says what it proves and who is told. A failed read of your Sonarr or Radarr library, or a SeaDex outage, keeps the container healthy, because a restart cannot fix either. The web UI and the alert rules report them, and your existing findings stay.

- The container restarts in a loop, and `fix` in the log says that a user `may not write in /data`. The `data` folder does not belong to the container user, as when Docker made it. Run the two commands that `fix` names on the folder on your server.
- The container restarts in a loop, and `fix` in the log says `/data can only be read`. Take `:ro` off the mount, or repair the disk.
- The container restarts in a loop, and `fix` in the log says `the data folder is not mounted`. seadex-scout does not start where everything it saves would be gone at the next update. Mount a folder or a named volume at `/data`, as the example shows.
- The log says `arr.key.missing`. Save the API key of the app in `arr` in Settings.
- The log says `arr.api.check_failed`. Use the network address of the app in `arr`, not `localhost`, and check that it is running.
- The log says `arr.api.unsupported`. Sonarr or Radarr answered, but seadex-scout cannot read its API. The `reason` attribute names the fix, and [Monitoring and alerts](docs/monitoring.md#logs) lists each one.
- The indexer finds nothing on searches. Tick **Anime Standard Format Search** on the indexer in Sonarr.
- Nothing can be saved, and the log says `store.write.no_room` or names a disk that can only be read. Free space on the disk of `/data` or repair it. Saves go on by themselves then. The alert `SeadexScoutStoreFault` tells you of it.
- The container restarts in a loop, and `fix` in the log names `LISTEN_ADDR`, `PLAIN_LISTEN_ADDR` or `OPS_LISTEN_ADDR`. Another program holds that port, which happens under host networking, or two of the three addresses are the same. Stop that program, or move the port with the variable.
- You opened seadex-scout by a name, and it does not answer. Open it by IP address, or add the name to `ALLOWED_HOSTS` and restart.
- The log says `the store cannot be opened`. The same line says what helps. When the disk is full, make room and start the container again. When seadex-scout may not read or write the files in `/data/sqlite-live`, the line has the commands that let it, and then it goes on by itself. When the store is damaged or gone, the line names the newest backup and the commands that help. To begin anew, run `docker compose run --rm seadex-scout store reset seadex-scout`.
- The log says `the store is gone, and a backup or the key file of it is still here`, and the container is unhealthy. The folder `/data/sqlite-live` was deleted, or another disk is mounted at `/data`. Mount the right disk and restart. If the data is lost, bring a backup back as [Backups](#backups) shows, or set seadex-scout up anew. Until then it makes no backup, deletes none and runs no check.
- The browser says that the connection is not safe. That is seadex-scout's own certificate, as step 2 of the quick start explains.
- Behind a reverse proxy, the web UI answers `forwarded_proto_required`. Set the proxy to send the header `X-Forwarded-Proto`, with `https` for a visitor who came over HTTPS.
- Sonarr runs on the same server and the feed refuses it over plain HTTP. [The Torznab guide](docs/torznab-indexer.md#when-sonarr-runs-on-the-same-server) shows what to do.
- The web UI and the indexer answer `503` with `seadex-scout's store cannot be opened`, the log repeats `the store cannot be opened` every 10 minutes, and the container is unhealthy. The store in `/data/sqlite-live` is unreadable, was written by another version, or an update could not change it. seadex-scout holds: it runs no check, keeps the store locked and changes nothing in it. The 503 text and the log's `reason` name the cause. With `store_format`, start the version that wrote the store. With `store_update_failed`, free space on `/data` and restart. Otherwise stop the container and run `docker compose run --rm seadex-scout store check`, which says what is wrong and what to do. You can also sign in while it holds and bring a backup back over [the API](docs/api-reference.md#the-backups). [Backups](#backups) has the other commands.

### Backups

seadex-scout backs up what it keeps every night at 2 o'clock, by the time zone in General, and once right after you have set it up. It makes a missed backup after the next start and tries a failed one again every 15 minutes. The settings of the section Backups choose the hour, and how many stay: 7 of the nightly ones, 7 that you make by hand and 3 that a script makes with an API key. When nothing has changed since the night before, the new backup takes the place of that one, so the 7 reach further back. After you have chosen fewer, all of them stay for one more day.

Each run makes two files. `seadex-scout-<UTC time>.db` holds your settings, overrides, feed keys, dismissals and history, and `seadex-scout-accounts-<UTC time>.db` your user name. Neither holds a password, a second factor, an API key or another secret, nor anything the next full check reads again. What you delete stays in the backups until the last one that holds it is gone, which takes about a week, and longer while nothing changes. While a backup is made, `/data` needs room for up to two more copies of what is backed up.

The backups lie in `/data/backups`, on the disk of the data. To keep them on another disk or a network share, mount a folder below `/backups` and choose it in Backups:

```yaml
    volumes:
      - "./data:/data"
      - "/mnt/nas/seadex-scout:/backups/nas"
```

The backups that are there already stay where they are. When the share is away, seadex-scout goes on, writes the backups nowhere else and tells you, as [Monitoring and alerts](docs/monitoring.md#notes-on-each-alert) says.

Let your own backup program copy the folder of the backups and leave out `/data/sqlite-live`, whose files are in use. Leave out names that begin with `.partial-` too, which are backups still being made. To save the secrets and the key file as well, copy `/data` while the container is stopped.

#### Bring a backup back

While seadex-scout runs, you bring a backup back over [the API](docs/api-reference.md#the-backups): it asks you to sign in once more, ends, and has the data of the backup after its next start. Every start of the container does the rest, so keep `restart: unless-stopped` in the compose file.

On the server, first stop the container with `docker compose stop seadex-scout`. Then run one of these commands, and start the container again with `docker compose up -d seadex-scout`.

| Command | What it does |
| --- | --- |
| `docker compose run --rm seadex-scout store check` | Reads the whole store and says what is wrong and what to do. |
| `docker compose run --rm seadex-scout store backup` | Makes a backup now, and removes no older one. |
| `docker compose run --rm seadex-scout store backups` | Lists the backups, and the older stores that can come back. `--from=/backups/nas` lists those of another folder. While there is none in its own, it lists those in the folders below `/backups`, and says in which. |
| `docker compose run --rm seadex-scout store restore <backup>` | Takes a backup back, and lists the settings that count then. Give its name from the list. To take back the settings and the account, give both names. Add `--from=/backups/nas` for one that lies in another folder. |
| `docker compose run --rm seadex-scout store back` | Returns to the store from before the last update, restore or reset, with the API keys it held. The feed keys you have now stay, as after a restore. |
| `docker compose run --rm seadex-scout store reset seadex-scout` | Starts a new, empty store. You enter the settings again. |

While seadex-scout runs, `backups` still lists, and every other command answers `seadex-scout is running. Stop it first.` and changes nothing. If the key file is not in its place at that time, they say not to stop it, because [only the running seadex-scout still has the key](docs/hardening.md#when-the-key-file-goes-away-while-seadex-scout-runs). What `restore`, `back` and `reset` replace stays in `/data/sqlite-live` for 30 days. After a reset, the backups of the old store stay until you delete them. `store help` lists every command and option.

A restore replaces what was saved since the backup, with these exceptions:

- Your feed keys stay as they are today. Sonarr and Radarr go on reading the feed, and a revoked key stays revoked. On a new server, after a reset, or when the current store cannot be read, the feed keys of the backup are off, because nobody can tell which of them you revoked since. Make a new one in Settings, Indexer, and put it into Sonarr and Radarr.
- Your account stays as it is now, with its password, sign-ins and API keys.
- The API keys of Sonarr, Radarr and Prowlarr and the AnimeBytes passkey stay when the backup has the same address for them. Enter any other again in Settings.
- The settings of the backups and of the log stay as they are now, and on a new server they begin anew. `restore` lists what the backup has for them, such as how many backups stay, and Settings offers it: it counts once you save it.
- The library and the SeaDex catalogue are empty until the full check that follows the next start.

After a restore that brings settings back, seadex-scout deletes no finished check and no old backup before you have looked at the settings and confirmed them, because the numbers in them can be older than what you chose since. After your yes everything stays for one more day. A restore of the account alone changes no setting, so it asks for no new yes.

If the current store is damaged, `restore` says so and changes nothing. Add `--without-today=seadex-scout` to go on without it, as the command says itself. Then type the API keys of Sonarr, Radarr and Prowlarr and every other secret again, because no backup holds a key, and a damaged or lost store cannot give them back. The same holds for a restore after a reset.

#### Move to a new server

1. Create the data folder as for a new install, and mount the folder of your backups below `/backups`, such as `"/mnt/nas/seadex-scout:/backups/nas"`. You can also put the backups into `data/backups`. The user of the container has to be able to read them.
2. Run `docker compose run --rm seadex-scout store backups`. It lists the backups, and says in which folder they lie.
3. Take back both files of one night with `docker compose run --rm seadex-scout store restore --from=/backups/nas <backup> <accounts backup>`. Leave `--from` out if they lie in `data/backups`. If you have only one of the two, give that one, and `restore` makes the other new and empty.
4. Start the container with `docker compose up -d seadex-scout`, and print the setup code with `docker exec seadex-scout /seadex-scout admin setup-token`.
5. Open the web UI and set up your account with the code, under your old user name if you like. A backup holds no secret, so you choose a new password and a new authenticator app.
6. In Settings, type the API keys of Sonarr, Radarr and Prowlarr and the AnimeBytes passkey again, make a new feed key and put it into Sonarr and Radarr, and choose the folder for new backups again. Then look at the settings and confirm them.

The backups you brought along stay until you delete them, whatever number of backups you choose in Settings.

If you start seadex-scout beside your backups before you take one back, it waits for you: it asks everybody for the setup code and makes no backup of its own. Stop it, then go on with step 2. With the setup code you can also bring the backup back while it runs, over [the API](docs/api-reference.md#a-backup-in-the-first-setup).

## Monitoring

seadex-scout serves Prometheus metrics at `/metrics` on port `29301`. Alert rules for Prometheus and for Loki ship in [`alerts/`](alerts/). Load one of the two files. [Monitoring and alerts](docs/monitoring.md) lists the metrics and the rules, gives the route for the release alerts, and says who tells you when the container stops.

## Documentation

- [Torznab feed setup](docs/torznab-indexer.md) connects the indexer to Prowlarr, Sonarr and Radarr.
- [Configuration](docs/configuration.md) lists every setting and shows how to run checks from an outside scheduler.
- [How seadex-scout works](docs/how-it-works.md) explains matching, the report verdicts, release versions and the indexer.
- [Fixing a wrong or missing match](docs/fixing-a-mapping.md) shows how to correct one.
- [Monitoring and alerts](docs/monitoring.md) covers the metrics, the alert rules, the log and health.
- [Security](docs/hardening.md) has a hardened compose setup and explains credential handling.
- [The HTTP API](docs/api-reference.md) says how a script signs its requests with an API key, and lists every call with what it takes and answers.

## Credits

- The anime ID map comes from [animap](https://github.com/cplieger/animap). `animap.json` is made available under the [Open Database License (ODbL) 1.0](https://opendatacommons.org/licenses/odbl/1-0/), and its contents under the [Database Contents License (DbCL) 1.0](https://opendatacommons.org/licenses/dbcl/1-0/). It contains information from [AniDB](https://anidb.net): which episodes exist, with their kind, number and AniDB episode id, the anime types and the MyAnimeList links, licensed under [CC BY-NC-SA 4.0](https://creativecommons.org/licenses/by-nc-sa/4.0/). TVDB data is provided by [TheTVDB](https://thetvdb.com): the series ids, season and episode numbers and episode ids. The TMDB movie ids are from [TMDB](https://www.themoviedb.org), and the AniList ids are from [AniList](https://anilist.co). The map started from earlier releases of animap, so it still contains information from [anime-offline-database](https://github.com/cedya77/anime-offline-database), made available under the ODbL 1.0 and the DbCL 1.0, and from [Anime-Lists](https://github.com/Anime-Lists/anime-lists). animap uses the TMDB API but is not endorsed or certified by TMDB.
- The way seadex-scout compares the release groups in a Sonarr or Radarr anime library with SeaDex follows [seadexarr](https://github.com/bbtufty/seadexarr).
- The indexer reads a release's tracker ID from its page URL and accepts only an ID made of digits. Both rules follow [seadexerr](https://github.com/Ryder-C/seadexerr), a Prowlarr indexer for SeaDex releases.

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md).

## Disclaimer

This project is built with care and follows security best practices, but it is intended for personal / self-hosted use. No guarantees of fitness for production environments. Use at your own risk.

This project was built with AI-assisted tooling using [Claude](https://claude.com), [GPT](https://openai.com), and [Kiro](https://kiro.dev). The human maintainer defines architecture, supervises implementation, and makes all final decisions.

## License

GPL-3.0-or-later. See [LICENSE](LICENSE). Its [`arrapi`](https://github.com/cplieger/arrapi) dependency is Apache-2.0. The app reads release names with the `upstream` package of [`releasename`](https://github.com/cplieger/releasename), which is GPL-3.0-or-later. That package holds code of [Sonarr](https://github.com/Sonarr/Sonarr) and [Radarr](https://github.com/Radarr/Radarr) under GPL-3.0-only, and custom formats of [TRaSH Guides](https://github.com/TRaSH-Guides/Guides) under MIT. The image carries the license text of every bundled component under `/usr/share/licenses/`.

Third-party attributions are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
