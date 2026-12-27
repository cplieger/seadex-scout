# Fixing a wrong or missing match

This page shows what to do when a SeaDex entry does not match a show you have in Sonarr or Radarr, or matches the wrong show, season or film. You can correct it yourself with an override, then report it so the fix reaches everyone.

## Spotting a wrong or missing match

seadex-scout links each SeaDex entry to your library through the [animap](https://github.com/cplieger/animap) ID map, which turns the entry's AniList ID into a TVDB or TMDB ID. Some entries are missing from the map, or their record has no ID for your Sonarr or Radarr server. For those, seadex-scout matches the entry's titles against your library instead, ignoring case, spaces and punctuation. It also checks the year when AniList and your library both have one. It skips the entry when more than one show fits.

A wrong or missing ID shows up in the [report](how-it-works.md#the-report) in these ways:

- The report lists a show you have under `not_on_seadex`, or does not list it at all, though the show has a page on [SeaDex](https://seadex.moe).
- A row sits under `no_file (season not found)` though you have that season. The entry points at another season, or Sonarr files that season elsewhere. A film you keep in Radarr also sits here when the map names its special episode but has no TMDB ID for it. The report then looks for it only in the series' Sonarr specials, and its notes name the missing episode, such as `missing S00E09`. Add the film's TMDB movie ID in `tmdb_movies` with an override, as [A film or special filed under a series](#a-film-or-special-filed-under-a-series) shows. A row whose Scope names episodes, such as `S01E03`, is judged on those episodes alone, and its notes name the ones with no file, such as `missing S01E03`. Check that episode on TVDB before you change the map.
- A row's `seadex` link opens a different show than the row's title. The entry points at the wrong TVDB or TMDB ID.
- A film or special sits under `unattributed (episode not known)`. The map files it under its series' Sonarr specials but does not say which special episode it is, so it is not compared. A map record that names its episodes fixes it, as [Getting it fixed for everyone](#getting-it-fixed-for-everyone) explains. A film you keep in Radarr also sits here when the map neither names its episode nor has a TMDB ID for it. Adding its TMDB movie ID in `tmdb_movies` fixes that too.
- The log says `anilist record unusable for matching; add an override to map it directly`, with the entry's `al_id`.

## Finding the IDs

- The AniList ID is the number at the end of the SeaDex page address, such as `12345` in `https://seadex.moe/12345/`. Log lines and the JSON report call it `al_id`.
- The TVDB ID is on the show's page at [thetvdb.com](https://thetvdb.com). Use the season number Sonarr shows, which is TVDB's.
- The TMDB movie ID is the number in the film's address at [themoviedb.org](https://www.themoviedb.org), such as `54321` in `themoviedb.org/movie/54321`.
- The AniDB ID is the number in the address at [anidb.net](https://anidb.net), such as `11111` in `anidb.net/anime/11111`.

To see what animap has for an entry, download its file and look the entry up with `jq`:

```sh
curl -fLO https://github.com/cplieger/animap/releases/latest/download/animap.json
jq '.entries[] | select(.anilist_id == 12345)' animap.json
jq '.anime[] | select(.anidb_id == 11111)' animap.json
```

The entry's `parts` name the AniDB anime it is. Look that anime up with the second command, using the `anidb_id` its part names. Each run in the anime's `episodes` says where its episodes land: a `tvdb` target is on the anime's `tvdb_id` unless it names its own `series`. Each part contributes the series its episodes land on, or its anime's `tvdb_id` when none of them lands, and the record gets a `tvdb_id` only when the parts reach exactly one TVDB series. The record's `tmdb_movies` are the run's `tmdb_movies` when every episode of the entry carries that same list, and it gets none when one episode carries another list or none. When the `tvdb` targets of the entry's episodes name one season other than 0, that season is the record's `season_tvdb`, and when they name only season 0, `season_tvdb` is 0. Either way, write `"season_kind": "present"`. When some of the entry's episodes sit in a run with no `tvdb` on an anime that has a `tvdb_id`, or name two seasons other than 0, the record is `"season_kind": "absent"`. An episode in a run with `"tvdb": []`, or in a run with no `tvdb` on an anime with no `tvdb_id`, lands nowhere and does not by itself remove an otherwise unique season. Copy only the fields the examples below use. An override reads no other field, and a save refuses any other field by name.

## Fixing it now with an override

An override is one record, keyed by `anilist_id`, that seadex-scout keeps in its store and applies ahead of animap for that entry. You add, edit and remove overrides in Settings, Overrides, or open the editor for one entry with Edit override in the entry's Mapping tab. The editor holds the record as JSON. Each example below is one record's fields, written as JSON.

An override replaces animap's whole record for that entry, with no field-by-field merge. Write every field the entry needs, even the ones animap already has right. Keep the `anidb_id` when the entry's one part names the whole anime (no `start`) and it is the right anime, because the indexer uses it to label season packs while `tvdb_id` matches the anime's `tvdb_id`. [How seadex-scout works](how-it-works.md#overrides) lists every field.

### A series with the wrong TVDB ID

```json
{
  "anilist_id": 12345,
  "tvdb_id": 67890,
  "season_kind": "present",
  "season_tvdb": 1
}
```

Put in the entry's AniList ID, the right TVDB ID and the season the entry covers.

### A season mapped to the wrong season

```json
{
  "anilist_id": 12345,
  "tvdb_id": 67890,
  "season_kind": "present",
  "season_tvdb": 2
}
```

Keep the TVDB ID animap has and change `season_tvdb`. For an entry that covers a whole series, write `"season_kind": "absent"` and leave out `season_tvdb`. seadex-scout then compares it with every season you have.

### A film or special filed under a series

```json
{
  "anilist_id": 12345,
  "tmdb_movies": [54321],
  "tvdb_id": 67890,
  "season_kind": "present",
  "season_tvdb": 0,
  "anidb_id": 11111
}
```

`tmdb_movies` links the entry to Radarr and `tvdb_id` to Sonarr, so a film with both is looked for in both apps. `season_tvdb` 0 places it in Sonarr's specials. Copy `anidb_id` from the entry's part when the part names the whole anime, with no `start`. animap's row for that anime says which special episodes the film is, which lets the report compare it and the indexer name it to Sonarr, whichever app holds the film. Both use it only while `tvdb_id` matches the anime's `tvdb_id`, because the episode numbers belong to that series. Without it the report lists the film as `unattributed`.

For an OVA or a special you keep in Sonarr's specials, keep `tvdb_id`, write `"season_kind": "present"` and `"season_tvdb": 0`, and leave out `tmdb_movies` unless it is also one film you keep in Radarr.

### An entry with no mapping at all

```json
{
  "anilist_id": 12345,
  "tmdb_movies": [54321]
}
```

This links a film animap does not know to your Radarr film. For a series animap does not know, use the record from the first example.

### Previewing, saving and removing

Before you save, the editor's preview judges the entry's copies twice from what seadex-scout already has stored: once with the current record and once with your draft in its place. It lists each copy the draft changes, with the match, season, verdict and action before and after, such as `Sonarr copy: S1 → S2; action: none → Upgrade`. A copy the draft takes away from an app, or brings to one, shows on one side only. The preview fetches nothing and saves nothing, and a draft that changes no copy shows no difference.

A save takes effect at once, with no restart and no full pass. In the same write it judges every copy again and rebuilds the indexer's feed, and it answers with how many copies changed. A save made from a page loaded before another save of the same override is refused as stale, so one save never overwrites another it has not seen. Remove asks first, then takes the override out in the same kind of write, and the entry goes back to animap's record.

A record that cannot be used is refused, with an error naming its field, and nothing is saved:

- `not a valid JSON record` means a field holds the wrong kind of value. An ID in quotes and `tmdb_movies` written without `[ ]` are the common cases.
- `the record repeats this key` means the record writes one field twice. Keep the one you mean.
- `the override editor does not read this key` means the record holds a key the editor has no field for, such as `type`, `imdb_ids`, animap's `parts`, or one of its own fields in other capitals. Remove it, or write the field exactly as the examples above spell it. A film's `imdb_ids` become its `tmdb_movies`, which you can find at themoviedb.org.
- `a record needs a positive anilist_id` means the record has no `anilist_id` above 0. `the record names another AniList id` means its `anilist_id` is not the entry you are editing.

A record with neither `tmdb_movies` nor `tvdb_id` leaves its entry matched to nothing.

If the log says `override records unreadable; the ones last read stay applied`, the store cannot read the saved overrides. Checks keep running with the overrides this process read last. After a restart nothing has been read, so every check fails as `store-corrupt` and leaves the library, its copies and the feed as they were until the store is restored. Settings, Data names the damaged table.

### Importing and exporting overrides.json

Export downloads every override as one `overrides.json` file: a JSON array of records ordered by AniList ID, one record per line, in the form v2's `overrides.json` used. Import reads such a file back, so an export is a backup you can restore, here or in another seadex-scout.

Import takes a file of at most 4 MiB and 50,000 records. When the file names an AniList ID twice, its last record for that ID counts. By default the import merges: each record adds or replaces the override for its AniList ID, and every other override stays. With Replace ticked, the file becomes the whole set, and every override the file does not name is removed. seadex-scout checks every record before it writes anything, then asks you to confirm with how many overrides the import adds, changes and removes. A record that matches its saved override leaves it as it was, with its saved-at time.

If any record is refused, nothing is imported. Each error names the record's position in the file, its AniList ID when it has one, and its field, with the messages listed above. A file that is not a JSON array of records, or holds more than 50,000, is refused as a whole.

An override that the first v3 start copied from v2's `overrides.json` shows `from overrides.json` in the table until a save or an import changes it.

## Getting it fixed for everyone

animap keeps its own mapping of each AniList entry to its AniDB episodes, and of each AniDB episode to TVDB and TMDB, and publishes `animap.json` from it. Report a wrong or missing mapping on [animap](https://github.com/cplieger/animap/issues).

### Report to animap

An entry's Mapping tab has a Report to animap menu with one link for each kind of report: wrong TVDB placement, wrong TMDB movie, missing TVDB link, missing TMDB movie, not placed on episodes, and wrong parts. Each link opens animap's report form on GitHub in a new tab, already filled in from animap's own record for the entry, not from your override:

- the kind, the AniList ID, the record's AniDB and TVDB IDs, its TMDB movie ID when it names one film, and whether the report is about the Sonarr or the Radarr copy;
- the TVDB season and the first and last episode the record states, only when it names one season and states the episodes in it;
- the copy's state in seadex-scout, as its verdict and, when the indexer leaves the copy out, the reason;
- the animap release the record came from, and your seadex-scout version.

The link carries only IDs and fixed codes, never a title, a group or a file name. You file the report under your own GitHub account. seadex-scout files nothing itself and keeps no record of a report.

The kind that fits the copy's state is listed first and marked suggested: not placed on episodes for an `unattributed` copy whose episodes animap does not place, and for a Sonarr copy the indexer offers only to Radarr because the map states no episodes for it; missing TVDB link for a Sonarr copy matched by title, and missing TMDB movie for a Radarr one. Such a copy is a gap in animap's map, so its card on the entry page also shows Report to animap with that kind.

To report without the menu, or to add what the link cannot fill in, look the entry up in `animap.json` as shown above and open the `anidb_id` its part names at anidb.net. Then give in the report:

- The AniList ID, and the AniDB ID of each anime the entry is.
- What the file says and what it should say: the AniDB anime and episodes the entry is, the TVDB series, season and episode each one lands on, or the TMDB movie it is.
- The AniDB, TVDB or TMDB page that shows it. For a TVDB placement, link the season page in Aired Order and give the air dates that line the episodes up.

If the anime's `episodes` put the entry's episodes on season 0 only with `"default": true`, or carry no `tvdb` for them, the map does not say which TVDB special episode each of them is. Until animap states it, the report does not compare the entry, and the indexer names it to Sonarr only when it is a film and every episode lands on the one special episode a written mapping names. Name the TVDB specials it is in the report.

At every full pass, seadex-scout checks for a new `animap.json` release and downloads the file only when the release is new. A fix therefore reaches you at your first full pass after animap's release, with no seadex-scout update. On the default schedule, that is within a day. Once the `jq` lookup above shows the fix in `animap.json`, remove the override, because it keeps winning over the map.
