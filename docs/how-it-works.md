# How seadex-scout works

This page explains how seadex-scout checks your library, matches shows to SeaDex, builds the report and serves the indexer. Read it when you want to know why a show got a certain result.

## Checks and full passes

seadex-scout runs one full pass when it starts and every 24 hours after that, or earlier after an import. A full pass has four steps:

1. It reads the Sonarr and Radarr anime library, honouring the `arr_tags` include and exclude lists, and records each item's current release. That record holds the release group, resolution, codec, whether it is a remux or an encode, and whether it has dual audio. For each Sonarr series it also reads the episode list, one extra request per series. That list says which file holds each episode, for an upgrade's size, and which episodes each season has, for an entry that is part of a season.
2. It matches each SeaDex entry to a library item by AniList ID, through the [animap](https://github.com/cplieger/animap) ID map. Entries that do not map fall back to an AniList title match.
3. It filters SeaDex's recommended releases by your settings for remuxes, AnimeBytes and dual audio.
4. It compares the recommendation that is left with what you have, and logs a `warn` line when SeaDex has something better.

Between two full passes, a quick check runs every `poll_interval`, 15 minutes by default. It asks SeaDex what changed in the last 48 hours and compares only those entries against the library the last full pass read. The load on SeaDex therefore follows how often SeaDex changes, not how often you check. Quick checks keep the findings and the indexer fresh within minutes. The full pass catches what a 48-hour window cannot see, such as a release SeaDex removed. The 24-hour cadence is fixed and is not a setting.

A full pass also runs early after an import, so a finding goes away soon after you imported the better release. Once the last full pass is an hour old, each quick check asks Sonarr and Radarr for their history since that pass started. When a file of a title was imported or deleted, and that pass had matched the title to SeaDex, the quick check becomes a full pass. The next one then follows 24 hours later, or after another import. You set up nothing in Sonarr or Radarr for it. While Sonarr, Radarr or SeaDex does not answer, the import waits until all of them do. Three changes wait for the next full pass at its usual time: a title you added since the last one, a title you deleted, and a file that Sonarr or Radarr found on disk by itself. After a full pass that ended with a problem, no import brings the next one forward.

When the indexer is configured, each pass rebuilds it from the whole SeaDex catalogue, except a pass that leaves it as it was, as the end of this paragraph says. A full pass uses the catalogue it downloaded. A quick check uses the catalogue the last full pass downloaded, with every entry the quick checks since then fetched in its place, so a SeaDex change reaches Sonarr and Radarr at the first quick check that gets it whole. A release SeaDex removed leaves search results at the next full pass. An RSS item the feed already serves for it keeps its last title until its 14 days in the feed are over, except for a series in another episode order ([Torznab feed setup](torznab-indexer.md#series-in-another-episode-order)). A quick check leaves the indexer as it was, and logs a warning, when SeaDex did not send its changes whole in one response, or when the download of the last full pass started more than 47 hours ago. Any pass leaves it as it was when the ID map cannot be used, or when SeaDex sent no entries. Only the full pass asks Prowlarr for tracker titles.

## The report

For every anime with a SeaDex match, the report says which release you have. It also says whether that is SeaDex's best, a listed alternative, or neither.

The report has a row for each SeaDex entry in your library. Each SeaDex entry covers one AniList ID, which is one cour, movie or special. seadex-scout places the entry through the animap ID map, usually in its TVDB season. A film or special filed under a series' specials is placed on its own special episodes instead. It then compares the entry with the groups on disk there. Each row gets one of these verdicts:

| Verdict | Meaning |
| --- | --- |
| `have_best` | You have a release SeaDex marks best. |
| `have_alt` | You have a listed alternative, and SeaDex marks a different release best, which can be by the same group. |
| `have_older_revision` | You have SeaDex's best group, but an older revision, such as v1 against SeaDex's v2. The Scope cell shows both, as `revision v1, SeaDex v2`. |
| `have_unlisted` | You have a release SeaDex does not list. |
| `no_file` | Season not found. No files sit where the entry maps, because they are missing or Sonarr files that season under specials. For an entry compared on its own episodes, such as a film or special, none of those episodes has a file. |
| `unverified` | Files are present, but one side has no release group, or the files could not be read. Two untagged sides count as a match. |
| `withheld` | Not compared. With the reason `order`, Sonarr numbers the series in another episode order than TheTVDB's aired one, such as a DVD or book order, and the Notes column names it. With the reason `anilist`, Sonarr links the series to AniList entries that do not include this one, and the Notes column lists both. |
| `unattributed` | Episode not known. A film or special in Sonarr's season 0 that the animap ID map does not tie to an episode Sonarr lists. It is not compared, and neither is one whose season 0 Sonarr could not list. The groups shown are everything in season 0. The indexer still offers it, and your profile decides. |

A film or special that TVDB files under a series' specials is compared on its own special episodes when the map says which they are. The Scope cell then names them, such as `S00E09-E10`, and the report judges only the files on those episodes, as it judges a season. A film in two parts with only one on disk is judged on that part, and the Scope cell adds `missing S00E10`.

An entry that is part of a regular season is compared on its own episodes too, when the map places it there and Sonarr lists more episodes in that season. One film of a season of seven films is judged on its episode alone, with a Scope cell such as `S01E01`. When the map places the entry on the whole season, or Sonarr's episode list could not be read, the entry is compared on the season.

When only some files of a season are from a best release, the row can be about the other episodes alone, as [Which release you have](#which-release-you-have) describes. The Scope cell then names those that could be better, such as `S01E01-E13`.

An entry can sit in both apps, such as a film Radarr holds and Sonarr holds as a special, an episode or a season of its series. seadex-scout finds the Radarr copy by the entry's TMDB movie ID and the Sonarr copy by its TVDB ID. Beside a Radarr copy, a Sonarr series counts as a copy only when the map places the entry in it, so a film is never judged against the series' other files.

Each copy holding a file for the entry gets its own row, judged as if alone. A Sonarr copy holds one when a file sits where the map places the entry: its special episodes, its episodes, its season or its own seasons of the series. When only one copy holds a file, only that copy gets a row. When neither does, the entry gets one row: the Radarr copy's when it has one. With `filters.exclude_specials` on, a copy in Sonarr's season 0 is left out, and the Radarr copy is judged alone. A Sonarr copy in another episode order, or one Sonarr links to other AniList entries, gets its own `withheld` row, as it would alone.

SeaDex entries sit in TheTVDB's aired seasons, and Sonarr's API gives no way to map another episode order onto them. So seadex-scout compares a Sonarr series only while it uses the aired order, the only order Sonarr 4 offers. A series you set to another order in Sonarr 5 gets a `withheld` row for each of its entries, raises no finding, and loses the findings it had at the next full pass. Each full pass and each report run also logs one info line per such series that `arr_tags` includes, as [Monitoring](monitoring.md#log-lines) describes.

Sonarr 5 also tells seadex-scout which AniList entries a series belongs to. When the ID map places an entry on a season or on the whole series, and Sonarr links that series to AniList entries that do not include this one, the placement is not trusted. The entry gets a `withheld` row with the reason `anilist` and raises no finding. A finding it had resolves at the next full pass. If that pass could not read the series' files, it still resolves, unless the map places the entry on episodes of that season: then it waits for a pass that reads them. Films and specials are exempt, because Sonarr's list names only some of a series' films and specials, so one missing from it proves nothing. An entry placed on some episodes of a season is exempt too. A series Sonarr links to no AniList entry is compared as usual, and so is every series on Sonarr 4, which does not report them.

A trailing `not_on_seadex` section lists the library items recognized as anime, through the animap ID map, that no comparable SeaDex entry covers. It shows which of your titles have no recommendation to compare against. That includes an item whose only SeaDex entries are films or specials, because a special answers for its own episodes and not for the series. A row there means nothing comparable covers those files, which is not always the same as SeaDex never having heard of the show. A `not_on_seadex` row links only the library item, because it has no comparable SeaDex entry.

Every other row links the Sonarr or Radarr item, the SeaDex entry, and each best release.

Each run writes a timestamped pair into `report.dir`, `/config/reports` by default. `report-<UTC date+time>.md` is grouped by verdict, and `report-<UTC date+time>.json` sits beside it. The run also logs one `report item` line per row, so an entry with a file in both Sonarr and Radarr logs two. Runs never overwrite one another, and the app deletes no reports, so remove old pairs yourself. Each file is readable only by its owner, with mode `0600`.

Before it reads the library, a report checks that it can write such a file into `report.dir`. If it cannot, the run logs `seadex-scout failed` with the cause and exits with `1`. The usual causes are a read-only or full mount, a folder the container user cannot write, or an inherited ACL that widens the mode.

The report shows SeaDex's best and alternative releases as they are, without the remux and dual-audio filters. It does follow `animebytes`, `filters.exclude_specials` and the `report` entries of `filters.exclude_tags`.

A report never writes the saved state, so it is safe to run beside a running check. The output of a `docker exec` report goes to that exec session, not to the container log, so a log collector never sees its `report item` lines.

When you run `report` as the container's own command instead of through `docker exec`, turn off the image's healthcheck for that one-off container. In compose that is `healthcheck: { disable: true }`, and with `docker run` it is `--no-healthcheck`. The health marker belongs to the daemon's checks, so a report-only container reads unhealthy while the report is still running. A watchdog that restarts unhealthy containers could then stop it halfway.

## Matching

SeaDex keys everything on AniList IDs. Sonarr keys on TVDB IDs, and Radarr on TMDB IDs. seadex-scout bridges them in four ways.

### ID mapping

The [animap](https://github.com/cplieger/animap) file `animap.json` maps each `anilist_id` to the TVDB series its episodes land on and to the TMDB movie IDs of the film the entry is. Those links decide where the entry goes. A TMDB movie ID links it to Radarr, a TVDB ID to Sonarr, and an entry with both is looked for in both apps, each copy judged on its own. The entry's type, such as TV or movie, does not decide it. An entry counts as a film when all its episodes are that one film. For a movie, one episode linked to the film is enough, because AniDB also lists the parts of a movie as episodes of their own and animap gives those no film. An entry with neither link takes the [title fallback](#title-fallback).

Every full pass and every quick check that downloads SeaDex changes asks GitHub which `animap.json` release is the latest, and downloads the file when the release is new, when the saved copy cannot be used, or when an earlier version of seadex-scout refused it. The download is checked against the release's checksum file and against the digest GitHub lists for it. GitHub Actions must have published the release and its files. A file that fails either check is refused. A quick check that downloads none does not ask, so seadex-scout picks up a new release within 24 hours at most. The last good copy is kept in `state.json`, so seadex-scout keeps matching through a GitHub outage. A new file that fails its safety checks, such as one that lost most of its records, is refused and the last good copy stays in use.

### Episode mapping

`animap.json` says which AniDB episodes each AniList entry is and where each of them lands on TVDB, on its anime's own series or on the one the placement names, and seadex-scout reads four facts from it, all on the one series the entry's episodes reach. An entry that is one whole AniDB anime finds them by its AniDB ID. An entry that is part of an anime or spans several, such as an entry AniDB files under another anime, finds them by its AniList ID.

The first is which TVDB special episodes a film or special filed under a series is. animap gives it when a written mapping puts every episode of the entry on a special episode or nowhere, and not when an episode rests only on a default. That lets the report compare the entry and the indexer offer it to Sonarr under a title Sonarr can match. The indexer does that only when every episode has a special episode, so an entry with some episodes left off TVDB gets no series-titled item.

The second is the one TVDB special episode a film filed under a series is, when every episode of the film lands on that same special episode and a written mapping names it for at least one of them, even where a default places the others. The indexer reads it only when the first fact is absent, and only for a film, because a single file proves a release is the whole film. The report does not compare on it.

The third is which TVDB seasons the entry's episodes fall in, as runs of episodes. A season holds two runs when an episode between them lands elsewhere, such as on a special. That lets a series' pack with no season in its file names carry its season, when the whole pack sits inside one run. It also lets the report judge a split show against its own seasons. An episode animap cannot place belongs to no run, so the report judges such an entry on the seasons its placed episodes fall in, and an entry with no placed episode on every season no other entry of the series claims.

The fourth is which episodes of one regular TVDB season an entry is, when a written mapping puts every episode of the entry on that season. One cour of a split season is such an entry, and so is one film of a season of films. The report compares the entry on those episodes alone when Sonarr lists each of them and more besides. For a film, the indexer also names those episodes to Sonarr, such as `Initial D S03E01`.

Otherwise the entry is compared on the whole season. That happens when it covers every episode Sonarr lists there, when Sonarr's episode list could not be read, or when the list lacks a placed episode.

### Overrides

To pin an entry the ID map misses or gets wrong, put a `/config/overrides.json` beside the config. It is a JSON array of records keyed by `anilist_id`, applied ahead of animap, and the file is optional. Each record takes these fields:

| Field | Meaning |
| --- | --- |
| `anilist_id` | Required. The SeaDex entry the record maps. |
| `tvdb_id` | The TVDB series ID. |
| `tmdb_movies` | An array of TMDB movie IDs, as numbers. |
| `anidb_id` | The AniDB anime the entry is. The entry then uses animap's episode facts for that anime. |
| `season_tvdb` | The TVDB season to compare against. |
| `season_kind` | Whether upstream maps a TVDB season for the entry at all, `present` or `absent`. |

A `type` key is read as an unknown key: ignored, with the unknown-keys warning. A record that names `type` and a `tvdb_id` but neither `season_kind` nor a `season_tvdb` above 0 refuses the whole file with an error naming `season_kind`, because its type used to decide its season. An `imdb_ids` key refuses the whole file with an error naming it, because seadex-scout no longer reads IMDb IDs; name the film's `tmdb_movies` instead.

With `season_kind: present`, a positive `season_tvdb` compares against that season. When animap places that anime's episodes on part of that season of the same `tvdb_id`, the entry is compared on those episodes, as [Episode mapping](#episode-mapping) describes. A `season_tvdb` of 0 means the entry lands in Sonarr's season 0. It is compared there only when animap says which special episodes that anime is, on the same `tvdb_id`. With `season_kind: absent`, the entry is judged against the whole series. Leave `season_kind` out and a positive `season_tvdb` still picks that season. Without one the entry is judged against the whole series, so write `"season_kind": "present"` with `season_tvdb` 0 for a film or special in Sonarr's specials.

These are the only field names read. Other spellings, such as `imdb_id`, `themoviedb_id` and `season`, are ignored with a warning that counts them. An override replaces the whole mapping record for its `anilist_id`, with no field-by-field merge. When you correct an entry animap already has, restate every field the entry needs.

### Title fallback

When an entry is not in the ID map, seadex-scout fetches its titles and format from AniList and tries a careful title-plus-year match against your library. The format picks the app: a movie is searched in Radarr, any other format in Sonarr, where a match is compared on the whole series, and an entry AniList gives no format is searched in both. The match must be exact and have a single candidate. An ambiguous match is skipped rather than guessed.

## Release classification

Each SeaDex release and each library file is sorted into one vocabulary. That covers the release group, the tracker, the resolution, the codec, dual audio, and the kind, which is `remux`, `encode` or `unknown`. Nyaa is a public tracker and AnimeBytes a private one. A release that cannot be classified is `unknown` and is never silently dropped.

### Which release you have

One group can have several releases of a show, such as a web release and a later Blu-ray, and both carry the group's name. seadex-scout therefore compares the size of each of your files, in bytes, with the files SeaDex lists for the entry.

- Every file has the size of a file in a release SeaDex marks best: you are at best. The files can come from several releases.
- Every file has the size of a file in another listed release: you have an alternative, also when the best release is by the same group. That needs a size for every file of the entry's alternatives and of its best releases, less those that `exclude_tags`, `exclude_remux` or `require_dual_audio` leave out. A best release on AnimeBytes counts here with `animebytes` off too.

In every other case the group's name decides, and an item is aligned when a recommended release group is already on it, unless some episodes of its season could be better, as described below. That happens when some files are from a best release and some from another one, when a file was changed after the download, when SeaDex lists no sizes, or when Sonarr ties one of the series' files to no episode. For a series compared as a whole, the sizes decide only when they tell the release of every season, and one season with an alternative then makes the series an alternative.

A season can hold files of a best release beside files of another one. seadex-scout then looks at each file, also for an entry compared on its own episodes. The size decides first, as above, and then the group, so a file is at best when it has the size of one in a best release, or a size SeaDex does not list and the group of a best release. When one best release you can get has every episode of the other files, those episodes could be better. The finding and the report row then name them, such as `S01E01-E13`, with the group and the verdict of their files alone, and link only the best releases that have all of them. One file from a release SeaDex does not list makes that verdict unlisted, and one that may be from an alternative without a group name makes it unverified.

In doubt, the season stays at best. That happens in these cases:

- No best release you can get has all of those episodes. A release counts only when every episode file has a clear number in its name, all numbers are of one kind, such as `S01E05` or `- 05`, and no two different files share one. A release SeaDex marks broken or incomplete does not count.
- The best release counts its episodes without a season, such as `- 14`, and that number can mean another episode of the season or the entry.
- The size or the group of one of the other files is unknown, or the file also holds an episode that is not part of the entry.
- Sonarr ties one of the series' files to no episode.
- The entry is compared on its whole season, and the map places another entry on that season too.

### Revisions

The comparison also reads the release revision. That is a `v2` or `v3` token, such as `04v2`, `S01E05v3` or `[v2]`, a `PROPER`, or a `REPACK` or `RERIP`. `REPACK2` counts one higher than `REPACK`.

On your side, the revision is the one Sonarr or Radarr recorded when it imported the file, which survives a rename. Only when the app reports none does a token in the file's scene name or path count. On the SeaDex side, the revision is read from the release's file names, never from the entry notes, with the same rules Sonarr and Radarr use. A file from the very torrent SeaDex lists can therefore never look older than it.

Both sides compare their newest revision. Your side is the newest revision your files of a group carry, across the season, the movie, or all the seasons an entry spans. SeaDex's side is the newest episode file SeaDex lists across that group's best releases. A group that reissues one episode of a pack as `v2` therefore lists `v2`.

The files that can vote are the release's content videos, or every named file when it has none, less those under half the median size of that set (for an even count, the lower of the two middle sizes), such as a bonus clip. When those files own two or more distinct episode numbers, from their names or from a folder of their own, only the files that own one vote, so a bonus video without a number never votes. A file holding a range such as `S01E01-E02` owns one. A bonus with a number of its own, such as `PV - 02`, votes like an episode. A reissued episode named in a form seadex-scout does not read as an episode number, such as `EP03v2` beside `S01E01` and `S01E02`, counts as a bonus, so its revision is missed. With fewer than two, as in a film or a single episode, every one of those files votes.

When the group's name decided which release you have, and your newest revision is older than SeaDex's for every SeaDex best group you hold, the item is not aligned. The daemon logs a `newer_revision` finding and the report says `have_older_revision`. That includes a library that holds the pack without the reissued episode. The finding recommends and links the group's releases at that newer revision when you can get one, not the older ones SeaDex still lists beside them. Holding the listed revision or a newer one stays aligned. So does missing revision evidence on either side, such as a library file with neither a recorded revision nor a revision token in its scene name or path, or a SeaDex release that lists no files. A SeaDex file name with no revision token is not missing evidence: it reads as the first release, `v1`.

## Filters

`filters.exclude_remux` and `filters.require_dual_audio` shape the log findings only. The report and the indexer apply neither. In the indexer, Sonarr and Radarr filter through your quality profile and Custom Formats. All filters are optional:

- `filters.exclude_remux`, `false` by default, stops releases classified as `remux` from counting as a recommendation. The default keeps them, because on SeaDex a remux is often the best release.
- `filters.require_dual_audio`, `false` by default, drops releases that are not dual audio.
- `filters.exclude_specials`, `false` by default, leaves out the Sonarr copy of entries that land only in a series' season 0, such as specials and films TVDB lists there, from the findings and the report. The Radarr copy of a film is never left out. Whole ONA and OVA series, and any entry on a regular season, are kept.
- `animebytes`, `false` by default, is the one tracker switch. The public trackers SeaDex lists, Nyaa, AnimeTosho and RuTracker, always count. The private tracker AnimeBytes is announced only when you turn this on. A release you already hold counts whatever its tracker, so a copy holding a SeaDex best that is only on AnimeBytes, or on a tracker seadex-scout does not know, is at best with the switch off and gets no finding. With the switch on, a finding carries every source, so a release on both Nyaa and AnimeBytes shows both links. An AnimeBytes link is the torrent page you open as a member, so seadex-scout needs no tracker credentials for it.
- `arr_tags.include` and `arr_tags.exclude` check only items carrying an include tag, and never items carrying an exclude tag. An exclude wins when an item has both.

## The indexer

When a Prowlarr Torznab URL is configured, the daemon serves a [Torznab](https://torznab.github.io/spec-1.3-draft/) feed of SeaDex releases for Sonarr and Radarr, in the same process as the checks. Add it to Sonarr and Radarr, directly or through Prowlarr, and they parse, match and grab through their own engines, profiles and history, as for any other indexer. [Torznab feed setup](torznab-indexer.md) walks through it.

### Searches and RSS

The feed handles its two kinds of request in two ways. A search, the automatic or interactive kind that carries a query, is passed to Prowlarr's Nyaa and AnimeBytes Torznab endpoints and filtered to what SeaDex lists. Its download links are Prowlarr's own, so no tracker passkey is needed for it.

The periodic RSS check carries no search term at all: no query text, season, episode, id, year or genre. For it, the feed builds the SeaDex list itself. It titles each item from SeaDex's own file names, with a public Nyaa `.torrent` link or an AnimeBytes link built from your `ab_passkey`. A request with a search term but no query text, such as an id search by `tvdbid`, is not the RSS check. The feed offers no id search, so once its data is loaded it answers such a request with no items.

A search for a whole season can send Prowlarr one more query, without the season. That applies to a search for the first result page with query text, a season of 1 or more and no episode. With the season, a tracker query can miss a pack whose tracker title names no season, and many SeaDex packs name none. Which title such a result carries is described under the search titles below.

The feed sends the query with the season first, and the second query only after the first one succeeded within 60 seconds. The second query gets one try, and it is not sent with less than 5 seconds of the reply budget left. Sonarr asks for another page after a full one, and a later page sends only the query with the season, so the second query's results never fill a page the first query left short. A page of one result is the exception: it keeps one result from the second query. Any other search that reaches Prowlarr, such as a later result page, sends one query.

If the upstream query fails and the search has nothing else to return, it answers with a Torznab error rather than an empty result. Sonarr and Radarr then record a failed search instead of concluding there were no results. For a season search, that is the query with the season: the second query is not sent after it fails, and a failed second query only costs its own results.

A search's Prowlarr queries get up to 90 seconds from the moment its request arrives, retries included, which leaves the rest of the 100 seconds Sonarr and Prowlarr wait for processing and writing the reply. A query still running then is cut, its retries included. A cut second query costs its own results, and a cut query with the season answers with the Torznab error.

### Season searches only

The feed answers whole-season searches, not single-episode ones. SeaDex tracks season packs, so the feed answers a season search with the pack. For a single-episode query it returns nothing, without contacting a tracker. Specials and movies are single releases and are always answered. That is why Sonarr's **Anime Standard Format Search** option must be ticked on the indexer. Without it, Sonarr sends only single-episode queries.

A Sonarr search for a special episode is also answered from SeaDex's own list. A film's releases are named after the film, so a tracker search for `Code Geass S00E04` finds nothing. The feed adds each release SeaDex lists for that series and special episode that the file and holder checks below can label safely, under the title seadex-scout builds for it. For an Anime-type series, Sonarr searches its specials season, or several specials at once, as the series title followed by `00`. The feed answers that with every such release of the series, without contacting a tracker, and Sonarr keeps the episodes it asked for.

### Markers

Every item, from a search or from RSS, carries a marker, a download volume factor for the tier plus a `scene` tag. The factor is the share of a download a tracker counts, and Sonarr and Radarr name it by the share that is free. SeaDex's best release gets the factor `0.75`, so 25% is free, which with the `scene` tag Sonarr and Radarr record as the Indexer Flags Freeleech25 and Scene. An alternative gets `0.25`, so 75% is free, recorded as Freeleech75 and Scene. Map that pair to a Custom Format with both flags required, and Sonarr and Radarr prefer SeaDex's pick.

Requiring both flags matters because some trackers use real 25% and 75% freeleech, OldToonsWorld among them, and their indexer definitions cannot set Scene. A Custom Format on the tier flag alone keeps matching the feed.

### Categories and titles

seadex-scout never leaves a release out because of its title. It gives each one the best title it can, and Sonarr and Radarr apply their own filters.

Each item's category follows the entry's links, not its type. An entry with a TMDB movie ID is `2000`, Movies, under the film's title. An entry with only a TVDB ID is `5070`, Anime, for Sonarr. An entry with neither link takes its category from its AniList format: a movie is `2000`, anything else `5070`. Sonarr gets a film only as the second item below. A film with no title is served the name of one of its own files, never a folder's. When two or more of its files are named alike apart from a part number, as `S01E01` and `S01E02` or `- 01` and `- 02`, the number is left out of the title. A bonus, a file with other text around its number, or a number written the other way is no part. A `- 02` counts only in a file's name, so a folder's `- 02` never takes a year such as `- 2002` for a part.

A film or special that TVDB files under a series you have in Sonarr is also served as a second item under Anime. That item carries the series title and the special episodes, such as `Code Geass S00E04`, so Sonarr's parser can match it. A two-part special reads `Black Butler S00E09-E10`, which Sonarr grabs as both episodes. A film TVDB lists on episodes of a regular season gets the same second item, such as `Initial D S03E01`, when the map names those episodes. A film you also keep in Radarr gets this item too. A release gets none when it holds more than that entry, such as a season pack that carries the special, or when it holds one part of a multi-part special, such as one film of an entry that holds several. Every episode number on the video files the episode count reads must be one a file has to itself, in its name or on a folder no other video file shares, so a film beside its making-of in a folder named for the episodes gets none. A release where two files carry one number under names that differ by more than a revision such as `v2` or the file extension, or whose files name different but overlapping episodes, gets none, because that can be one episode split in two or numbering that starts again on a second disc. It gets none either when SeaDex lists the same release under another entry, when the episodes are not consecutive, or when the map leaves some of the entry's episodes without one. A one-file film in season 0 gets the item from the one special episode the map names for it, but a film on a regular season gets it only when the map names its episodes there, so a film a default places on a season waits for animap to name them. A box of several entries is the exception. When each entry is its own special of one series, the specials follow each other and the box holds as many videos, the item names them all, such as `Psycho-Pass S00E13-E15`.

A film whose episodes the map names, on a series you have in Sonarr, still reaches Sonarr when its release gets no such item. Its second item then carries the film's own title and states no episode. When another entry that is no film holds the same release, the item carries that entry's title instead. Sonarr then decides which episode it is, and leaves the release alone when it cannot tell. A film the map names no episode for reaches Radarr only, unless such an entry holds its release. It reaches Sonarr once animap places its episodes on TVDB.

A series Sonarr numbers in another episode order gets no second item for its films and specials, and its releases get no season label from the map, as [Torznab feed setup](torznab-indexer.md#series-in-another-episode-order) explains.

Sonarr and Radarr each get only their own item, told apart by the categories they ask for. A request for Anime or TV only gets the second item in place of the film's or special's own. A request for Movies only gets the film under its own title. A request that names neither, such as Prowlarr's save test, gets both. A film with no second item reaches Radarr alone. In a search, such a film keeps the tracker's title for Sonarr, unless every entry holding it is a film the map names no episode for: then Sonarr gets nothing.

seadex-scout reads a file's episode number from a token such as `S01E05` or from a number after a dash, such as `Show - 05`. An opening bracket or parenthesis can follow the number directly, as in `Show - 05[1080p]` or `Show - 05(BD)`. A number with a decimal part, such as a recap's `- 21.5`, names no episode.

The next paragraphs say when a title takes its season or episode from the ID map. Where they give a release no label, its RSS title takes the numbers its files state themselves, because Sonarr imports by them: one episode such as `S01E05`, a pack of one season such as `S01`, or a run of specials such as `S00E01-E04`. Every episode file has to carry such a number, all of one season, and of the map's season when the map gives one. Files that name different but overlapping episodes give none.

A season pack whose files name two real seasons gets no season label, and neither does a pack whose video files carry fewer than two episode numbers. A numbered special, such as `S00E02` beside `S01E05`, is no second episode of the season. A file's token counts once, so a range such as `S01E01-E12` is one number. An episode 0, or a range that runs backwards, such as `S01E09-E03`, or over 2,000 episodes, counts as none. A bare number such as `- 05` beside the `S01E05` it repeats is one number with it.

A pack gets no label either when two files carry the same number under names that differ by more than a revision such as `v2` or the file extension. Nor does one whose files name different but overlapping episodes, such as `S01E01-E02` beside `S01E02`. That can be extras numbered like episodes, a second season numbered from 1 again, or one episode split in two, and no count of the files tells them apart.

A season counts as named when a file names it or sits in a folder that does, so an extras folder named for another season also takes the label away. A season or episode number on a folder belongs to a video file only when no other video file the episode count includes sits inside that folder, at any depth. A number on such a shared folder names no file's episode, and a number on a folder below it that holds only that file still counts.

Otherwise a pack gets the season the mapping resolves for its entry, when the mapping resolves one other than the specials season 0, which is covered below. Failing that, it gets a label only when every episode file in it lands in the same TVDB season. A file that names its season lands there. A season that only an episode 0 names, on a file such as `S02E00` or a folder such as `Show S02E00`, lands no file there. It takes the label away unless the pack's other files land in that same season.

A file inside a folder that names a season, such as `Show S02E01-E12`, lands in that season when it names no episode number itself or its number is one of the folder's episodes. It lands nowhere when the mapping places that number in another season or in two. Any other file that names only an episode number lands in the one TVDB season the mapping places that number in. A file in season 0, by its own name or its folder's, does not count against the others, and a pack whose files all land there gets no label.

A pack whose file names carry no number seadex-scout reads, such as `Show EP01`, gets the season when the entry has two or more episodes in the ID map, and the pack holds at least as many videos and fewer than twice as many. The videos above that count are taken for extras.

Without a resolved season, a pack that mixes seasons, or holds a full-size video file no rule places, gets no label.

A pack that holds one part of a season other SeaDex entries share, such as the second cour, is labeled with its episodes, such as `S01E13-E24`. Otherwise Sonarr would read it as the whole season. The numbers on its files can be TVDB's, the part's own from 1, or a count through the whole series, and none can be missing between them. When the files hold all of the part and more of the season, the pack gets the season. When they do not show which episodes they are, it gets no label.

A pack with only some episodes of a season gets those episodes too, such as `S04E08-E12`, when no number is missing between them. Any other pack gets the season.

A release of one episode carries the number the map gives that episode. SeaDex entries are often numbered from 1 again, so `Show - 10` of an entry the map places on season 2 is labeled `S02E10`, and `Show - 03` of a second cour `S01E15`. A number above that count is TVDB's when the entry holds that episode, so `Show S2 - 13` of that season's second cour is `S02E13`. Any higher number counts the whole series and stays as the file has it. When the map gives the episode no number in a later season, the release gets no label, because Sonarr would read a bare `- 10` as season 1.

A release of one episode is labeled with that episode, such as `S01E05`, only when no other video file the episode count reads sits beside it. A copy that differs only by a revision such as `v2` or the file extension does not count. A video file with no number, such as `Show Finale` beside `Show - S01E05`, may be another episode, so that release gets no episode label.

A film or special filed under a series' specials is labeled only with the special episodes the map names for it, the ones its series-titled item carries. A file named `OVA - 01` of an entry the map places on `S00E05` is labeled `S00E05`, because the file's number counts the entry's episodes, not the series' specials. A pack never gets the whole `S00`.

A release gets no such label when it gets no series-titled item or its series is not in Sonarr. It gets none either when SeaDex also lists it under an entry the map does not place on those same special episodes. No other release is labeled on season 0 from the map; its files' own `S00` numbers can still stand.

A season packed with its OVA or special is offered as the season, such as `Clannad S01`. SeaDex lists such a pack under both entries. The label needs both on the same TVDB series, and files that show the season or the run of episodes. Sonarr imports the special only when its file name says which one it is. When one of its entries is a film, Radarr is offered the pack under the film's title.

seadex-scout serves its own title, in RSS and in a search. Only the quality can come from the tracker's title. When its own title lacks the resolution, the source or Remux and the tracker's title names it, that word is added after the season or episode. `Mob Psycho 100 S03 x265 [X]` becomes `Mob Psycho 100 S03 1080p BluRay x265 [X]`. Nothing is added when the two titles name different resolutions.

The tracker's season and episode are not used, because uploaders number them in many ways. Sonarr reads `Mob Psycho 100 III` as episode 100 of Mob Psycho.

A series release whose own title names no season or episode is the one exception. It is served under the tracker's title as the tracker wrote it, and Sonarr decides. In RSS, seadex-scout adds a revision its files show, such as `v2`, when the title names a whole season as `S01` and has a bracket behind it: `Show S01 [Blu-ray]` becomes `Show S01 [v2] [Blu-ray]`. A search result stays as the tracker wrote it. A film keeps its own title.

For RSS, seadex-scout looks up a tracker's title on Nyaa and AnimeBytes in the daily full pass, and only when its own title lacks a quality, or a series' season or episode.

An entry the ID map gives no TVDB series gets no season or episode label from seadex-scout, even when its file names carry one. Another SeaDex entry holding the same release may be filed under a series Sonarr numbers in another order. Its RSS item starts under the show title alone, or under its file's name without the episode numbers when the entry has no title, and takes the tracker's title once the lookup found it. A search result for it keeps the tracker's title.

A title seadex-scout writes ends with the release's flags: its resolution, its source and Remux, its video and audio format, `Dual Audio`, and the group in brackets, such as `Legend of the Galactic Heroes: Die Neue These S04 1080p BluRay Remux DTS [-ZR-]`. The source is one of `BluRay`, `WEB-DL`, `WEBRip`, `HDTV` and `DVD`. The source and Remux come from the release's own file and folder names, because SeaDex's tags name neither. Sonarr then judges the release by your quality profile at its real quality, so a profile that leaves Remux out does not grab a Remux.

The words after the source are the ones your custom formats can score. They are the streaming service in front of a web source (`CR`, `NF`, `AMZN` or `DSNP`), the encoder's video format (`x264`, `x265` or `AV1`), `10bit`, and one audio format such as `FLAC` or `Opus`. They come from the file names too. A word the files do not show, or that differs between them, is left out.

A source the names do not show, or show two ways, such as a Blu-ray pack with a full-size WEB extra, is left out.

seadex-scout knows the resolutions `2160p`, `1440p`, `1080p`, `720p` and `480p`, and reads a frame size such as `1920x1080` or `1280x716` as the one it belongs to. A name that states another one, such as `540p` or `768x576`, gives none.

Without a resolution, the source and Remux are left out too, because Sonarr would guess the resolution of any source but a DVD. Sonarr reads a title with no resolution and no DVD as Unknown, and a title with a resolution but neither a source nor Remux as HDTV, as with most SubsPlease releases.

A title seadex-scout writes gains the release's revision, a `v2`, `PROPER` or `REPACK`, when the title would otherwise read an older one. The revision comes from the episode files as [Revisions](#revisions) describes, so one reissued episode of a pack is enough. Two examples are `Show S01 [v2] 1080p [Grp]` and `86 Eighty Six S01 REPACK 1080p BluRay x265 Opus Dual Audio [koala]`. Sonarr and Radarr then see the upgrade the daemon reports.

The token goes before the release flags, never at the end, where Sonarr would read it as the release group. It is left out where the title has no place for it.

In a search, Sonarr gets the title seadex-scout builds for the release when that title names a season or an episode. The title follows the rules above, except that it never takes the files' own numbers. It is used only when every SeaDex entry holding the release gives the same one. Any other result keeps the tracker's title, and Radarr results always do.

The search titles are worked out when the feed is rebuilt, in the daily full pass and in each quick check. A new release gets its search title after the next such rebuild.
