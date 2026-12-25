# seadex-scout

seadex-scout compares your anime library in Sonarr and Radarr with [SeaDex](https://seadex.moe), the list of the best anime releases, and offers SeaDex's releases to Sonarr and Radarr as a feed.

**This is version 3 while it is being built.** It has no page yet: everything is done by command or over its API. Put nothing real behind its sign-in: nobody outside has examined it. The version for every day is on the branch `main`.

## What it does

- **It compares.** Once a day it reads your library, all of SeaDex and the map between their numbers, and says for each film, season and special what you have: the best release, a listed alternative, one SeaDex does not list, an older version, or nothing.
- **It offers.** Two feeds, one for Nyaa and one for AnimeBytes, carry only what SeaDex lists. Sonarr, Radarr and Prowlarr read them like any other indexer.
- **It changes nothing** in Sonarr, Radarr or on your disk.

## Start

Save [`compose.yaml`](compose.yaml) and start it:

```sh
docker compose up -d
```

The data lies in a volume that Docker manages. If you mount a folder of your own at `/data` instead, or set another `user:`, the folder must belong to the user the container runs as; when it does not, the first start ends and its log says which command repairs it.

The container has a network of its own. To reach Sonarr, Radarr and Prowlarr by their names, put it into theirs: add their network to `compose.yaml` as an [external network](https://docs.docker.com/reference/compose-file/networks/#external). Otherwise use the machine's address and their published ports, such as `http://192.168.1.20:8989`.

Every command below runs in the container. For less typing:

```sh
scout() { docker exec -i seadex-scout /seadex-scout "$@"; }
```

### 1. Connect Sonarr and Radarr

Leave out what you do not have. `key` is under Settings, General in each of them. The Prowlarr addresses are needed for the feeds alone: in Prowlarr, open the indexer's menu and copy its Torznab address. `key` there is Prowlarr's own API key; leave it out if Prowlarr asks for none.

```sh
scout call settings.save_connections - <<'JSON'
{
  "If-Match": "\"default\"",
  "servers": [
    {"id": "", "kind": "sonarr", "url": "http://sonarr:8989", "public_url": "", "key": {"value": "..."}, "only_tags": [], "skip_tags": []},
    {"id": "", "kind": "radarr", "url": "http://radarr:7878", "public_url": "", "key": {"value": "..."}, "only_tags": [], "skip_tags": []}
  ],
  "prowlarr": {"nyaa_url": "http://prowlarr:9696/1/api", "animebytes_url": "", "key": {"value": "..."}},
  "animebytes": {"account": false}
}
JSON
```

It asks Sonarr and Radarr before it saves and names what is wrong, such as `key_refused` or `no_answer`. The first full check starts by itself. It takes from half a minute to some minutes.

### 2. Read the result

```sh
scout call jobs.list                                        # the newest first, those of before stay for a while
scout call jobs.wait '{"id": "<id of the full_check>"}'     # answers when it has ended: done, partly or failed
scout call library.list '{"verdict": ["have_unlisted"]}'    # what SeaDex has something better for
```

`counts` says how many titles there are of each verdict, `as_of` how old the oldest part of the list is, and `missing_sources` what could not be read the last time; when all was read it is not there. An empty list with something in `missing_sources` does not mean that all is well: `comparison` means that there is no list yet.

| Verdict | It means |
| --- | --- |
| `have_unlisted` | your release is not on SeaDex, and what it recommends is better |
| `have_alternative` | you have a release SeaDex lists, and there is a better one |
| `have_older_version` | you have the best release, and its group has made it anew since |
| `have_best` | nothing to do |
| `no_file` | SeaDex lists releases, you have no file |
| `unknown` | it cannot be told; `reason` says why |
| `not_on_seadex` | SeaDex has no entry |

A line is one entry of SeaDex, so a season can have several: `episodes` says which part a line is, such as `S01E13-E25`. `have` are the groups of your files, `releases` what SeaDex lists; those with `best` are what it recommends.

### 3. Give Sonarr the feed

```sh
scout call feed.show
```

In Sonarr: Settings, Indexers, add **Torznab**. URL `http://seadex-scout:9118/nyaa`, API path `/api`, and the `secret` of the feed `nyaa` as API key. Choose the category Anime under both Categories and Anime Categories, and switch on **Anime Standard Format Search**: without it Sonarr never asks for a whole season of an anime. When Sonarr is not in the same Docker network, use the address of the machine instead of the name. The feed starts empty and fills with what SeaDex adds from now on; a search finds whatever SeaDex lists and Prowlarr finds at the tracker. Each feed has a secret of its own, and it opens nothing else. The links in the AnimeBytes feed carry your passkey, so give the secret of `ab` only to your own Sonarr, Radarr or Prowlarr.

Until the first full check is done, the feed answers with an error, and Sonarr says so when you add it. After that an empty feed holds one entry, `seadex-scout online - no curated releases yet`: it only tells Sonarr that all is well. A search needs the name in `q`, as Sonarr sends it.

## For people

```sh
scout call people.first '{"name": "ann"}'
```

makes the first admin and gives a one-time code that lasts a day. Until there is a page the first sign-in goes over `POST /api/sign-in`: send `name` and the code as `password`, and the answer says in `needed` what is still missing, such as a password and an authenticator app.

Do this before you make a key for an agent. A key made by command belongs to the first admin, and when there is none it makes one called `admin`.

## For an agent

An agent needs an address and a key:

```sh
scout call keys.make '{"name": "agent", "holds": ["library.read", "library.mark", "checks.run", "jobs.read"]}'
curl -H "Authorization: Bearer <secret>" http://<machine>:9118/api/library
```

`scout call permissions.list` says what each permission allows and which are grave. Give a key only what its work needs.

It sends the `secret` as `Authorization: Bearer ...`, from the home network to `http://<machine>:9118`, from anywhere else to `https://<machine>:9443`. That port answers with a certificate of its own, for the name `seadex-scout.internal`; a program checks it with `/data/tls-public/bundle.pem` instead of switching the check off. It lists the library with `GET /api/library` and starts a full check with `POST /api/checks/full`. `GET /api/reference` describes every call, its fields, its permission and its refusals as text, `GET /api/openapi.json` the same for programs. With `?mine=true` both name only the calls the key opens, which is much shorter. On the server `scout calls` lists all calls, and `scout calls library.list` explains one.

Grave permissions, such as `connections.edit`, are never given by accident and never taken unencrypted.

## Let Sonarr or Radarr fetch a release

```sh
scout call send.start '{"id": "<id from library.list>", "url": "<url of one of its releases>"}'
scout call releases.sent
```

Sonarr or Radarr searches its own indexers, so it needs one that finds SeaDex's releases, such as the feed above, and a download program. It fetches the release only when an indexer offers exactly this one, and only for this season or film. The search can take minutes: Sonarr 4 asks for every episode by itself. The job ends when the answer is known, and `releases.sent` keeps it:

| State | Meaning |
| --- | --- |
| `sent` | the server fetches it; with `already_loading` it did so before |
| `not_sent` | nothing was fetched, and `why` says why |
| `open` | the server was asked, and the answer got lost. The next check looks into its history. The app never asks a second time by itself |

| `why` | What to do |
| --- | --- |
| `not_offered` | no indexer of the server offers this release. Does it have one that does, such as the feed? |
| `read_otherwise` | the server takes it for another season or title. Send it by hand in the server |
| `search_failed` | the server answered the search with an error. Its log says more; try again later |
| `server_refused` | the server found it and did not take it. Is a download program set up there? |
| `away` | the server did not answer. Is it running? |
| `app_ended` | this app was stopped before it asked. Send it again |

## What is new

`library.list '{"new": ["yes"]}'` lists the lines for which SeaDex recommends other releases than before, when they are not in your library yet. `library.seen '{}'` marks them all as seen, `{"ids": [...]}` only some.

The app also tells you by itself, in one message per check: when SeaDex recommends something better than what you have, and when Sonarr or Radarr refuses its key. `messages.list` reads them, and each person chooses with `messages.wish_save` what they want to hear. `other_release` is off at first: it also tells of new picks for titles without a file, or where one of SeaDex's alternatives is there.

## When something does not work

`problems.list` says what is wrong right now, since when, and what helps: a library server that is away or refuses its key, SeaDex or the ID map that did not answer. A problem goes by itself at the first check that finds all well. While a source is away, the list and the feed keep what they had from it.

For an alarm program the app has numbers in Prometheus' form at `/metrics`, on a port of its own that answers only inside the container; `SEADEX_SCOUT_OPS=:9090` opens it to the containers beside it. They hold no titles. [docs/alerts.yaml](docs/alerts.yaml) is a ready rule: nothing was checked for two days.

## When you do not want a release

Mark the line as done. The list leaves it out, and it comes back by itself when SeaDex recommends other releases for it.

```sh
scout call library.done '{"ids": ["<id from library.list>"]}'
```

It takes up to 500 lines at once. `library.reopen` puts them back, and `library.list '{"done": ["yes"]}'` lists what is done. This tidies the list and nothing else: the feed still offers those releases, and a search in Sonarr or Radarr still finds them.

## When a title is matched wrongly

seadex-scout learns from a public ID map which season or film an entry of SeaDex is. Where the map is wrong, or silent, say it yourself. The entry's number stands at the end of its SeaDex address.

```sh
scout call corrections.try '{"anilist_id": 154587, "tvdb_id": 424536, "season_tvdb": 1}'
scout call corrections.save '{"anilist_id": 154587, "tvdb_id": 424536, "season_tvdb": 1}'
```

`try` shows the lines of the library before and after, and `beside` them other entries that stand in the same season already; it saves nothing. `save` counts at once; the feed follows with the next full check. A correction takes the place of all the map says about the entry, so name everything it needs:

| Field | What it says |
| --- | --- |
| `tvdb_id` | the series at TVDB, for Sonarr |
| `season_tvdb` | its season there |
| `season_kind` | `present`: one season; with `season_tvdb` 0 the specials. `absent`: the whole series |
| `tmdb_movies` | the films at TMDB, for Radarr |
| `anidb_id` | the anime at AniDB: the entry keeps what the map knows about its episodes |

`corrections.list` shows them beside what the map says, `corrections.remove '{"anilist_id": 154587}'` takes one back. `corrections.import` takes many at once: what the list gives, or the records of an `overrides.json` of version 2, as `{"items": [...]}` and without their old field `type`.

## Settings

| Read and save with | What it holds |
| --- | --- |
| `settings.get_connections`, `settings.save_connections` | Sonarr, Radarr, Prowlarr, AnimeBytes |
| `settings.get_checks`, `settings.save_checks` | `full_hours`, the hours between two full checks: 6 to 168. `quick_minutes`, the minutes between two quick checks: 15 to 1440, 0 for none. A quick check asks SeaDex only for what changed and reads nothing else |
| `settings.get_filters`, `settings.save_filters` | what to leave out: with `no_specials` the specials, and releases with a tag of SeaDex, such as `{"tag": "broken", "library": true, "feed": true}` in `skipped_tags` |

A save sends the whole section, and with it as `If-Match` the tag of what was read, so that nobody overwrites somebody else's change. The command that reads a section says which tag to send, and it goes into the JSON as in step 1:

```sh
scout call settings.save_checks '{"If-Match": "\"default\"", "full_hours": 48, "quick_minutes": 60}'
scout call settings.save_filters '{"If-Match": "\"default\"", "no_specials": true, "skipped_tags": []}'
```

Send every field, also those that stay as they are.

A change of connections or filters starts a full check by itself. `scout calls settings.save_filters` shows every field of a section. A secret that was read as `{"set": true}` is sent back like that and stays.

## Copies

A copy of all data is made after the first start and then every night at 3:30, in the time zone of the container (`TZ`), and stays for seven days in `/data/copies`. `scout call copy.start` makes one now; it ends after seven days too. It holds your keys in readable form. `scout call copies.list` lists them. To bring one back:

```sh
docker compose stop
docker compose run --rm seadex-scout restore            # lists them
docker compose run --rm seadex-scout restore <name>
docker compose up -d
```

## More

- [How the comparison and the titles of the feed work](docs/how-it-works.md). It describes the version on `main` where settings are named.
- [Contributing](CONTRIBUTING.md), [security](https://github.com/cplieger/seadex-scout/security/policy), [license](LICENSE) (GPL-3.0-or-later), [notices](THIRD_PARTY_NOTICES.md).

## Credits

- The anime ID map comes from [animap](https://github.com/cplieger/animap). `animap.json` is made available under the [Open Database License (ODbL) 1.0](https://opendatacommons.org/licenses/odbl/1-0/), and its contents under the [Database Contents License (DbCL) 1.0](https://opendatacommons.org/licenses/dbcl/1-0/). It contains information from [AniDB](https://anidb.net): which episodes exist, with their kind, number and AniDB episode id, the anime types and the MyAnimeList links, licensed under [CC BY-NC-SA 4.0](https://creativecommons.org/licenses/by-nc-sa/4.0/). TVDB data is provided by [TheTVDB](https://thetvdb.com): the series ids, season and episode numbers and episode ids. The TMDB movie ids are from [TMDB](https://www.themoviedb.org), and the AniList ids are from [AniList](https://anilist.co). The map started from earlier releases of animap, so it still contains information from [anime-offline-database](https://github.com/cedya77/anime-offline-database), made available under the ODbL 1.0 and the DbCL 1.0, and from [Anime-Lists](https://github.com/Anime-Lists/anime-lists). animap uses the TMDB API but is not endorsed or certified by TMDB.
- The way seadex-scout compares the release groups in a Sonarr or Radarr anime library with SeaDex follows [seadexarr](https://github.com/bbtufty/seadexarr).
- The indexer reads a release's tracker ID from its page URL and accepts only an ID made of digits. Both rules follow [seadexerr](https://github.com/Ryder-C/seadexerr), a Prowlarr indexer for SeaDex releases.

SeaDex, Sonarr, Radarr, Prowlarr, Nyaa and AnimeBytes are other people's projects and have nothing to do with this one. This project was built with AI assistance: a human decides what it does and is responsible for it.
