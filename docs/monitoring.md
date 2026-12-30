# Monitoring and alerts

This page describes what seadex-scout logs, how its health check works, and the Loki alert rules it ships. Read it when you want alerts on findings or on a stalled app.

## Log lines

seadex-scout has no metrics endpoint. Its only output is its log, written as JSON to standard output. It opens no network port unless you configure the [indexer](torznab-indexer.md), which listens on the fixed port `9118`.

A finding is one line at `warn` with `msg="better release available"`. It carries the title, the AniList ID, the current and recommended groups, and the release's classification. It also carries one link per source you can get it from, as `nyaa_url`, `public_url` with `public_tracker`, or `ab_url` with `ab_tracker`, so an alert can show a clickable link straight from the labels. [`alerts/logql.yaml`](../alerts/logql.yaml) names the attributes it groups by. A `better_release` finding also carries `current_tier`. It is `alt` when SeaDex lists the release you have without recommending it, and `unlisted` when SeaDex does not list it at all. `matched_by` says what told seadex-scout which release that is, `size` for the exact file sizes and `group` for the group's name. With `size`, `current_group` and `recommended_group` can be the same group, because SeaDex prefers another release by it. [Which release you have](how-it-works.md#which-release-you-have) explains both.

Every finding line also carries `alt_groups`, the groups SeaDex lists only as alts for that entry, lower-cased and joined with commas. AnimeBytes alts are left out when `animebytes` is off. It is empty when the entry has no alt, or when each alt is by a group that also has a best release.

A newer revision of a group you already hold logs the same `warn` message with `status=newer_revision`, `current_revision` and `recommended_revision`, such as `v1` and `v2`. Its `seadex_tags` value starts with `newer-revision`, so existing better-release alert rules fire on it too.

Informational cases log at `info`. Their statuses are `incomplete`, `theoretical_best`, `mixed_group_manual` and `unverifiable`.

Every pass ends with a completion line. A healthy pass logs `tick complete` or `cycle complete`. A pass that ran but could not compare logs `tick degraded` or `cycle degraded` at `warn`, with a `reason`, when an upstream outage or a safety check skipped the comparison. Every full pass also logs `reconcile complete`. Report mode logs one `report item` line per report row. An entry with a file in both Sonarr and Radarr has a row for each copy, so it logs two.

Each full pass and each report run logs one `info` line, `sonarr series uses a non-aired episode order; seadex-scout does not compare it`, for each Sonarr series that `arr_tags` includes and that is set to another episode order than TheTVDB's aired one. It names the series in `series` and `id`, the order in `order` and its Sonarr type in `order_type`. seadex-scout does not compare such a series, as [The report](how-it-works.md#the-report) explains. Set the series back to the aired order in Sonarr to have it compared again.

When the library read was partial, `cycle degraded` has `reason=partial-walk` and `failed_items`, the number of SeaDex entries matched to an item that could not be read. An entry both Sonarr and Radarr hold counts once for each.
Every full pass whose library read was complete also logs one `library summary` line. It carries the report's counts per verdict, `anime_items`, `items_with_entry`, `items_all_best` and `items_all_best_or_alt`. `items_all_best_or_alt` counts the anime where every season, film or special you have that seadex-scout compares is SeaDex's best or an alt, so it includes `items_all_best`. Report mode logs the same item counts on its `report summary` line. The two messages differ, so a count never adds a report run to a daily pass. The [log contract](#log-contract) lists the stable attributes of each message.

A finding is logged again on every pass for as long as it is true, so an alert keeps firing until you upgrade the release. It stops when a later pass no longer finds it.

Every line a pass logs about the findings carries `pass_id`, the start of that pass in Unix milliseconds. Every finding line also carries `first_seen`, when seadex-scout first saw the finding since it started. A `better release available` line also carries `rank_alt` and `rank_none`, its place in the upgrades list with Optional upgrades on Hide and on Show, where 0 means that view leaves it out. It carries `recommended_bytes` and `size_change_bytes` when each is known. The two manual-review messages carry `rank_check`.

After the findings, each pass logs one `upgrade sizes` line per view, with `hidden_tier` set to `alt` or `none`, carrying the number of upgrades in `upgrades`. Then `findings reported` with its `manual_review` count closes the pass. An upgrade that enters the list logs `upgrade found`, and one that leaves it logs `upgrade resolved`. On the first pass after a start, every `upgrade found` line carries `after_start=true`.

A problem that lasts, such as SeaDex being unreachable, logs an `error` line with a `condition` attribute on every pass until it clears. It saves these problems in its state, so a restart does not clear an alert that is still true.

## Health

The image's Docker `HEALTHCHECK` runs the `seadex-scout health` subcommand. It reads a marker file at `/tmp/.healthy`, so it needs no shell and no port. Each completed pass refreshes the marker, and the marker reflects whether the last read of your Sonarr or Radarr library worked.

A failed library read marks the container unhealthy, because a restart or a config fix can recover it. A SeaDex, mapping or AniList outage keeps the container healthy, because a restart cannot fix an outage somewhere else, and the existing findings stay in place.

A library read can fail on a cause that clears by itself, for example Sonarr or Radarr refusing connections while it starts, a request that timed out, a 503 answer, or Sonarr answering as another version after an upgrade. After such a failed read, the full check reads that app again after 15 seconds, then after 30 seconds, 1 minute, 2 minutes and 4 minutes. Sonarr and Radarr share these waits, so they add up to 7 minutes 45 seconds at most, plus the time the reads take.

Each time the full check schedules another try, it logs `library walk failed; retrying` at `warn`, with the `arr` that failed, `retry_in` and `cause`. `cause` says in one word why Sonarr or Radarr did not answer, such as `refused`, `dns` or `timeout`, and `unknown` for anything else. The container keeps its health while the tries run. If the last try fails too, the full check ends and marks the container unhealthy. A read refused for another reason, such as a wrong `api_key`, marks it unhealthy at once.

If only a few episode-file reads fail, the read does not fail and is not tried again. The pass keeps those series as they were, as the `partial-walk` reason describes. A pass that the `poll` subcommand runs reads the library once, because the scheduler that runs it decides when the next pass runs. The same holds with `poll_interval: off`.

The container also turns unhealthy when no pass finishes within three poll intervals, and never sooner than 3 hours. The log then says `no cycle has completed within the health lease; marking unhealthy`. With `poll_interval: off` this check is off, because an outside scheduler runs the passes.

## Dashboard

`grafana-dashboard.json` needs Grafana 13.2 or newer and reads Loki only. Every release attaches it to its GitHub Release, with a `.sha256` file and a signature. The same file is published as `ghcr.io/cplieger/seadex-scout/dashboard:<version>`, with the artifact type `application/vnd.grafana.dashboard.v2+json`. [Importing an app's dashboard](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#importing-an-apps-dashboard) shows how to load it. The file sets `metadata.name` to `seadex-scout`, which Grafana uses as the dashboard UID, so importing a newer copy and choosing **Import (Overwrite)** updates it in place.

On Grafana 13.1 or older, use the `grafana-dashboard.json` of release [v2.12.1](https://github.com/cplieger/seadex-scout/releases/tag/v2.12.1), the last one in the older dashboard format. That file gets no further changes, so you maintain it yourself.

The dashboard has three variables at the top. **Data source** picks your Loki data source. **Container** is the value of the `container` label your log collector puts on seadex-scout's lines, `seadex-scout` by default.

**Optional upgrades** decides whether the upgrades list shows upgrades where you already have a SeaDex alt. **Hide** is the default and leaves them out. Pick **Show** to see them too. The Upgrades count at the top follows the same setting, so the count matches the list.

The dashboard has two tabs:

- Overview shows the number of upgrades and the number of findings to check by hand, one above the other. Beside them, Library overview counts SeaDex entries by what you have, one per season, film or special SeaDex lists. An entry with a file in both Sonarr and Radarr counts once per copy. Below them, Upgrades available and Check by hand list the upgrades and the findings. Above them, a tile appears only while something needs a look, as [Attention tiles](#attention-tiles) describes.
- Scout health lists the errors logged in the selected time range. It also shows how long the daily full check takes, the checks that ran degraded, and how Sonarr and Radarr use the Torznab feed.

Three Library overview bars need a word. Season not found means no files sit where the entry maps. They are missing, or Sonarr files that season elsewhere, such as under TVDB's specials. Untagged release means your file or SeaDex's release names no group, so seadex-scout cannot compare them. When neither names a group, the two count as the same release.

Episode not known means a film or special in Sonarr's specials that seadex-scout does not compare. The anime ID map does not tie it to an episode Sonarr lists, or Sonarr's specials could not be read. seadex-scout still offers it in the feed. A film or special the map places is counted like a season. Each `cycle complete` line counts the series whose specials could not be read as `specials_unread`. A count that stays above 0 means Sonarr keeps failing that read, and those films and specials keep their last findings.

In the upgrades list, You have, SeaDex best and SeaDex alt name the release groups. On a newer version they also show the version, such as `smol v1` against `smol v2`. SeaDex alt shows `-` when SeaDex lists no alt, or only alts by a group that also has a best release.

Each title opens the series or film in Sonarr or Radarr, and SeaDex best opens the show's entry on seadex.moe. The Nyaa, AnimeBytes and Other columns open the recommended release on that site. A column shows only when some upgrade has a link there, so AnimeBytes shows only when you turn AnimeBytes on.

The Why column says what kind of upgrade it is. `v2 available` is a fixed version of the group you have. `SeaDex alt` means you have an alt and SeaDex's best is the upgrade. `Neither best nor alt` means SeaDex lists your group as neither its best nor an alt.

Upgrades available and Check by hand show the newest check only, up to 200 upgrades and 100 findings, while the counts above them count every one. Upgrades come first when they are a newer version of a group you have, then by size change, from most added to most freed. First seen is when seadex-scout first saw the upgrade since it started, so it resets when the container restarts.

### Attention tiles

The top of the Overview stays empty while seadex-scout runs well. Each tile below appears only while its condition holds, and reads the same lines as the alert rule it names:

| Tile | Appears when | Alert rule |
| --- | --- | --- |
| Last check | no check of any kind has finished or started in 3 hours | `SeadexScoutScanStalled` |
| Last full check | no daily full check has finished in 72 hours | `SeadexScoutReconcileStalled` |
| Errors in 7 days | seadex-scout logged an error you can fix in the selected time range | `SeadexScoutCycleError` |
| Library problem | Sonarr or Radarr keeps returning a much smaller or incomplete library | `SeadexScoutLibraryDegraded` |
| AnimeBytes feed | the last feed update held AnimeBytes releases back because `indexer.ab_passkey` is not set | none |
| Upstream outage | SeaDex, AniList or the anime ID map keeps failing, which needs nothing from you | `SeadexScoutUpstreamUnavailable` |

Library problem and Upstream outage name one app or service. When several have the problem at once, the tile names the one logged most, or any one of them when they are logged as often, and Errors logged on the Scout health tab lists them all.

The Errors tile names the length of the time range you pick, such as Errors in 7 days or Errors in 24 hours. The length is worked out from seadex-scout's own log lines, so the title says Errors in the range while it loads, when seadex-scout logged nothing in the range, and when Loki cannot answer on the first load. If Loki stops answering after a title has named a length, Grafana keeps that length until Loki answers again, while every panel shows the query error. The Errors logged and Degraded checks tables on the Scout health tab name it the same way. The Errors tile counts every error with no named problem in that range, so one error keeps the tile up until it leaves the range, while its alert resolves an hour after the error. Library problem and Upstream outage show a problem only while it was logged in the last hour, as their alerts do. Whatever range you pick, Last check and Last full check look back over their alert's own window, and AnimeBytes feed reads the last feed update. On the Scout health tab, Errors logged names each error in the time range, a past problem included.

A tile also hides when its query fails. If your Loki data source is down, every attention tile stays hidden, and the panels that are always shown, Upgrades, To check by hand, Library overview, Upgrades available and Check by hand, show the query error instead.

### Upgrade sizes

Size is what the upgrade downloads, and Size change is how much your library grows when you take it, negative when it frees space. A `-` means the size is unknown. Sort the Upgrades available table by either column to see the largest downloads or changes first.

The download is one set of torrents. A season pack, or a release whose files name no episode, is that torrent alone. A single episode stands for every single episode of the same release, which is the same group, tracker, resolution, codec, kind and dual audio, one torrent per episode. Each torrent counts at its full size, extras and samples included.

The size it replaces is the files of yours that download covers whole. A file holding two episodes is replaced only when the download brings both. A film replaces its one file. A file Sonarr does not link to an episode, for example one part of an episode split across two files, is not counted, because a Sonarr upgrade does not replace it. seadex-scout reads which file holds each episode from Sonarr once a day, during the full check.

A size stays unknown in these cases, among others:

- The release mixes a pack with single episodes, two torrents name the same episode, or a file names no episode.
- A torrent has no size or has neither an info hash nor a link, or two torrents of one download share an info hash or a link.
- Sonarr's episode list for the series could not be read, marks a file without saying which, or names a file its file list lacks, as when a file is imported, an upgrade included, after the file list was read. Or a file names an episode of another season.
- A covered episode has no file, or Sonarr or Radarr reports a file without its size.
- An absolute episode number is carried by no episode of the series, by several, or by one in another season.
- The download covers none of your files whole.
- The entry covers your whole series rather than one season, or another SeaDex entry maps the same season.
- A newer revision is listed only on a release you cannot get, such as one on AnimeBytes with `animebytes` off.
- The entry is a film or special filed in Sonarr's specials. Its copy in Radarr, if you have one, replaces its one file like any film.

Library overview shows the SeaDex view, like the report. Your remux and dual-audio filters are not applied, so their numbers can disagree with Upgrades available.

These numbers come from the `library summary` line each full daily check logs, so they lag by up to a day. A full check whose library read was incomplete logs no summary. They then keep the previous summary until it is 26 hours old and are empty after that, until a complete check logs a new one.

With `poll_interval: off`, each check runs in a `docker exec` child whose lines never reach the container log. The Last check and Last full check tiles then show, and the dashboard stays mostly empty.

## Alerting

seadex-scout reports its findings and its own state through its log. Load the rules in [`alerts/logql.yaml`](../alerts/logql.yaml) into Loki's ruler, as [Loading an app's alert rules](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#loading-an-apps-alert-rules) shows. The rules cover:

| Alert | Fires when | Severity |
| --- | --- | --- |
| `SeadexScoutCycleError` | a run logs an error that is not a lasting upstream or library problem, such as a failed Sonarr or Radarr library read | warning |
| `SeadexScoutUpstreamUnavailable` | SeaDex, AniList or the anime ID map has been failing for hours, and the existing findings are kept until it recovers | warning |
| `SeadexScoutLibraryDegraded` | Sonarr or Radarr keeps returning a much smaller or incomplete library | warning |
| `SeadexScoutScanStalled` | no `tick` or `cycle` completion line and no `reconcile started` in 3h, so the check loop has stopped | warning |
| `SeadexScoutReconcileStalled` | no `reconcile complete` in 72h, so the daily full pass has stopped while quick checks keep the other stall rule quiet | warning |
| `SeadexScoutBetterReleaseFound` | SeaDex recommends a better release than the one on disk, or a newer revision of the group on disk | info |
| `SeadexScoutMixedGroupManual` | the files on disk span more than one release group, so the app cannot say which one you have | info |
| `SeadexScoutReportWritten` | a report run wrote its Markdown and JSON report pair | info |

Route `SeadexScoutUpstreamUnavailable` and `SeadexScoutLibraryDegraded` to a receiver that sends resolved notifications, with a `repeat_interval` longer than an outage lasts. Each outage then sends one message when it starts and one when it ends. [Notes on each alert](#notes-on-each-alert) explains the routing for every rule.

The rules assume the default `log.level: info` and the JSON log format. Six of the messages they match log at `info`. They are `tick complete`, `cycle complete`, `reconcile started`, `reconcile complete`, `report written` and `series spans multiple release groups, manual review`. At `warn`, the report rule and the mixed-group rule never fire. Both stall rules then fire all the time on a healthy app, because only the `degraded` completion lines still log.

Drop those four rules before you raise the level, and expect the dashboard to stay mostly empty. For `log.format: text`, replace each `| json` stage with `| logfmt`, which reads the same fields from the text format.

The stall window assumes a `poll_interval` of 1h or less, and the default is 15m. For a longer interval, widen the window to at least three times the interval. The error rule and the two lasting-problem rules use a 1h window, which assumes a `poll_interval` of 20m or less. Above that, widen their windows to at least three times the interval too.

With `poll_interval: off`, each check runs as a `docker exec` child, so its lines never reach the container's log. The count rules then see nothing and both stall rules fire. Drop them and alert on your scheduler's job result instead, or point their selector at your runner's log stream if your collector ships it. The stall rules also fire for a container in `mode: report`, which runs no check loop. A report is visible to these rules only when it runs as the container's command, with `mode: report`.

Thresholds and the `severity` labels are starting points. Change the `container` selector to the label your log collector sets, such as `job` or `service`. Route by whatever labels your Alertmanager uses.

### Log contract

The messages in this table are the log contract. The rules in [`alerts/logql.yaml`](../alerts/logql.yaml) and the dashboard match only these messages. The last column names the attributes that are stable on each message, and `msg` and `level` are stable on every line. A listed message is not renamed or retyped without a matching change to this table.

| Message | Logged when | Stable attributes |
| --- | --- | --- |
| `level=ERROR`, no `condition` | a one-off or local fault. `SeadexScoutCycleError` keys on the level and the missing attribute, not on a message | |
| `level=ERROR` with `condition` | a lasting problem, on every pass while it holds, by the escalated line or by `degraded condition still standing` | `condition`, `arr` |
| `better release available` | a better release, or a newer revision of the group on disk with `status=newer_revision`. The two byte sizes are present only when known | `title`, `alert_title`, `al_id`, `arr`, `arr_url`, `season`, `status`, `current_group`, `matched_by`, `current_tier`, `recommended_group`, `alert_recommended_group`, `seadex_tags`, `info_hash`, `resolution`, `kind`, `tracker`, `release_url`, `nyaa_url`, `public_url`, `public_tracker`, `ab_url`, `ab_tracker`, `current_revision`, `recommended_revision`, `alt_groups`, `episodes`, `pass_id`, `first_seen`, `rank_alt`, `rank_none`, `recommended_bytes`, `size_change_bytes` |
| `series spans multiple release groups, manual review` | the files on disk span more than one release group | `title`, `alert_title`, `al_id`, `arr`, `arr_url`, `season`, `status`, `current_group`, `matched_by`, `recommended_group`, `alert_recommended_group`, `seadex_tags`, `alt_groups`, `episodes`, `pass_id`, `first_seen`, `rank_check` |
| `release group unverifiable, manual review` | an untagged release left a comparison undecided | `title`, `alert_title`, `al_id`, `arr`, `arr_url`, `season`, `status`, `current_group`, `matched_by`, `recommended_group`, `alert_recommended_group`, `seadex_tags`, `alt_groups`, `episodes`, `pass_id`, `first_seen`, `rank_check` |
| `findings reported` | the last line of each pass of the findings. `manual_review` counts the two manual-review messages, and `rank_check` numbers them | `pass_id`, `emitted`, `manual_review` |
| `upgrade sizes` | once per pass and `hidden_tier` (`alt` or `none`), with the number of upgrades that view shows | `pass_id`, `hidden_tier`, `upgrades` |
| `upgrade found` | an upgrade entered the list, with `after_start=true` on the first pass after a start | `pass_id`, `after_start`, `title`, `al_id`, `arr`, `arr_url`, `season`, `status`, `current_tier`, `current_group`, `recommended_group` |
| `upgrade resolved` | an upgrade left the list | `pass_id`, `after_start`, `title`, `al_id`, `arr`, `arr_url`, `season`, `status`, `current_tier`, `current_group`, `recommended_group` |
| `report written` | a report was written, and `anime` is the number of rows it holds | `anime` |
| `cycle complete` | a full pass compared, matched by `SeadexScoutScanStalled` | `duration`, `library_items`, `findings`, `specials_unread` |
| `cycle degraded` | a full pass ran but could not compare, matched by `SeadexScoutScanStalled` | `reason`, `duration`, `library_items`, `findings`, `specials_unread` |
| `the files of a listed title changed; running the full pass early` | an import or a deletion in Sonarr or Radarr brought the next full pass forward | `arr`, `id` |
| `import history could not be read; each check tries again` | at `warn`, once when Sonarr or Radarr stops answering the quick checks. The rest of the check runs as usual | `arr`, `error`, `cause` |
| `tick complete` | a quick check compared, matched by `SeadexScoutScanStalled` | |
| `tick degraded` | a quick check ran but could not compare, matched by `SeadexScoutScanStalled` | `reason` |
| `reconcile started` | a full pass started, also matched by `SeadexScoutScanStalled` | |
| `reconcile complete` | a full pass finished, matched by `SeadexScoutReconcileStalled` | |
| `sonarr API unsupported` | at startup, at `error`, when the server answers but seadex-scout cannot read its API. seadex-scout still starts, and every full pass fails its library read with the same error until you fix it. The `error` text names the cause. When it names `/api/v5` or `X-Application-Version`, let that path or header through your reverse proxy. When it says a web page answered, fix the base path in the URL. When it says the JSON is cut or malformed, look at the server or the proxy in front of it. When it names another application, point the URL at Sonarr or Radarr. When it says the version is not supported, run Sonarr 4 or Sonarr 5. When it says the API is not implemented, update seadex-scout | `error` |
| `radarr API unsupported` | the same, for Radarr | `error` |
| `indexer request` | one Torznab request from an arr or Prowlarr. `feed=true` marks a request with no search query: an RSS poll or an indexer test. `t` is the Torznab function, `returned` the items sent back and `curated` the SeaDex-curated items among them | `scope`, `feed`, `t`, `curated`, `returned` |
| `indexer feed snapshot written` | the feed was rebuilt, by the full pass when `scope=full` and by a quick check when `scope=quick`. `journal_new` counts the releases newly added to the RSS feed | `journal_new`, `scope`, `nyaa_feed`, `ab_feed`, `ab_releases_skipped` |
| `library summary` | each full pass whose library read was complete, with the daily library counts | `rows`, `have_best`, `have_alt`, `have_older_revision`, `have_unlisted`, `no_file`, `unverified`, `unattributed`, `withheld`, `not_on_seadex`, `anime_items`, `items_with_entry`, `items_all_best`, `items_all_best_or_alt` |

`SeadexScoutScanStalled` matches `(cycle|tick) (complete|degraded)`, and `duration` is a Go duration string. A gated `cycle degraded` line carries no `duration`, `library_items`, `findings` or `specials_unread`.

The `condition` values are `seadex-unreachable`, `seadex-window-oversize`, `seadex-catalogue-fetch-failing`, `anilist-lookups-failing`, `mapping-refresh-rejected`, `library-walk-shrunk` and `library-walk-partial`. Only `library-walk-shrunk` also carries `arr`.

The `reason` values on `cycle degraded` are `library-shrunk`, `partial-walk`, `anilist-degraded`, `mapping-stale`, `tags-emptied-side`, `walk-failed`, `mapping-unusable`, `seadex-fetch-failed` and `seadex-zero-entries`. On `tick degraded` they are `awaiting-first-reconcile`, `probe-failed`, `window-fetch-failed`, `window-oversize` and `mapping-unusable`.

Every other message and attribute seadex-scout logs is diagnostic. It may be reworded, change level or change type in any release. If you build a rule or a dashboard on one, keep your own copy of the text, because it may not survive an upgrade.

### Notes on each alert

#### `SeadexScoutCycleError`

This rule covers every `ERROR` line without a `condition` attribute. The usual cause is a failed read of the Sonarr or Radarr library, logged as `library walk failed`. Findings stop updating, and the container is marked unhealthy until a read works again. Check the arr `url` and `api_key`, that the arr is running, and that the `/config` volume is writable.

A single transient Sonarr error during a read, such as a 503, is retried and does not fail it. A read that keeps failing on a cause that can clear by itself is tried again before the error, with the waits [Health](#health) describes. A read also fails when Sonarr answers as another version partway through it, after an upgrade (a minor one included) or with the url pointed at another Sonarr. Its `error` names both versions, and such a read is tried again the same way.

The other causes are also fixed on your side. The Torznab feed may have failed to start or crashed, for example because port `9118` is in use. Prowlarr may have rejected `indexer.prowlarr_api_key` or a Torznab URL. `state.json`, `overrides.json` or the health marker in `/tmp` may not be readable or writable.

A recovered crash, logged as `panicked`, is a bug in seadex-scout. Restart the container and report it with the log line. A check loop that stalled or could not take its lock in `/config` usually clears with a restart. Report it if it comes back.

A lasting problem carries a `condition` attribute and fires `SeadexScoutUpstreamUnavailable` or `SeadexScoutLibraryDegraded` instead, so an upstream outage never fires this rule once per pass. Three cases log at `warn` and do not reach this rule either. They are a run interrupted by shutdown, a state save skipped to keep data it could not classify, and a report skipped because another report holds the lock.

The 1h window is longer than the 15 minutes between two passes at the default `poll_interval`. A fault that repeats on every pass stays one firing alert, and a one-off error clears an hour later. Your Alertmanager's `repeat_interval` decides how often a firing alert is sent again. Clearing only means the error stopped repeating, not that something fixed it. Route this rule to a receiver with `send_resolved: false`.

#### `SeadexScoutUpstreamUnavailable` and `SeadexScoutLibraryDegraded`

Both rules watch a lasting state. While a problem holds, seadex-scout logs an `ERROR` line naming it in a `condition` attribute on every pass. A pass that checks the upstream logs the escalated diagnostic, and every other pass logs `degraded condition still standing`. The alert stays firing for the whole outage and resolves within an hour of recovery. seadex-scout saves its lasting problems in `state.json` and states each one again when it starts, so a restart during an outage keeps the alert firing.

Route both to a receiver with `send_resolved: true`, so the resolved message tells you the problem is over. Alertmanager also sends a firing alert again every `repeat_interval`, 4h by default. For one message per outage, set a `repeat_interval` longer than an outage lasts. Keep it below the notification-log retention that the `SeadexScoutBetterReleaseFound` notes describe.

Loki's ruler does not support `keep_firing_for`. Its rule definition has no such field, so the key parses and the value is discarded. The 1h lookback alone holds the alert between two log lines, and it covers four passes at the default 15-minute `poll_interval`. With `poll_interval: off`, each `poll` run is one pass, so make the window at least three times your scheduler's interval. A `poll` run started with `docker exec` logs to the exec session, so point the selector at the stream that carries its output.

`SeadexScoutUpstreamUnavailable` groups by `condition` only. Every other attribute on these lines, such as the streak count or the error text, changes between passes. Grouping by one would open a new alert on every pass. `SeadexScoutLibraryDegraded` adds `arr`, because a shrunken library is judged per arr. Each arr is then its own alert, and one arr recovering resolves only its own.

Each condition of `SeadexScoutUpstreamUnavailable` has more detail than its message holds:

- `seadex-unreachable` keeps your findings, and the Torznab feed keeps serving what it already has. Neither picks up anything new until SeaDex answers again. The alert then resolves within an hour.
- `seadex-catalogue-fetch-failing` also stops your library being checked against the whole catalogue. If SeaDex is unreachable at the same time, this is the same outage. The alert resolves after the next daily pass that downloads the catalogue, up to a day after SeaDex comes back.
- `seadex-window-oversize` means that for about 2 hours, SeaDex has reported more changes in the last 48 hours than the quick check downloads at once. Until it clears, only the daily full pass picks up changes. It usually follows a large edit at SeaDex, and a container clock running behind has the same effect.
- `anilist-lookups-failing` concerns title lookups at `graphql.anilist.co`. Anime matched by ID are not affected. The alert resolves after a daily pass whose lookups succeed.
- `mapping-refresh-rejected` concerns the anime ID map, the animap file on GitHub. Matching continues on slightly older ID data, and on a first start with no saved copy, nothing is compared until an update is accepted. After you remove `state.json`, the next start rebuilds the caches, which can take about half an hour. The alert resolves once an update is accepted. A newer `animap.json` format that your version of seadex-scout cannot read, a file that does not match its published checksum, a release GitHub Actions did not publish in animap's repository, or a download GitHub moves to a server seadex-scout does not follow, is refused the same way. While seadex-scout has a usable saved copy, it does not download a refused file again as long as that file is the latest release. A new version of seadex-scout downloads it once more at its next check, and the alert resolves if that version accepts it. A GitHub address that keeps answering with an error such as 404 also counts toward the alert, and seadex-scout asks again at every check.

Each condition of `SeadexScoutLibraryDegraded` works like this:

- `library-walk-shrunk` means the arr returned less than half the series or movies it returned before. seadex-scout treats that as a fault and keeps comparing against its previous copy of that library. To accept a smaller library now, remove `state.json` from the `/config` volume and restart. Otherwise seadex-scout accepts it after 6 daily passes in a row, and the findings for the missing items and the alert then resolve.
- `library-walk-partial` keeps the existing findings of the affected series without refreshing them. The `sonarr episode fetch` lines in the log name those series.

#### `SeadexScoutScanStalled`

This rule is a deadman for the check loop in built-in mode. Every loop iteration ends with a line. `tick complete` closes a quick pass over recent changes, including one with nothing to do, and `cycle complete` closes a full pass. `tick degraded` and `cycle degraded` close a pass that a failed arr read, an upstream outage or a safety check stopped short. `reconcile started` marks the start of a full pass.

The rule counts the degraded lines too, so a long arr or upstream outage does not read as a dead loop. A restart would not fix an outage anyway. The failed read fires `SeadexScoutCycleError`, and an outage fires `SeadexScoutUpstreamUnavailable` after about 2 hours.

The rule matches `reconcile started` because every other line it matches marks the end of a pass. Without it, the rule would see nothing between a container start and the end of the first full pass. A slow cold pass could then fire it. A cold full pass takes about 25 minutes and has taken up to 2 hours. A pass that starts and never finishes still fires the rule.

The 3h window is the same allowance the health check gives a cold pass, so the two checks agree on what is healthy. At the default 15m interval, the container turns unhealthy at 3h too. If something restarts unhealthy containers, this rule firing soon after means the restart did not help. Route it to a receiver with `send_resolved: true`, so you are told when the loop recovers.

The rule cannot tell why the log went quiet. A stopped or renamed container, or a log pipeline that stopped shipping, fires it too.

#### `SeadexScoutReconcileStalled`

This rule watches the daily full pass alone. Most loop iterations are quick checks over a bounded window of recent SeaDex changes, and their `tick complete` lines keep the stall rule satisfied. That window cannot see a deletion, a de-curation, an in-place torrent edit, the other entries that share a torrent, an outage longer than the window, or a clock wrong by more than it. The full pass catches all of these. It also refreshes the copy of your Sonarr and Radarr libraries that quick checks compare against, so while it is stopped, a release you already upgraded keeps being reported.

The full pass runs every 24h over the whole catalogue and the whole arr library, and it rebuilds the whole feed and search index. It logs `reconcile complete` even when it ends degraded, because it still did all of that work, and the `cycle degraded` line beside it carries the quality signal. No `reconcile complete` in 72h means the full pass keeps failing or the loop's schedule is wrong. The 72h window is three reconcile intervals, so two missed passes are tolerated and a third fires the rule. The `poll_interval: off` caveat of the stall rule applies here too.

#### `SeadexScoutBetterReleaseFound`

This rule is an announcement and the app's activity signal. Keep it at `info` or drop it, because it does not need to page anyone. seadex-scout logs every open finding again on every pass, so the alert stays firing until you upgrade the release or add the show to `filters.ignore`. A notification lost on its way to your receiver is therefore sent at the next evaluation. Keep `send_resolved: false`, because a resolved message after you download the release tells you nothing new.

Each alert names one title with clickable links, because the rule groups by the finding's labels. `nyaa_url` only ever holds a Nyaa link. A public release from another tracker, such as AnimeTosho or RuTracker, arrives as `public_url` named by `public_tracker`, so a finding carries one public link at most. `ab_url` holds an AnimeBytes link, or a link that might be one, because a doubtful link is treated as private. `ab_tracker` names the link's own tracker, so a link labelled AnimeBytes whose URL is a public tracker page shows under that tracker's name.

A film or special that TVDB files under a series' specials alerts like a season once the map says which special episodes it is. Its line carries the series title, `season` 0 and `episodes`, such as `S00E09-E10`. The rules group by `al_id`, so each film or special is its own alert.

When only some episodes of a season could be better, the line names them in `episodes`, such as `S01E01-E13`, and `current_group` is the group of their files. The alert names the season. [Which release you have](how-it-works.md#which-release-you-have) explains when that happens.

`info_hash` is in the grouping so that a new encode by the same group is a new announcement. A release only on a private tracker publishes no info hash, so that one change cannot be told apart. `seadex_tags` covers that gap. seadex-scout builds it from the recommendation's status, kind, resolution and dual audio, such as `best · remux · 1080p · dual-audio`, so it moves only when the recommendation really changes. On an AnimeBytes-only release, a move from a 1080p encode to a 2160p remux therefore still fires a new alert.

A newer revision of the group you have shares the message, with `seadex_tags` starting `newer-revision · v2`, so it is its own announcement. The annotations can show `seadex_tags` only because it is in the grouping, since `sum by` drops every label it does not list. If a later version of seadex-scout classifies a release differently, that release is announced once more.

The 12h window must be longer than your `poll_interval`, with margin, because Loki's ruler has no `keep_firing_for`. Each pass logs every open finding again, so at the default 15m the window covers a long run of missed or silent passes. On a 3h interval it covers four. A window that is too tight makes the alert fire, resolve and fire again over a quiet stretch.

Group the route on the finding's identity, `alertname`, `al_id`, `season`, `alert_recommended_group` and `info_hash`, instead of inheriting a coarse `[alertname, severity]`. A group notification lists every alert in its group. Under a coarse grouping, one new release therefore sends every release you already handled again, unmarked.

Set a long `repeat_interval` so nothing comes back, and raise the notification-log retention with it. Alertmanager's notification log remembers that a group was notified, and its entries expire after `--data.retention`, 120h by default. On Mimir's built-in Alertmanager the flag is `-alertmanager.storage.retention`. Once an entry is gone, the still-firing alert reads as new and is sent again.

The effective repeat is therefore the shorter of `repeat_interval` and the retention. A one-year interval on a default install sends everything again every five days, and only a startup warning hints at it. The Alertmanager project describes this in [prometheus/alertmanager#2890](https://github.com/prometheus/alertmanager/issues/2890).

Not repeating has a cost, because a repeat is also a redelivery. A notification lost to an unreachable receiver, after Alertmanager's own retries, is not sent again. That is acceptable here, because the release is also in the Torznab feed, the logs and the report. If it is not acceptable for you, a monthly repeat still reads as "never" while giving a failed send another chance. A month is longer than 120h, so raise the retention for it too.

The links in the description render in Discord and Slack, so simplify the description for a plain-text receiver. The annotations use `alert_title` and `alert_recommended_group`, the markdown-safe copies of `title` and `recommended_group`. An untrusted SeaDex title then cannot become an active link or a code span, and the raw labels stay for search and grouping. Mention suppression is a setting of your receiver, such as an empty `allowed_mentions.parse` in a Discord webhook payload.

A receiver that echoes an alert's labels, for example in a footer, lists every label the rule groups by. To show only the tag line, render `seadex_tags` from your receiver's template instead.

#### `SeadexScoutMixedGroupManual`

This rule fires for a season or film whose files span more than one release group, so seadex-scout cannot name the one you have. Like a better release, it is logged again on every pass and uses the same 12h window. `arr` is in the grouping because one AniList entry can own an item in each arr. It covers a film or special in Sonarr's season 0 only when the map says which special episodes it is. seadex-scout is silent for the others on purpose, because that folder alone cannot tie a file to one entry. The `unattributed` verdict in [How seadex-scout works](how-it-works.md) explains why.

#### `SeadexScoutReportWritten`

This rule fires once per report run. It is a one-time event, so route it to a receiver with `send_resolved: false`, or it sends a resolved message that means nothing. The default selector sees a report only when it runs as the container's command, with `mode: report` or `report` as the container's argument. A report started with `docker exec` logs to the exec session, and a scheduler's `job-exec`, such as Ofelia's, keeps the output in the scheduler's own log. For those runs, point the selector at the runner's log stream or skip this rule.

The `anime` field on the `report written` line is the number of rows in the report, which the alert shows. An empty `markdown` field on that line means only the `.json` half of the pair was written. The JSON file was renamed into place, but the folder holding it could not be synced to disk. The run stopped there to keep the two files in order. The `.json` is complete, and running the report again writes a fresh pair.
