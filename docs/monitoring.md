# Monitoring and alerts

seadex-scout serves a Prometheus metrics page on port `29301` and ships alert rules for it in [`alerts/promql.yaml`](../alerts/promql.yaml). If you run Loki and no Prometheus, [`alerts/logql.yaml`](../alerts/logql.yaml) gives you the same alerts from the log. Your Alertmanager sends them. seadex-scout ships no Grafana dashboard. Its web UI shows the findings and the state of everything it depends on.

## What you get

| You run | You get | You set up |
| --- | --- | --- |
| Prometheus, Mimir or VictoriaMetrics, with Alertmanager (the monitoring guide's starting stack adds Loki) | every alert in the [table below](#alerting), with one message per new release finding | a scrape of `/metrics` on port `29301` as the job `seadex-scout`, the rules in `alerts/promql.yaml`, and [the release route](#the-release-route) |
| Loki and Alertmanager, no metric store | the same alerts, but for `SeadexScoutDown` and `SeadexScoutFeedNotRead`. A container that stopped is told after 3 hours of silence, by `SeadexScoutScanStalled` | the rules in `alerts/logql.yaml`, the log level at `info`, and [the release route](#the-release-route). [Alerts from the log](#alerts-from-the-log) has what to look at |
| Grafana-managed alerting only | the same alerts, from the rules imported into Grafana | a Prometheus data source that holds the scrape, and `alerts/promql.yaml` imported unchanged |
| Docker or Unraid only | the web UI, and Docker health, which notifies nobody | an uptime prober on `/healthz`, or something that watches Docker health |

## Metrics

seadex-scout serves `/metrics`, `/healthz` and `/readyz` on their own port, `29301`, which `OPS_LISTEN_ADDR` moves. The web UI on port `29300` and the [indexer](torznab-indexer.md) on `29302` do not serve these paths, so a reverse proxy that publishes the web UI never reaches them. The page needs no sign-in, and its labels name your shows, your Sonarr and Radarr addresses and your AnimeBytes links. Publish the port to your monitoring network only, never to the internet. The quick start's `compose.yaml` binds it to `127.0.0.1`; for a scraper on another machine, bind it to a LAN address, such as `192.0.2.10:29301:29301`. Scrape it as the job `seadex-scout`, the name `SeadexScoutDown` reads.

The page answers only to an IP address, `localhost` and [the names for monitoring](hardening.md#the-names-of-seadex-scout). A scraper that calls the container by name, such as `seadex-scout:29301`, needs `seadex-scout` among them, and any other host name gets `403` with the code `host_not_allowed`. Each refusal logs one warning, `httpserver.host.refused`, with the host it was sent.

| Series | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `seadex_scout_release_finding` | gauge | the 18 labels below | one series per release finding: `1` while it is open, `0` for 12 hours after it resolves, then gone |
| `seadex_scout_condition` | gauge | `code`, `id` | `1` while seadex-scout reports that trouble, else `0` |
| `seadex_scout_info` | gauge | `public_url` | always `1`. The label is [the address of seadex-scout](hardening.md#the-address-of-seadex-scout), empty while it has none. The alerts of the releases link there |
| `seadex_scout_build_info` | gauge | `version` | always `1`. The label is the running version |
| `seadex_scout_errors_logged_total` | counter | `event` | the lines logged at `error` since the start, by the name of the line, and `other` for one without a name |
| `seadex_scout_scan_deadline_timestamp_seconds` | gauge | none | the time by which the next check must have finished, or `0` while something that has its own alert holds the checks back: the data is gone and nobody has chosen yet how to go on, or nothing can be saved |
| `seadex_scout_last_full_check_timestamp_seconds` | gauge | none | when the last full check ended that compared your library, `0` before the first one |
| `seadex_scout_feed_last_read_timestamp_seconds` | gauge | `class` | when Sonarr or Radarr last read the feed |
| `seadex_scout_feed_class_enabled` | gauge | `class` | `1` for each class whose app is on |
| `seadex_scout_store_open` | gauge | none | `1` once the store opened, `0` while it cannot open |
| `seadex_scout_unclean_ends_total` | counter | none | how often seadex-scout ended while it served, though nobody had stopped it. Each start counts the end before it. After a restore it begins at `0` |
| `seadex_scout_store_file_bytes` | gauge | `file` | size of the file with what its log still holds. `file` is `seadex-scout`, or `accounts` for the people and their keys |
| `seadex_scout_store_unused_bytes` | gauge | `file` | room of deleted rows inside the file, which new rows use again |
| `seadex_scout_store_max_bytes` | gauge | `file` | limit of the file |
| `seadex_scout_store_log_bytes` | gauge | `file` | size of SQLite's log beside the file |
| `seadex_scout_store_disk_free_bytes` | gauge | none | room left on the disk of `/data` |
| `seadex_scout_store_saves_total` | counter | `file`, `result` | saves since the start: `saved`, `failed` when the disk refused them, `refused` when seadex-scout or a rule of a table did |
| `seadex_scout_backup_last_success_timestamp_seconds` | gauge | `file` | when the last good backup was made, `0` before any |
| `seadex_scout_backup_failures_total` | counter | `file` | tries to make a backup that failed, since the start |
| `seadex_scout_backup_deadline_timestamp_seconds` | gauge | none | the time by which the next nightly backup must have ended, `0` while there are none |
| `seadex_scout_backup_enabled` | gauge | none | `1` while nightly backups are on |
| `seadex_scout_http_requests_total` | counter | `method`, `route`, `code`, `refusal` | requests the web UI port answered, by route and status |
| `seadex_scout_http_request_duration_seconds` | histogram | `method`, `route` | how long the web UI port took to answer, by route |

In `condition`, `code` is the trouble, one of those the [notes on each alert](#notes-on-each-alert) list. `id` is the one thing it is about, and empty when the code says it all: `sonarr` or `radarr` for a library, the section of a setting that is not valid, or the name of the secret an upstream rejected, such as `sonarr_api_key`, never its value. Every code stands at `0` before the first scrape. The series of a Sonarr or Radarr you turn off go with it.

The last read of the feed is counted from the start of the process, so its series appears at the first read after a restart. The two feed series are there only while the indexer is set up. `class` is `tv` for Sonarr and `movies` for Radarr. A search counts as a read. A capabilities request does not, nor does a request to a tracker that is off.

The two HTTP families count every request to the web UI and the API except the Torznab feed and the open lines of the live lists. `route` is the route's template, never the path a request sent, and `unmatched` for a path no route serves and for a request that is refused before a route is looked for, such as a change sent from another site. An API route's template reads like `/api/entries/{al_id}`. `method` is one of the standard methods or `other`. `code` is the answer's status. `refusal` is the code a request was refused with before any route ran, such as `non_canonical_path`, and empty otherwise. The request counter starts with no series, so a rule that must see a single request also counts the series that appeared in its window, as in `increase(c[15m]) > 0 or (c unless c offset 15m) > 0`.

If a scrape cannot read the store, `condition`, `info` and `release_finding` repeat the last scrape's values, and the failure is logged once, rather than dropping series a rule reads. What is wrong with the store itself is new at each scrape. When the folder of the store goes away while seadex-scout runs, the sizes and the room on the disk have no series until it is back, and the saves and the backups are counted on.

While the store cannot be opened, the page holds `seadex_scout_store_open` at `0`, `seadex_scout_build_info`, the Go and process families, and `seadex_scout_condition` at `1` for what is wrong: `store_unreadable`, and what is wrong with the accounts and the certificate. Every other condition, the clocks, the release series and the figures of the store and its backups are away, because nobody can judge them. It answers to the same names as before.

The page also carries the Go runtime and process families (`go_*`, `process_*`) under the names Go's official Prometheus client uses, so stock Go dashboards work. No rule reads them.

### The release findings

A release finding is one series with exactly these 18 labels. A label with no value is sent empty, which Prometheus stores as no label. A film has no `season`, and only `unverifiable` has `cause` and `order`.

| Label | Value |
| --- | --- |
| `class` | `better_release` (a better release or a newer revision), `mixed_group` (your files span several groups) or `unverifiable` (a Sonarr episode order seadex-scout cannot map) |
| `al_id`, `arr`, `season` | the AniList ID, the arr as you configured it, and the season, empty for a film |
| `finding_id` | 12 hex digits that identify this one finding. Two entries with the same recommendation have one each |
| `title`, `public_tracker`, `ab_tracker` | text from AniList, SeaDex and the trackers |
| `recommended_group` | the group of the release the finding recommends |
| `seadex_url`, `arr_url`, `nyaa_url`, `public_url`, `ab_url` | links to the SeaDex entry, the item in your arr, and the releases. The recommended release's link fills its tracker's slot, and each other slot holds the first best SeaDex lists on that tracker. `ab_url` and `ab_tracker` stay empty while AnimeBytes is off. There is one public slot: a Nyaa link goes in `nyaa_url`, and another public tracker's link in `public_url`, named by `public_tracker` |
| `entry_url` | the entry's page in the web UI. It is empty in this version, which knows no address of its own |
| `seadex_tags` | one line naming the finding and the release it recommends, joined by ` · `. That release is the highest-resolution best you can get (a public tracker first on a tie), and for a newer revision it is the newer revision of the group you hold. The line is `best`, `newer-revision` with that release's revision, `mixed-group` or `unverifiable`, then the release's kind (`remux` or `encode`), its resolution and `dual-audio` when SeaDex marks it, for example `best · remux · 1080p · dual-audio` |
| `cause`, `order` | `unverifiable` only: why the copy could not be mapped, and the episode order's name |

seadex-scout stores what a finding says when it exports it and serves the labels unchanged until the finding is gone. A title edit on AniList or SeaDex, or a new arr URL, therefore neither resolves an open alert nor fires a second one. An open finding keeps its old title and links until it resolves.

The series count is the open findings plus those resolved in the last 12 hours, so it follows the size of your library and does not grow over time.

`GET /api/findings/<finding>` answers the same finding over the [API](api-reference.md), also after it resolved: what SeaDex recommends and why, the links, when it was first exported and when it resolved. It answers `404` for an ID no alert told of, and for a finding seadex-scout removed because SeaDex no longer lists its release.

Text labels have Markdown escaped, links are escaped for use as a Markdown link target, and both are length capped. Whether a label appears in a notification at all is up to your Alertmanager receiver's template, not seadex-scout.

### The link that opens a finding

The rules can end each release alert with a `Finding` link to the finding's page in the web UI. They read the address from `seadex_scout_info` and add it to the alert as the label `app_url`. This version knows no address of its own, so the text has no such link.

### When a finding is exported

seadex-scout keeps a record of each finding it exported in its store, so each finding is announced once.

- A check exports a finding the first time it finds it. The series stays at `1` while the finding holds.
- The finding resolves when you get the recommended release, when SeaDex recommends something else or drops the entry, or when you add the show to the ignore list in Settings, Filters. The series then reads `0` for 12 hours.
- A finding that comes back is exported again when the copy was at its best in between, such as after Sonarr replaced the recommended release with another one, when another finding stood for it in between, and when you take the show off the ignore list. It is also exported again when its file was deleted and one of another group is there now. When the same file comes back, such as after a disk was away, or when you turn a filter on and off again, it is not.
- A new recommendation for the same show is a new finding, with its own `finding_id`. So is another torrent that SeaDex recommends beside it. Another file of yours that is no better is none: the alert stays as it is, and the next line in the log names the groups you have then.
- The first check on a new store, or after seadex-scout rebuilt its stored results, exports nothing for what it finds. A first start therefore sends no burst of old findings, which show in the web UI only.
- Dismissing a finding in the web UI changes nothing on this page.

seadex-scout cannot see your alert pipeline, which leaves these limits:

- A finding that opens and resolves while your metric store or its scrape is down, then opens again, is not announced.
- An outage of seadex-scout or of its scrape longer than 12 hours sends each open finding once more when it ends, because the release rules look back 12 hours.
- If the container's clock jumps forward by more than 12 hours right after a finding resolves, its alert keeps firing for 12 hours.

## Logs

seadex-scout writes its log to standard output, as JSON by default or as text when Settings, Log says so, at the level that is set there, `info` by default. A line names an error by its kind in `error_type`, such as `canceled`, `upstream_refused` or `open: permission denied`, and never by its text, because that text can hold an address, a key or a stored value. A failed call to another service has its cause in `cause`: `dns`, `refused`, `reset`, `timeout`, `tls` or `too_large`. A path or an address that you need to find the cause has a field of its own, such as `path` for the key file or `leads_to` for the server that a refused redirect points at. The `msg` of each line is a name that never changes with the case, such as `scan.pass.finished`, and `detail` has a sentence where the name alone does not say what it means for you. The rules in `alerts/logql.yaml` read some of these lines, and a release that changes one of those changes the rules with it. Every other line is for diagnosis and may change in any release. These lines help when something is wrong, and [the last part of this section](#every-line) lists all of them:

- `lifecycle.app.started` is the first line of each start and has the `version`, also when the start fails.
- `arr.api.reachable` at start, or `arr.api.check_failed` when the address is wrong or the app is down. `arr` is `sonarr` or `radarr`.
- `arr.api.unsupported`, at `warn`, when Sonarr or Radarr answers but seadex-scout cannot read its API. Every full check then fails its library read until you fix it. `reason` names the cause:
  - `v5_unreachable`: Sonarr announces API v5 but `/api/v5` does not answer, so let `/api/v5` through your reverse proxy.
  - `no_version_header`: the answers carry no `X-Application-Version` header, so let the header through your reverse proxy.
  - `not_api`: a web page answered instead of the API, so fix the base path in the URL.
  - `wrong_app`: the URL answers as another application, so point it at Sonarr or Radarr.
  - `unsupported_version`: the version is too old, so run Sonarr 4 or later.
  - `unknown_generation`: the server announces an API version seadex-scout cannot read, so update seadex-scout.
  - `unknown`: the API answered in a way seadex-scout does not recognise.
- `scan.pass.finished` closes every check with its `outcome`, at `warn` when it was interrupted and `error` when it failed. A check that could not run has the `outcome` `skipped` and `store_lost` or `store_not_saving` in `reasons`. For the checks of the schedule that line comes once an hour. Every check that ran to its end says how your library stands, also one that found nothing new: `findings` counts what there is to do in the whole library, without what you dismissed or ignored: `upgrades`, `optional_upgrades` where you have a release that SeaDex lists as an alternative, and `manual_review` for what you have to look at yourself. So you can draw these numbers over the day. A check that was cut off has none of these numbers, and neither has one before the first full check, or while the filters cannot be read. When the check compared something, `failed_items` counts the entries whose series or film could not be read, and all entries of an app whose library could not be read at all. One that Sonarr and Radarr both have counts for each.
- `library.summary.counted` closes each full pass that compared something: how many copies stand at each judgement, such as `have_best` and `have_unlisted`, then `anime`, the titles SeaDex or the map knows, `with_entry`, those that SeaDex lists, `all_best`, those wholly at the best release, and `all_best_or_alt`, those wholly at releases SeaDex lists. `upgrades`, `optional_upgrades` and `manual_review` count what there is to do, without what you dismissed or ignored. `nyaa_feed` and `ab_feed` are the releases each feed offers, and `ab_held` those that wait for the AnimeBytes passkey. `mapped` counts the SeaDex entries that the ID map leads to a series or a film, whether you have it or not, and `unmapped` those it does not, which are looked for by their title. `sonarr_mapped`, `sonarr_unmapped`, `radarr_mapped` and `radarr_unmapped` say the same for each app, and an unmapped entry of an unknown kind is in `unmapped` alone. `added`, `removed` and `changed` count the titles that came to Sonarr and Radarr, went from them or have other files or details since the last full pass that read them.
- `settings.values.loaded` at start has every setting, for each secret only whether it is set, and in `own_mappings` the number of your overrides. `unreadable` names the sections that cannot be read, for which the defaults hold.
- `scan.pass.not_begun`, at `warn` once an hour, when the start of a check cannot be saved: the check would fetch everything for nothing. It begins by itself once saves work. Where no condition of the store tells the cause, as when a save takes too long, no `scan.pass.finished` comes, and the alert is `SeadexScoutScanStalled`.
- `scan.pass.started` opens each full pass, with the time between two of them in `interval`.
- `feed.request.answered` is one line for each search, each read of the RSS feed and each question what the indexer can do (`t` is `caps` then): the tracker in `scope`, the words of the search in `q`, `season` and `ep`, and in `returned` how many releases it answered.
- `httpclient.response.slow`, at `warn`, when Prowlarr took more than 10 seconds to answer for a tracker, with the tracker in `upstream` and the time in `duration`.
- `seadex.changes.out_of_reach`, at `warn`, when no check has read SeaDex for about two days. The indexer stays as it is until the next full pass, because changes in between could be missing.
- `condition.state.began`, `condition.state.changed` and `condition.state.ended` tell when something is wrong, when what is known of it changes, and when it is over. They tell of the same things as `conditions` at [`GET /api/status`](api-reference.md#what-is-wrong-now). `code` and `id` name one from its beginning to its end. `detail` says what it means, `condition_level` whether it is a `problem` or a `warning`, and `stood_seconds` how long it stood. `standing` is `0` in the line of its end and `1` in the others. A problem begins at `error` and a warning at `warn`. After a restart each one that still stands begins once more. `condition.state.stands` repeats it every 10 minutes while it is there, at the same level, for the log rules. That the checks are late is told once one since the start is late, because the server can have been off.
- `component.health.degraded`, at `warn`, tells once that a part works less well than it should, and `component.health.recovered` that it works again, after `duration_ms`. `component` names the part, and `reason` is one of [these words](#parts-that-are-degraded). What lasts becomes a condition.
- `auth.sign_in.succeeded` and `auth.sign_in.refused` are one line for each sign-in, with the address in `client_ip` and, for a refused one, why in `reason`. `auth.credential.refused` tells of a session or an API key that is no good any more, and `auth.method.locked`, at `warn`, that too many wrong tries locked a way to sign in. Every change of the account has a line too, such as `auth.password.changed`. [access's page about its log](https://github.com/cplieger/access/blob/dev/docs/log-lines.md) lists them all. None has a password, a key or a name that somebody typed.
- `memlimit.limit.near`, at `warn`, once after a start, when seadex-scout comes close to the memory limit of its container. Give the container more memory.
- `backup.made`, `backup.removed` and `backup.failed` name each file of the [backups](../README.md#backups). `backup.act.asked` says who brings one back, deletes one or chooses their folder, with the act in `act`. After a restore was asked for, `app.restart.wanted` follows, and the next start says `store.restore.done`.
- `finding.release.exported`, at `warn` for a better release, tells a finding once, when it is found, and `finding.release.resolved` that it is over. In between, `finding.release.stands` repeats it every 5 hours and after each start, at the level of the first line, for the log rules. `standing` is `0` in the line of its end and `1` in the others. All three have the `class`, `al_id`, `arr`, `season`, `finding_id`, `cause` and `order` of its series, and what you need to get the release: `title`, `recommended_group`, `held_groups` for the groups you have, `seadex_tags`, `info_hash`, the trackers in `public_tracker` and `ab_tracker`, and the links in `seadex_url`, `arr_url`, `nyaa_url`, `public_url`, `ab_url` and `entry_url`. They also say why it is a finding: `status` is what there is to do, `scope` and `episodes` what your copy covers, with `episodes_count` where it is a list of episodes, `matched_by` what told which entry it is, `approx` that this is not certain, `current_tier` whether SeaDex lists yours as `alt` or not at all, and `current_revision` and `recommended_revision` the two revisions. `recommended_groups`, `alt_groups` and `release_urls` have everything SeaDex lists for it, and `tracker`, `release_url`, `resolution`, `kind`, `codec` and `classification_reason` are those of the release itself. `recommended_bytes` is its size, and `size_change_bytes` how much more that is than yours, each only when it is known. One that does not apply is empty.

### Every line

`msg` is the name of a line and never changes with the case, so search for it. `detail` says more where the name does not. These are the lines of seadex-scout itself. A name that is not here comes from one of [the libraries it is built on](https://github.com/cplieger/go), such as `httpserver.request.answered`. Each line about a request names the address it came from, in `client_ip`.

#### Parts that are degraded

`reason` in `component.health.degraded`, and of a component at [`GET /api/status`](api-reference.md#what-is-wrong-now), is one of these. None of them raises an alert by itself. The last column says what happens when it lasts.

| Reason | Component | What it says | When it lasts |
| --- | --- | --- | --- |
| `pass_degraded` | `scout` | The last check left something out | What it left out has a reason of its own below |
| `pass_interrupted` | `scout` | The last check was cut short, as by a restart | The next check begins again. Without one in time the alert is `SeadexScoutScanStalled` |
| `walk_empty` | `arr:sonarr`, `arr:radarr` | The app listed nothing at one full check | The condition `library_walk_empty` at the second |
| `walk_partial` | `arr:sonarr`, `arr:radarr` | The app did not return all of its library at one full check | The condition `library_walk_partial` at the second |
| `arr_unavailable` | `arr:sonarr`, `arr:radarr` | The app did not answer the last full check, and answers again now | The next full check reads its library. Until then the one of before counts |
| `watch_failed` | `arr_watch:sonarr`, `arr_watch:radarr` | The app does not say what it downloads, so what is on its way shows late | The next full check cannot read it either: the condition `arr_unavailable` or `walk_failed` |
| `unreachable` | `seadex` | SeaDex did not answer a quick check | The condition `seadex_unreachable` after about two hours |
| `window_oversize` | `seadex` | SeaDex had more changes than a quick check reads | The condition `seadex_window_oversize` after about two hours |
| `fetch_failed` | `seadex` | The list of SeaDex could not be read | The condition `seadex_catalogue_fetch_failing` at the second full check |
| `lookups_incomplete` | `anilist` | AniList left questions open at one full check | The condition `anilist_lookups_failing` at the second |
| `rate_limited` | `anilist` | AniList asked for a pause | It ends by itself. What stays open is `lookups_incomplete` |
| `mapping_stale` | `mapping` | The ID map could not be refreshed, and the one that is there goes on being used | The condition `mapping_stale` after the time of eight checks |
| `request_failed` | `prowlarr:nyaa`, `prowlarr:ab` | The last search through Prowlarr failed | Sonarr and Radarr get an error for each search and show the indexer as failing. A key that is refused or missing is a condition |
| `harvest_latched` | `prowlarr:nyaa`, `prowlarr:ab` | The last check gave up looking for the titles that this tracker has for some releases | The next check asks again. Until then such a release is offered under the title that seadex-scout writes |
| `bad_apikey` | `indexer` | Somebody asked the feed with a key it does not know, in the last 24 hours | It is whoever asks that has the wrong key. When Sonarr or Radarr does, it reads the feed no more: the alert `SeadexScoutFeedNotRead` |
| `truncation` | `indexer` | An answer of the feed was too large and left releases out, in the last 24 hours | Only the largest answers are cut, and the log says so each time in `feed.answer.cut` |
| `feed_key_rejected` | `credentials` | The same as `bad_apikey` | The same |

#### The start, the ports and the end

| Line | Level | What it says |
| --- | --- | --- |
| `httpserver.ports.opened` | info | seadex-scout answers on its three ports. `https`, `plain` and `ops` say where |
| `app.last_run.cut_off` | warn | The last run ended though nobody had stopped it, as [Notes on each alert](#notes-on-each-alert) explains. `check` and `check_started_at` name the check that was running |
| `app.stop.finished` | info | seadex-scout has ended because somebody stopped it, or for a restore. `cause` says which |
| `app.run.failed` | error, warn | seadex-scout has ended by itself, and its next start goes on. `stage` says for what: `ports` at `error` when a port failed while it ran, `store` at `warn` after a save whose end nobody knows |
| `app.stop.failed` | warn | Something failed while seadex-scout ended, and `stage` says what, such as `ports` |
| `app.start.failed` | error | The start failed. `stage` says at what: `variables`, `ports`, `data_folder`, `store`, or `start` for the rest. `fix` says what to do where that is known |
| `app.start.cancelled` | warn | The container was stopped during the start |
| `app.restart.wanted` | info | seadex-scout ends so that its next start brings a backup back |
| `app.restart.postponed` | warn | seadex-scout has to start again and waits for its key file with that, because a restart would lose the key. `cause` says why it has to |
| `lifecycle.part.cut` | warn | A part was still at work when the time for the stop was over, and was cut off. `stage` says which: `ports` for requests that still ran |
| `live.lists.timed_out` | warn | Open pages did not let go of their connection in time at the end |
| `app.serving.unnoted` | warn | The next start can miscount `seadex_scout_unclean_ends_total` |
| `app.sign_in.stop_failed` | error | The sign-in did not stop cleanly at the end |
| `app.health.stopped` | error | The health status is no longer kept, so `/healthz` answers `503` |
| `app.command.refused` | error | The command after `seadex-scout` is not known. `valid` lists them |
| `app.web_ui.unread` | error | The files of the web UI do not read, so the start ends |
| `app.api.unbound` | error | The API does not fit together, so the start ends |

#### Commands on the server

| Line | Level | What it says |
| --- | --- | --- |
| `admin.command.done` | info | A command about the certificate ran: `command` names it |
| `admin.command.refused` | info | A command about the certificate was refused |
| `admin.socket.unavailable` | warn | `commands` names the commands that do not work until the next start, and `fix` what helps |
| `admin.socket.stopped` | warn | The commands on the server do not work until the next start |
| `poll.request.queued` | info | A `poll` asked for a check, and it waits for its turn |
| `poll.request.refused` | warn | A `poll` asked for a check, and the queue did not take it |
| `poll.socket.stopped` | warn | `poll` does not work until the next start |
| `poll.pass.progressed` | info | Written by `poll` itself: `event` is `queued`, `started` or `done` |
| `poll.pass.finished` | info | Written by `poll` itself: the check ended well |
| `poll.pass.failed` | warn | Written by `poll` itself: the check failed or could not run, and `reason` says why. For one that could not run, `detail` says what keeps it |
| `poll.socket.refused` | error | Written by `poll` itself: another user than that of the container ran it |
| `poll.socket.unanswered` | error | Written by `poll` itself: seadex-scout does not run |
| `poll.connection.lost` | error | Written by `poll` itself: the connection ended before the check did |
| `poll.wait.interrupted` | warn | Written by `poll` itself: somebody stopped it while it waited |
| `poll.request.unsent` | error | Written by `poll` itself: it could not ask for the check |

#### Settings

| Line | Level | What it says |
| --- | --- | --- |
| `settings.values.loaded` | info | Every setting at the start |
| `settings.section.saved` | info | Somebody saved a section: `section`, and the fields in `changed` |
| `settings.section.unread` | error, warn | A section cannot be read. `detail` says what counts meanwhile. At `error` when every check fails for it |
| `settings.section.readable` | info | The section can be read again |
| `settings.store.unread` | error | No setting can be read, so the defaults count, without a key, until they can |
| `settings.start_line.cut` | warn | A part of `settings.values.loaded` could not be read |
| `settings.apply.failed` | warn | The saved settings are not in force yet. seadex-scout tries again every minute |
| `settings.apply.recovered` | info | They are in force now |
| `settings.value.refused` | error, warn | A stored setting cannot be used, and `setting` names it. At `warn` for `general.time_zone`, where the clock of the container counts. At `error` for an address of Sonarr, Radarr or Prowlarr, where nothing is sent |
| `auth.accounts.unavailable` | error | The accounts cannot be read, so nobody can sign in and no API key works |

#### The store, the key file and the backups

| Line | Level | What it says |
| --- | --- | --- |
| `store.file.open_failed` | error | The store cannot be opened. `reason` says why, `detail` what helps, and `newest_backup` names the newest backup |
| `store.file.retried` | info | The cause in `why` is gone, so seadex-scout opens the store again, without a restart of the container |
| `store.file.damaged` | error | A read or a save met damage in the store |
| `store.file.close_failed` | error | The store did not close cleanly at the end |
| `store.data.missing` | error | The store is gone, and a backup or the key file of it is still there. `found_at` says where |
| `store.signs.unread` | warn | Not every folder could be searched for what the store that is gone has left |
| `store.loss.unsettled` | warn | Somebody has set seadex-scout up anew after the store was gone, and that could not be saved. The next try comes in a minute |
| `store.write.failed` | error | Nobody knows whether a save is on the disk, so seadex-scout ends and starts again. `op` names the save |
| `store.write.disk_failed` | error | The disk takes nothing, so nothing was saved: it can only be read, or it is failing |
| `store.write.no_room` | error | The store has no room, and nothing was saved |
| `store.start.failed` | warn | The first save of the start failed |
| `store.restore.done` | warn | This start goes on with a backup, made at `backup_at` |
| `store.restore.failed` | warn | The backup that somebody asked for was not brought back |
| `store.retention.failed` | warn | Old rows could not be deleted. `rows` says which |
| `store.conditions.unread` | warn | Not everything that can be wrong with the store could be looked at |
| `store.key.created` | info | The first start made the key file. Keep a copy |
| `store.key.missing` | error | The key file is missing. `path` says where it has to be |
| `store.key.foreign` | error | The key file at `path` belongs to another installation |
| `store.key.older` | error | The key file at `path` is one from before. `later_key_at` says since when the store has had another |
| `store.key.gone` | error | The key file is no longer at `path`, and only the running seadex-scout still has its key. Put the file back before any restart. It comes once, and again when there is another reason, such as after somebody has put the wrong file back. `reason` is `missing`, `another_key` for the key file of another installation, `no_answer` for a folder that does not answer, or one of those of `store.key.unread` |
| `store.key.back` | info | The key file is at `path` again |
| `store.key.unchecked` | error | The key file is missing, and nobody can tell what was sealed with it |
| `store.key.unread` | error | The key file at `path` cannot be used. `reason` says why, and `detail` what helps |
| `store.key.create_failed` | error | The key file could not be made |
| `store.key.unnoted` | warn | The store could not note the name of the new key file. The next start does |
| `store.key.close_failed` | error | The key file did not close cleanly at the end |
| `backup.act.asked` | info | Somebody brings a backup back, deletes one or chooses their folder: `act` and `by` |
| `backup.list.unread` | error | The folder of the backups cannot be read |
| `backup.settings.unread` | warn | The settings of the backups cannot be read. `detail` says how many backups stay |

#### Sonarr and Radarr

| Line | Level | What it says |
| --- | --- | --- |
| `arr.api.reachable` | info | The app in `arr` answered at the start, with its version |
| `arr.api.check_failed` | warn | It did not answer at the start |
| `arr.api.unsupported` | warn | It answered, and seadex-scout cannot read its API. `reason` names the cause |
| `arr.api.check_cancelled` | debug | The container was stopped before it answered |
| `arr.key.missing` | error | It is turned on, and its API key is not set. `secret` names the setting |
| `arr.key.unopened` | error | It is turned on, and its stored API key does not open |
| `arr.client.refused` | error | Its address or its API key cannot be used |
| `arr.status.failed` | warn | The look at its queue each minute fails |
| `arr.status.recovered` | info | It answers again |
| `arr.queue.unknown` | warn | Its queue has a state that seadex-scout does not know |
| `arr.watch.store_failed` | warn | The look each minute could not use the store |
| `arr.history.unread` | warn | Its history of one title could not be read |
| `arr.gate.code_unknown` | error | A call to it was refused for a reason that this version does not know |
| `connection.address.tested` | info | Somebody tested a connection: `section` and the address, and `saved` whether it is the one in force. It is written at every level, before anything is sent |
| `connection.address.unchanged` | error | Calls still go where they went before a save of the settings |
| `connection.key_record.unread` | warn | Nobody can tell since when a refused key is off |
| `connection.key_record.undeleted` | warn | The note that a replaced key was off is still there. That key is no longer sent |
| `library.walk.completed` | info | The libraries were read |
| `library.walk.partial` | warn | Sonarr did not return the episodes of some series: `skipped` counts them |
| `library.walk.failed` | warn | The library of `arr` could not be read, so the last one counts |
| `library.walk.empty` | warn | `arr` listed nothing that can be used, so the last library counts |
| `library.list.empty` | warn | `arr` has no item at all |
| `library.list.filtered_empty` | warn | No item of `arr` has the tags you chose |
| `library.list.without_id` | warn | Items without an id were left out |
| `library.tags.unread` | warn | The tags of `arr` could not be read, so the stored ones count |
| `library.series.unread` | warn | The episodes of one series could not be read |
| `library.series.files_missing` | warn | Sonarr counts files for a series and lists none |
| `library.series.file_unplaced` | warn | Sonarr marks a file and does not say where it belongs, so the sizes of that series are not known |
| `library.specials.file_missing` | warn | The same for a special, which is not compared then |
| `library.specials.episode_missing` | warn | A special has a file and no episode, so it is not compared |
| `library.movies.files_missing` | warn | Radarr says that films have a file and does not name it. Let Radarr scan them again |
| `library.summary.counted` | info | What a full check counted |
| `library.copies.baselined` | info | The first check judged everything |
| `library.copy.changed` | info, debug | A series or a film has another judgement now: `change`, `title` and `action`. At `debug` where nothing changes for you, as for one that is new |
| `library.copy.removed` | info | A series or a film is gone |
| `library.copy.unplaced` | info | Sonarr has the series in `title` in another episode order, `order`, and seadex-scout cannot tell which episodes a release of SeaDex has there. `place_cause` says why |

#### Checks and findings

| Line | Level | What it says |
| --- | --- | --- |
| `scan.pass.started` | info | A full check began |
| `scan.pass.finished` | info, warn, error | A check ended, with its `outcome` |
| `scan.standing.unread` | debug | The filters cannot be read, so the last line of the check has no numbers of what there is to do |
| `scan.pass.interrupted` | warn | The container was stopped during a check |
| `scan.pass.not_begun` | warn | No check begins while its start cannot be saved |
| `scan.pass.unqueued` | warn | A check could not be put into the queue |
| `scan.pass.panicked` | error | A check broke off over a fault in seadex-scout |
| `scan.comparison.skipped` | warn | A check compared nothing. `reason` says why |
| `scan.recheck.completed` | info | The titles somebody asked for were checked again |
| `scan.recheck.degraded` | warn | They were checked again, and not everything could be read |
| `scan.reevaluation.completed` | info | What is stored was judged again, after a save of the settings |
| `scan.reevaluation.skipped` | warn | No list of SeaDex is stored yet, so nothing was judged |
| `scan.quick_check.unchanged` | debug | A quick check found nothing new |
| `scan.state.unread` | warn | What is stored could not be read, so the check ends |
| `scan.result.unsaved` | warn | What a check found could not be stored |
| `scan.save.refused` | warn | A check wrote nothing, because it could not read what is stored |
| `scan.full_check.postponed` | warn | The last full checks were cut short, so the next one waits until `until` |
| `scan.schedule.unread` | warn | seadex-scout could not tell whether a full check is due |
| `scan.schedule.unsaved` | warn | The time of the next check could not be stored |
| `scan.start_facts.unread` | warn | The store could not say how the last check ended, so a full one begins |
| `scan.runs.unread` | warn | The finished checks could not be read, so the deadlines count from this start |
| `finding.release.exported` | warn, info | A finding has an alert from now on. At `warn` for a release that is better than yours, and at `info` for one that you look at by hand |
| `finding.release.stands` | warn, info | A finding is still open. The line comes every 5 hours and after each start, at the level of the first one |
| `finding.release.resolved` | info | A finding is over |
| `finding.release.baselined` | info | What was there at the first check has no alert |
| `finding.copy.dismissed` | info | Somebody dismissed a finding |
| `finding.copy.shown_again` | info | Somebody took that back |
| `finding.dismissals.swept` | debug | Dismissals ended, because what they were about has changed |
| `override.entry.saved` | info | Somebody saved an override |
| `override.entry.removed` | info | Somebody removed one |
| `override.entry.unmapped` | warn | Overrides name no series and no film: `al_ids` |
| `override.file.imported` | info | Somebody imported overrides |
| `compare.entry.withheld` | debug | Sonarr's own AniList ids speak against a match |
| `match.run.interrupted` | debug | The container was stopped while titles were matched |
| `match.title.ambiguous` | debug | A title fits several series |
| `match.title.year_mismatched` | debug | A title fits, and its year does not |

#### SeaDex, AniList and the ID map

| Line | Level | What it says |
| --- | --- | --- |
| `seadex.list.fetched` | debug | The list of SeaDex was read |
| `seadex.page.fetched` | debug | One page of it was read |
| `seadex.list.count_mismatched` | warn | SeaDex sent another number of entries than it said |
| `seadex.list.shrunk` | warn | SeaDex lists far fewer entries than at the last read |
| `seadex.list.near_limit` | warn | The list has nearly outgrown what this version reads. Report it |
| `seadex.fetch.failed` | warn | The list could not be read |
| `seadex.changes.unread` | warn | A quick check could not read what is new |
| `seadex.changes.too_many` | warn | There is too much new for a quick check, so the next full one reads it |
| `seadex.changes.cut` | warn | What is new did not come whole, so the indexer stays as it is |
| `seadex.changes.out_of_reach` | warn | No check has read SeaDex for about two days, so the indexer stays as it is until the next full check |
| `seadex.links.unusable` | warn | Releases have a link that cannot be used |
| `seadex.trackers.unknown` | warn | Releases are on a tracker that this version does not know |
| `anilist.rate.limited` | warn | AniList asked for a pause |
| `anilist.rate.low` | warn | Few calls are left, so seadex-scout slows down |
| `anilist.rate.window_too_long` | warn | AniList asked for a pause that is too long to be meant |
| `anilist.batch.aborted` | warn | A call for many titles broke off. The rest is asked again |
| `anilist.batch.incomplete` | warn | It did not answer all of them. The rest is asked one by one |
| `anilist.batch.failed` | warn | It failed |
| `anilist.batch.cancelled` | debug | It was cancelled |
| `anilist.lookup.failed` | warn | The call for one title failed |
| `anilist.lookup.cancelled` | debug | It was cancelled |
| `anilist.lookup.given_up` | warn | Too many failed in a row, so this check asks no more |
| `anilist.record.unusable` | warn | AniList knows the title, and its record does not say enough. Add an override |
| `anilist.memo.restamped` | warn | Stored titles had a date too far ahead and got a new one |
| `anime_map.file.indexed` | info | A new version of the ID map counts: `tag` |
| `anime_map.file.unchanged` | debug | The map is the newest already |
| `anime_map.cache.fresh` | debug | The map was read a short time ago |
| `anime_map.refresh.failed` | warn | The map could not be read, so the stored one counts |
| `anime_map.file.near_limit` | warn | The map has nearly outgrown what this version reads |
| `anime_map.episodes.near_limit` | warn | The same for its episodes |

#### The indexer

| Line | Level | What it says |
| --- | --- | --- |
| `feed.request.answered` | info | One search or read of the feed. `complete` is `false` when the connection broke off before the whole answer was sent |
| `feed.request.refused` | error, info | A request was refused. `code` says why, and `client_ip` who asked |
| `feed.request.failed` | warn | The feed keys could not be read |
| `feed.answer.trimmed` | warn | An answer had more releases than it may have |
| `feed.answer.cut` | warn | An answer was too large |
| `feed.answer.timed_out` | warn | Sonarr, Radarr or Prowlarr took too long to take the answer |
| `feed.answer.unsent` | debug | The connection ended before the answer did |
| `feed.offset.unusable` | debug | A request had an `offset` that cannot be used |
| `feed.limit.unusable` | debug | A request had a `limit` that cannot be used |
| `feed.search.failed` | warn | A search through Prowlarr failed |
| `feed.search.unconfigured` | warn, debug | A search came for a tracker without an address in Settings. At `warn` the first time, then at `debug` |
| `feed.search.abandoned` | debug | Whoever searched did not wait for the answer |
| `feed.broad_search.failed` | warn | The second search, without the season, failed |
| `feed.broad_search.skipped` | debug | The second search was left out, because the first took too long |
| `feed.download_urls.foreign` | warn, debug | Prowlarr sent download links to another address, and they were dropped. At `warn` the first time, then at `debug` until they are right |
| `feed.download_urls.recovered` | info | The download links are right again |
| `feed.display_urls.foreign` | warn, debug | Prowlarr sent page links to another address, and they were left out. At `warn` the first time, then at `debug` until they are right |
| `feed.display_urls.recovered` | info | The page links are right again |
| `feed.key.created` | info | Somebody made a feed key |
| `feed.key.revoked` | info | Somebody revoked one |
| `feed.journal.published` | info | New releases are in the feed |
| `feed.journal.counted` | debug | What the feed was made of |
| `feed.animebytes.without_passkey` | warn | The AnimeBytes feed is empty until the passkey is set |
| `feed.items.dropped` | warn | Releases have no download link that can be worked out |
| `feed.item.refused` | debug | A stored release does not fit its own key any more |
| `feed.rebuild.failed` | warn | The feed could not be made, so the last one stays |
| `feed.advance.failed` | warn | The feed could not take in what is new, so the last one stays |
| `feed.stored.unread` | warn | The stored feed cannot be read, so the indexer answers an error until the next check |
| `feed.health.unsaved` | warn | The state of the indexer could not be stored |
| `feed.harvest.given_up` | warn | A tracker is asked for no more titles in this check. `reason` says why |
| `feed.harvest.failed` | warn | The same after one failed call |
| `feed.harvest.rejected` | warn | Prowlarr refused the search for one title |
| `feed.harvest.malformed` | warn | Its answer for one title could not be read |
| `feed.harvest.exhausted` | debug | No search found the title of a show |
| `feed.harvest.unusable` | warn | The search gave results that fit no release of the show |
| `feed.harvest.contradicted` | debug | Results were left out, because they speak against themselves |
| `feed.harvest.skipped` | debug | The titles of a show were known already |
| `feed.harvest.restarted` | warn | The place where the search for titles stopped could not be read, so it starts again |

The four `condition.state` lines and those of `component.health` stand above. A build for the tests alone also has `app.test_control.opened`, `app.test_control.stopped`, `app.test_control.unavailable`, `app.test_hooks.refused`, `app.test_upstreams.started`.

## Alerting

Load one of two files. With both, each alert comes twice.

- [`alerts/promql.yaml`](../alerts/promql.yaml) is for Prometheus, Mimir, vmalert or Grafana-managed alerting, as the monitoring guide's [Loading metric alert rules](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#loading-metric-alert-rules) shows. Take it if you can, because it also tells within 5 minutes that seadex-scout is down.
- [`alerts/logql.yaml`](../alerts/logql.yaml) is for Loki without a metric store, as the guide's [Loading an app's alert rules](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#loading-an-apps-alert-rules) shows.

Firing alerts go to your Alertmanager.

| Alert | Fires when | Severity |
| --- | --- | --- |
| `SeadexScoutDown` | the scrape of the job `seadex-scout` has failed or found no target for 5 minutes. In `promql.yaml` alone | warning |
| `SeadexScoutCycleError` | seadex-scout logs an error that no other alert tells of | warning |
| `SeadexScoutFault` | a check, a library read or the feed fails, or an upstream rejects a key | warning |
| `SeadexScoutArrUnavailable` | Sonarr or Radarr has not answered for 5 minutes | warning |
| `SeadexScoutStoreFault` | the store is lost, damaged, gone, full or cannot save, its disk is nearly full, or a backup is late or has no folder | warning |
| `SeadexScoutBackupFailed` | every backup has failed for an hour | warning |
| `SeadexScoutAccessFault` | people or programs may not get in: the accounts or a setting of the sign-in cannot be read, the key file is missing, another one or of no use, or a name, a trusted proxy or a name for monitoring cannot be used | warning |
| `SeadexScoutNeedsYou` | something has waited for you for an hour: settings to confirm, a setting that is not valid any more, or the certificate of seadex-scout | warning |
| `SeadexScoutUpstreamUnavailable` | SeaDex, AniList or the anime ID map keeps failing | warning |
| `SeadexScoutLibraryDegraded` | Sonarr or Radarr keeps returning an incomplete or empty library | warning |
| `SeadexScoutFeedNotRead` | Sonarr or Radarr read the feed before, but not in the last 8 hours. In `promql.yaml` alone, because the log does not say whether the indexer is still on | warning |
| `SeadexScoutScanStalled` | no check finished by the deadline its cadence sets. From the log: no check began or ended for 3 hours | warning |
| `SeadexScoutReconcileStalled` | no full check has compared your library in 72 hours | warning |
| `SeadexScoutStoreUnavailable` | seadex-scout cannot open its store and runs no checks | warning |
| `SeadexScoutBetterReleaseFound` | SeaDex recommends a better release than yours, or a newer revision of your group | info |
| `SeadexScoutMixedGroupManual` | your files span several release groups, so you check by hand which one you have | info |
| `SeadexScoutReleaseUnverifiable` | SeaDex recommends a release for a Sonarr series whose episode order seadex-scout cannot map | info |

Thresholds, `for:` windows and `severity` labels are starting points. seadex-scout applies its own thresholds before it sets a condition to `1`, so most rules fire at once. `SeadexScoutArrUnavailable` and `SeadexScoutAccessFault` wait 5 minutes, and `SeadexScoutBackupFailed` and `SeadexScoutNeedsYou` an hour. Only `SeadexScoutDown` names the scrape job, so keep the job name `seadex-scout` or change its matchers to yours. Route the warning rules to a receiver that sends resolved notifications, so you hear when a problem ends.

### Alerts from the log

The rules in `alerts/logql.yaml` find the log by `{service_name="seadex-scout"}`. Loki 3 sets this label by itself, from a label of your collector such as `container`, so a container named `seadex-scout` needs nothing more. If yours has another name, change the selector in every rule, or let your collector take the name from the image. In Grafana Alloy these lines do it, in the `discovery.relabel` block of your containers. The line with `regex` leaves the label of all your other containers as it is:

```alloy
rule {
  source_labels = ["__meta_docker_container_label_org_opencontainers_image_title"]
  regex         = "(seadex-scout)"
  target_label  = "service_name"
}
```

Do this first, and load `alerts/logql.yaml` once new lines have the label. Without it the rules find no log, so the alerts on a check that does not run fire, and no other one does.

Both log formats work. What to know:

- **Keep the log level at `info`.** At `warn`, `SeadexScoutScanStalled` and `SeadexScoutReconcileStalled` fire all the time, and `SeadexScoutMixedGroupManual` and `SeadexScoutReleaseUnverifiable` never do, because their lines are missing. Drop these four before you raise the level. The others work at `warn` and end up to 25 minutes later, because the line that says so is at `info`.
- When quick checks come less often than once an hour, widen the 3 hours of `SeadexScoutScanStalled` to three of your intervals. With `trigger_only` set in Checks, make it 28 hours.
- An alert ends with the line that says it is over. When seadex-scout itself stops, the alerts of the findings end 12 hours after their last line and the others after 25 minutes, and they come again once it runs. A restart that put something right has no line for its end either, so its alert goes on for up to 25 minutes.
- After you change the form of the log in Settings, Log, an alert may come or go up to 25 minutes late, and that of a finding up to 12 hours.
- A collector may leave the time out of a JSON line or write its fields in another order. A text line has to arrive as seadex-scout wrote it.

### The release route

The three `info` rules raise one alert per finding, and a finding can stay open for weeks. Give them a child route of their own, as the monitoring guide's [Routing one app's alerts](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#routing-one-apps-alerts) shows. With seadex-scout's names, the child route and its receiver read:

```yaml
route:
  routes:
    - matchers:
        - 'alertname=~"SeadexScout(BetterReleaseFound|MixedGroupManual|ReleaseUnverifiable)"'
      receiver: notify-once
      group_by: [alertname, al_id, arr, season, finding_id]
      repeat_interval: 2160h

receivers:
  - name: notify-once
    webhook_configs:
      - url_file: /etc/alertmanager/webhook_url
        send_resolved: false
```

- `group_by` sends one message per finding. A coarser grouping repeats every open finding in each message.
- `repeat_interval` reminds you of an open finding every 90 days. Alertmanager remembers what it sent only for its `--data.retention`, 120 hours by default, or `-alertmanager.storage.retention` on Mimir. Once it forgets, it sends the finding again ([prometheus/alertmanager#2890](https://github.com/prometheus/alertmanager/issues/2890)). Set the retention longer than the interval, such as `--data.retention=2200h`, and keep Alertmanager's data on a persistent volume.
- `send_resolved: false` sends nothing when a finding resolves.

To check the route, run `amtool config routes test --config.file=/etc/alertmanager/alertmanager.yml alertname=SeadexScoutBetterReleaseFound` in the Alertmanager container, which prints `notify-once`. To send a test finding through it, run `amtool alert add alertname=SeadexScoutBetterReleaseFound al_id=1 arr=sonarr finding_id=test title=Test --alertmanager.url=http://localhost:9093` there.

The descriptions hold Markdown links. For a plain-text receiver, write a template from the labels.

### Notes on each alert

- `SeadexScoutFault` fires once per `code` and `id`. The codes are `pass_failed`, `walk_failed`, `no_feed_key`, `prowlarr_key_missing` and `secret_rejected`. `walk_failed` names the arr in `id`: it refuses the key, has a certificate that nobody trusts, is a version that seadex-scout does not know, gives an error such as `500`, or a sign-in page answers in its place. It is also the code of an arr that answers small questions and not with the list of its whole library, because that takes longer than 2 minutes or longer than its proxy waits. seadex-scout asks each arr a small question every minute, so it knows a minute after the full check whether the arr was there all the time. Waiting does not help in any of these cases, so the rule fires at once. `failure` and `http_status` in the log and at `GET /api/status` say how the read failed. From the log, a check that failed rings for 5 minutes also when the next one was good at once. From the metrics, such a one can pass unseen between two scrapes. `prowlarr_key_missing` says that Prowlarr refused a search while no API key is saved that seadex-scout can send: none was entered, or it has to be typed again after a restore. `secret_rejected` fires once per key seadex-scout has turned off, named in `id`: a turned-off `prowlarr_key` fires once, not once per tracker. A key that is refused with `401` waits: nothing is sent with it for 5 minutes, then for 30 minutes after a second refusal, and the third refusal in a row turns it off. The log then has one ERROR line, `callgate.credential.disabled`. seadex-scout reads each enabled arr's download queue every minute, so a rotated Sonarr or Radarr key is turned off about 35 minutes after its first refusal. A waiting key shows as Degraded in the web UI's Credentials status and fires no alert of its own. A key of Sonarr or Radarr that is refused is told once: by `walk_failed` where a full check needed it first, else by `secret_rejected`. A `403` never touches the key, because a reverse proxy's access rule answers it too. A turned-off key is never sent again, across restarts too, and every call that would use it fails at once with nothing sent. The alert resolves when Test connection passes, or when a save replaces or clears the key in Settings: Connections for Sonarr and Radarr, from the next check; Indexer for Prowlarr, at once. It also resolves when you turn that Sonarr or Radarr off, and fires again when you turn it back on with the same key. The container stays healthy through these.
- `SeadexScoutArrUnavailable` carries the `code` `arr_unavailable` and the arr in `id`: nobody listens at its address, its name is not known, it hangs up or takes too long, it or its proxy answers `502`, `503` or `504`, or it became another version during the check. That is how an arr looks that starts or was just updated, so the rule waits 5 minutes. seadex-scout asks again each minute, and the alert ends once the arr answers. An arr that did not stop answering is `walk_failed` instead: at once when its list took too long, and with the second full check in a row when the connection was refused or broke off or the answer was `502` or `503`. So is one whose library fails at three full checks in a row, whatever it answers between them. The next full check then reads its library. It comes at once, or 15 minutes after the one before when that one came for an arr as well ([Checks and full passes](how-it-works.md#checks-and-full-passes)).
- `SeadexScoutCycleError` names the line of the log in `event`, or in `msg` when the rule reads the log, and [Every line](#every-line) says what it means. It ends 15 minutes after the last such line, or an hour after it when the rule reads the log. A line written right before seadex-scout ends can go unheard. It leaves out each error whose trouble has an alert of its own, such as `store.key.missing`, which `SeadexScoutAccessFault` tells. Errors of a command that you run with `docker exec` go to your terminal and raise no alert.
- `SeadexScoutStoreFault` tells you what is wrong with the store and its [backups](../README.md#backups). It fires once per `code`. The Store component in the web UI has the same code, and `GET /api/status` says which file it is, since when, and how much room is left. The container is unhealthy for some of them, as [What healthy means](#knowing-the-app-is-alive) lists, and the checks and the feed go on as far as they can.
  - `store_lost`: seadex-scout started without its store, and a backup or the key file of it is still there. Another disk is mounted at `/data`, or the store was deleted. [Bring a backup back](../README.md#move-to-a-new-server), or set seadex-scout up anew. Until you have done one of the two, it makes no backup, deletes none and runs no check. A `poll` fails with the `reason` `store_lost`.
  - `store_gone`: the file of the store was deleted or replaced while seadex-scout runs, or its disk is gone. seadex-scout goes on with what it has read and saves nothing, and without the file of the accounts nobody can sign in. When the same folder is back in its place, such as after a cable was loose, all goes on by itself. Bring the disk or the folder back before you restart seadex-scout. The key file usually lies there too: after a restart without it, the saved passwords cannot be read any more, not even those in your backups. So `key_file_gone` is not raised beside this one, and begins as soon as the data is back without the key file. A folder that was deleted and made again, or a disk that was mounted anew, is another one: Docker shows it to the container only after a restart. Before that, look that the key file is in it. If all of it is lost, restart the container, take a backup back, and type the passwords again.
  - `store_damaged`: a file of the store is damaged. seadex-scout reads the whole store every night after the backup, and a damaged store makes no new backup, so no good one is lost. Take one back.
  - `store_saves_failing`: the disk has refused every save for 2 minutes. Check the free space and the permissions of `/data`. Saves go on by themselves.
  - `store_limit_near` and `store_limit_reached`: the store has used four fifths of its limit, or nearly all of it. Keep finished checks for fewer days in the Checks settings.
  - `store_disk_low`: the disk of `/data` has less room than the store is large, or less than 256 MB, so an update or a backup may not fit.
  - `store_log_long`: SQLite's log is longer than 64 MB, because the disk is slow or a read does not end. Restart the container.
  - `store_end_unknown`: nobody knows whether the last save is on the disk. seadex-scout ends then, and its next start reads what is there.
  - `backup_late`: no backup was made within 2 hours of the nightly hour. Restart the container, because seadex-scout makes a missed backup right after a start.
  - `backup_folder_gone`: a folder chosen for the backups, such as a network share, was not there at the last try, also while the store itself cannot be opened. seadex-scout writes them nowhere else and tries again every 15 minutes.
  - `backup_old_stay`: a backup that is too old could not be removed, so the folder grows.
- `SeadexScoutBackupFailed` fires when a backup has failed and no good one came in the hour after it, most often because the disk of the backups is full or cannot be written. seadex-scout tries a nightly one again every 15 minutes. One that you made by hand it does not try again, so make it once more. The next good backup resolves the alert. The log says why at each try, with `backup.failed` at `error`.
- Settings that are only half made raise no alert. The Indexer component is healthy then, and its `reason` says what is missing. `no_prowlarr_key` means that searches go to Prowlarr without a key, which works only where Prowlarr asks for none. `passkey_unused` means an AnimeBytes passkey without an AnimeBytes Torznab URL. `animebytes_off` means that the feed serves AnimeBytes releases while the filters keep them out of the findings.
- `SeadexScoutAccessFault` tells you that people or programs may not get in. It fires once per `code`, and the status page shows the same under Access, a setting under Store. The feed goes on, and so do the checks, as far as their keys open.
  - `accounts_unavailable`: nobody can sign in and no API key works, because the file of the accounts cannot be read or is damaged, or because a first start could not make the key file. The container is unhealthy. A file that went away while seadex-scout runs has the code `store_gone` with the id `accounts` instead: put it back, and signing in works again by itself. The log says which. For the file of the accounts, [Security](hardening.md#when-you-cannot-sign-in) shows the way back. seadex-scout checks the file at every start and every night.
  - `key_file_missing` and `key_file_foreign`: the container is unhealthy. The key file is gone, or the one of another installation lies in its place. The log and the status page name the path. The keys of Sonarr, Radarr, Prowlarr and AnimeBytes do not open, and no authenticator app is accepted, until the right file is back. Stop the container, put the file back at the path, then start it. If the right file is lost for good, `admin new-key` makes a new one. Beside the file of another installation it refuses, so move that file away first ([When the key file is gone](hardening.md#when-the-key-file-is-gone)).
  - `key_file_older`: the container is unhealthy. The key file is one from before a change of the key, such as an old copy that turned up after `admin new-key`. `later_key_at` in the log and on the status page says since when seadex-scout has had another key, so you know which copy to look for. Until the later file is back, nothing opens, as when the key file is missing. If the later one is lost, `admin new-key` goes on with the one that is there ([When the key file is gone](hardening.md#when-the-key-file-is-gone)).
  - `key_file_unusable`: the container is unhealthy. A key file lies at its path, and seadex-scout cannot use it. What works meanwhile is the same as when it is missing. `reason` in the log line `store.key.unread` and on the status page says why: `damaged` for a file without a key in it, such as an empty one, `wrong_owner` for one that belongs to another user, such as a copy that root has made, `no_access` for one that seadex-scout may not read, and `other` for the rest, such as a disk that fails. The `detail` of the line says what helps ([When the key file is gone](hardening.md#when-the-key-file-is-gone)).
  - `key_file_gone`: the key file went away while seadex-scout runs, or another file lies in its place. The container stays healthy, and the checks, the feed and the sign-in go on, because seadex-scout still has the key in memory. Put the file back at the path in the log line `store.key.gone` before you restart or update the container: a restart now would lose the key, and with it every stored key and the authenticator app. Until then seadex-scout saves no new key and no new authenticator app, brings no backup back, and does not start again by itself ([When the key file goes away while seadex-scout runs](hardening.md#when-the-key-file-goes-away-while-seadex-scout-runs)).
  - `host_list_refused`: one of the names of seadex-scout that is stored cannot be used, so whoever asks by it gets `403`, Sonarr and Radarr too. `id` in the log and at `GET /api/status` says which, counted from 0: `public_url.0` is the address, and `alias.` stands before one of the other names. `host_setting_refused` says the same of a name for monitoring. Correct it in Settings, Security. A save refuses such an entry, so it comes from an update or a file that was changed by hand.
  - `trusted_proxies_refused`: a trusted proxy that is stored cannot be used, so it is not trusted. Whoever comes through it may not get in, such as when it asks over plain HTTP. `id` names the position here too.
  - `trusted_proxies_unverifiable`: seadex-scout cannot read the network routes of its container, so no network among the trusted proxies counts for now. Single addresses do.
  - `settings_invalid` with the `id` `indexer`: a stored setting of the indexer is not valid any more, such as after an update. Until you save that section again in Settings, Sonarr and Radarr get nothing from the Torznab feed, and every check fails.
  - `settings_invalid` with the `id` `address`, `factors`, `reach` or `stay`, the sections of [the sign-in](api-reference.md#the-settings-of-the-sign-in): a stored setting of it is not valid any more, such as after an update. Save the section again in Settings. A second factor that cannot be read counts as asked for. Who has none gets in with `docker exec seadex-scout /seadex-scout admin temporary-password <user> --reset-second-factor`.
- `SeadexScoutNeedsYou` tells you that something waits for a person, once it has waited for an hour. It fires once per `code`, and the status page has the same code and says since when. The container stays healthy, the checks and the feed go on as far as they can, and nothing is lost meanwhile.
  - `settings_unconfirmed`: the settings came with a backup, or an update brought a new one that deletes something. Finished checks and old backups all stay until somebody has looked at the settings and confirmed them.
  - `settings_invalid`: a stored setting is not valid any more, such as after an update to a version that does not take it. `id` names the section, and what rests on the setting waits. [Configuration](configuration.md#where-settings-live) says what that is for each section. Save the section again in Settings. `SeadexScoutAccessFault` has those of the sign-in and of the indexer.
  - `tls_root_expiring`: the root of seadex-scout's own certificate ends within 90 days. Run `admin stage-root`, let your devices trust the new root, then run `admin activate-root <fingerprint>` ([HTTPS and the certificate](hardening.md#https-and-the-certificate)).
  - `data_reach_wide`: every user of the server can open a key of seadex-scout, because the file and its folder let everybody in. `id` is `key_file:data` for the key file, or `tls:data` for the private key of the certificate in `/data/tls`. Run `chmod 700` on that folder. seadex-scout looks at each start and once an hour. A group or a single user that you let in is no reason for it, and neither is a disk that cannot show who may open a file, such as a share.
  - `tls_reissue_failed`, `tls_leaf_file_unwritten` and `tls_candidate_root_invalid`: seadex-scout could not renew or write its certificate. Check that `/data/tls` can be written and that the disk has room.
  - `tls_files_failing`: [the certificate of your own](hardening.md#a-certificate-of-your-own) cannot be used as its files are now. `file` and `reason` in the log and at `GET /api/status` say why. The last good one stays in use until it runs out.
  - `tls_files_expiring`: nobody has renewed that certificate, and it runs out soon or has run out, at `not_after_at`. Let the program that renews it run. After its end open seadex-scout by its IP address.
- `SeadexScoutUpstreamUnavailable` carries a `code`: `seadex_unreachable`, `seadex_catalogue_fetch_failing`, `seadex_window_oversize`, `anilist_lookups_failing` or `mapping_stale`. Findings and the feed are kept while it fires, and it clears on its own once the service answers again. `mapping_stale` means animap map refreshes have kept failing for over 8 check intervals, counted from the first failed refresh (8 daily full checks when quick checks run less often than daily or only on request), because the download failed or `animap/mapread` refused the release (its checksum, schema version or shape). A new install that has no map yet waits as long. seadex-scout keeps using the map it has and runs no check of its own on a release `mapread` verified.
- `SeadexScoutLibraryDegraded` carries the `code` `library_walk_partial` or `library_walk_empty`, and the arr in `id`. With `library_walk_partial`, Sonarr did not return the episodes of a series, or Radarr says that a film has a file and does not say which: let Radarr scan that film again. With `library_walk_empty`, check that arr's library and the `arr_tags` settings.
- `SeadexScoutFeedNotRead` fires for Sonarr or Radarr when it read the feed in the last week but not in the last 8 hours, with any feed key. The longest RSS interval Sonarr and Radarr accept is 2 hours. It ends when the app reads again or is turned off, or after a week. If you use the feed for manual searches only, leave this rule out.
- `SeadexScoutScanStalled` fires when no check finished by its deadline: three quick-check intervals after the last finished check, and at least 3 hours, or 27 hours after the last full check when that comes first. With `trigger_only` set in Checks, it is 27 hours after the last full check. `/healthz` turns `503` at the same time, and the container is unhealthy. While the data is gone or nothing can be saved, `SeadexScoutStoreFault` tells that, and this alert stays quiet. The time counts anew once checks can run again.
- `SeadexScoutReconcileStalled` from the log is silent for the first hour of a new install. From the metrics, it counts from the process start until a first full check completes, so a new install does not fire it at once. While the data is gone or nothing can be saved, no full check can run. `SeadexScoutStoreFault` tells that, and this alert stays quiet.
- No rule here tells of a container that starts again and again, since that looks the same for every container. `ContainerRestarting` in [the guide on monitoring](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#container-rules) tells it for all of them. seadex-scout itself counts each end that nobody asked for in `seadex_scout_unclean_ends_total`, and its next start logs it as `app.last_run.cut_off`, with the check that was running. The likeliest is a container with too little memory: it is killed, which leaves no line in the log. Others are a power cut, a hard kill such as `docker kill`, a disk that failed in the middle of a save, and a crash of seadex-scout itself. A stop, a restart after a restore, and a start that never got as far as to serve do not count. That last one is `SeadexScoutDown`, and from the log `SeadexScoutCycleError`.
- A full disk or a `/data` that cannot be written stops no running seadex-scout: a save is refused then, and the alert is `SeadexScoutStoreFault`. When the disk fails in the middle of a save, nobody knows whether it was saved: the answer is `502` with the code `outcome_unknown`, seadex-scout logs `store.write.failed` at `error` and exits with status `1`, and the next start reads what is there. That line names the write in `op` and the fault in `error`. A request that arrives while it stops answers `503` `store_unavailable`.
- `SeadexScoutReleaseUnverifiable` fires once each time SeaDex newly recommends something for a series whose [episode order](how-it-works.md#series-in-another-episode-order) seadex-scout cannot map, and names the best of what is new. It cannot see that you got the release, so the alert ends only when SeaDex changes what it recommends, when your filters hide it, when the order can be mapped, or when you ignore the entry, which silences the next one too. An untagged release you have to check by hand raises no alert.
- The release rules read the last value of the past 12 hours, or the last line. A restart or a dead app keeps an open finding firing, and a real resolution exports `0` and logs `standing=0`, which resolves the alert at the next evaluation.

## Knowing the app is alive

| Route | Method | Port | Login | Answers |
| --- | --- | --- | --- | --- |
| `/healthz` | `GET`, `HEAD` | `29301`, set by `OPS_LISTEN_ADDR` | none. The host must be an IP address, `localhost` or one of [the names for monitoring](hardening.md#the-names-of-seadex-scout), or it gets `403` | `200 {"status":"ok"}`, or `503 {"status":"unhealthy","reasons":[...]}` |
| `/readyz` | `GET`, `HEAD` | the same port | none, on the same hosts | `200 {"status":"ok"}` while ports `29300` and `29302` serve, or `503 {"status":"unhealthy","reasons":[...]}` while seadex-scout starts, stops or cannot open its store |
| `/metrics` | `GET` | the same port | none, on the same hosts. Keep the port on your network | Prometheus text format |

**What healthy means.** `/healthz` tells whether seadex-scout can do its own work. It answers `503` and one sentence for each thing that keeps it from that. Most of them are conditions, so the sentence begins with the same code that `GET /api/status`, the metrics, the log and the alert have. It names no folder and no address, because everybody who reaches the port can read it. seadex-scout looks once a minute, so a sentence comes and goes within a minute.

| Sentence | What is wrong | Until when |
| --- | --- | --- |
| `store_lost: ...` | seadex-scout started without its store, and a backup or the key file of it is still there | You have brought a backup back or set seadex-scout up anew |
| `store_gone: ...`, `store_saves_failing: ...`, `store_end_unknown: ...` | Nothing can be saved: the data folder is not in its place, the disk is full or refuses each save, or nobody knows whether a save is on the disk | The folder or the room is back. After `store_end_unknown` seadex-scout starts again by itself |
| `backup_failed: ...`, `backup_folder_gone: ...` | A backup could not be written, or its folder was not there when it was due | The next backup that works |
| `store_unreadable: ...` | The store cannot be opened | seadex-scout may read and write its files again, or a start finds room on the disk again. Else you have taken a backup back, or reset the store |
| `accounts_unavailable: ...` | Nobody can sign in. The checks and the feed go on, and nothing is deleted by its age | The file of the accounts is back |
| `key_file_missing: ...`, `key_file_foreign: ...`, `key_file_older: ...`, `key_file_unusable: ...` | The key file does not open what is stored | A start that finds the right file, or a new one that `admin new-key` made |
| `deadline_passed: ...` | No check has finished for three quick-check intervals, and at least 3 hours, or for 27 hours after the last full check when that comes first. With `trigger_only` set in Checks, it is 27 hours after the last full check. It counts anew from each start, and once saves work again after nothing could be saved | A check finishes |
| `the pass executor has stopped finishing passes` | No check has finished for 27 hours, the daily full check plus 3 hours for a slow one, whatever the cadence. A check that failed counts as finished, and a cancelled or interrupted one does not | A check finishes |
| `the watch of Sonarr has stopped`, `the watch of Radarr has stopped` | The look at that app each minute made no progress for 3 minutes, a minute plus the 2 minutes that one call may take. An app that does not answer is not a fault of seadex-scout | It moves again |
| `the feed watch loop has stopped` | The loop that judges the indexer and looks for everything in this table made no progress for 2 minutes and a half. A quiet indexer is not a fault | It moves again |
| `the store care loop has stopped` | The hourly care of the store did not come for more than an hour | It moves again |
| `the loop that looks after the closed store has stopped` | The store cannot be opened, and the look each minute made no progress for 4 minutes | It moves again |
| `seadex-scout's health check has stopped updating` | The part that keeps the health status stopped, so none of the other answers can be trusted | A restart |
| `seadex-scout is starting or stopping` | It starts, until it has looked at all of the above once and up to 5 seconds more. It stops, and the port of the web UI drains. Its own port closes last, so a new probe then fails to connect | The start is over |

A loop that stopped is in the log too: `health.loop.stalled` at `warn` with `loop_id` set to `passes`, `watch_sonarr`, `watch_radarr`, `feed`, `store_care` or `hold`, and `health.loop.resumed` at `info` when it moves again.

While the store cannot be opened, seadex-scout holds. It runs no checks, keeps the store locked and writes nothing to it, and the web UI and the indexer answer every request with one plain-text `503` naming the cause and the commands that help. It logs `store.file.open_failed` at `error` on start and every 10 minutes, with the newest backup of the settings and findings this version can take back in `newest_backup`, or `none`. `reason` in that line and in the condition `store_unreadable` at `GET /api/status` says why, and `detail` what helps:

- `full` and `read_only`: make room on the disk, or mount the folder so that it can be written, then start the container again.
- `no_access`: seadex-scout may not read or write its files, such as after root has copied them. The commands in `detail` give them to its user with the rights it needs. seadex-scout looks each minute and goes on by itself, without a restart.
- `newer`: a newer version of seadex-scout wrote the store. Start that version again, or go back with `store back`, which sets aside what was saved since the update.
- `next_start`: the store could not be read for a moment and has missed an update. Start the container again.
- `log_alone` and `log_missing`: the file of the store or the log beside it is gone. Put back the very one that was there, and never one from an older copy. Without it a backup helps.
- `copied`: the file is a copy of one that was in use. `store confirm seadex-scout` takes it when its log lies beside it. Else a backup helps.
- `damaged` and `missing`: a backup helps.
- `other`: `error_type` says what it is. With the container stopped, `store check` says what helps.

The README's [Backups](../README.md#backups) section has each command as you type it with the container stopped.

A damaged store that still opens, a store near its limit, a late backup and every other condition leave the container healthy.

Sonarr, Radarr, SeaDex, AniList or the anime ID map being unreachable never makes seadex-scout unhealthy. It shows on `seadex_scout_condition` and in the web UI instead.

A port another program holds stops the start. seadex-scout retries it for 5 seconds, then logs `app.start.failed` at `error` and exits with status `1`. The container's restart policy starts it again, so the clash shows as a restart loop with that line. Two of `LISTEN_ADDR`, `PLAIN_LISTEN_ADDR` and `OPS_LISTEN_ADDR` on one port stop the start the same way. `fix` in that line names the variable of the port.

**Docker health.** The image checks itself every 30 seconds with `seadex-scout health`, which asks `/healthz` on the port in `OPS_LISTEN_ADDR`, `127.0.0.1:29301` by default, inside the container and needs no shell. It fails on a `503`, on no answer within 5 seconds, or when nothing listens. Docker marks the container unhealthy after 3 failures, and allows 15 seconds after a start. Docker's health status notifies nobody on its own, and Docker does not restart an unhealthy container.

Traefik's Docker provider sends nobody to a container that is unhealthy. While seadex-scout is red, open it by its own port to see what is wrong.

**Who is told.**

| You run | A dead app | A wedged app |
| --- | --- | --- |
| Prometheus with these rules | `SeadexScoutDown` | `SeadexScoutScanStalled`, and `/healthz` turns `503` once a work loop stops |
| Loki with the log rules | `SeadexScoutScanStalled` after 3 hours, or sooner an uptime prober on `/healthz` | the same |
| Docker or Unraid only | an uptime prober on `/healthz`, or something that watches Docker health | the same |

**Probing from outside.** Check `GET http://<host>:29301/healthz` and pass on status 200 only. Do not match the body. Use a 5-second timeout, check every 60 seconds, alert after 3 failures, and wait 15 seconds after a first start. Address seadex-scout by an IP address or one of [the names for monitoring](hardening.md#the-names-of-seadex-scout), or it refuses the probe with `403`. The monitoring guide's [Knowing that an app is alive](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#knowing-that-an-app-is-alive) shows a probe for the starting stack.
