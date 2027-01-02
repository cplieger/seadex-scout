# Torznab feed setup

This page shows how to turn on seadex-scout's optional indexer, a [Torznab feed](how-it-works.md#the-indexer), and connect it to Prowlarr, Sonarr and Radarr. There is no separate command or container. The feed is on port `29302`, and serves once it has a feed key and a Prowlarr Torznab URL. Until then, a request to `/nyaa` or `/ab` gets an "API Disabled" error naming what is missing: a Prowlarr Torznab URL or a feed key.

## 1. Point the feed at Prowlarr

In Prowlarr, add **Nyaa** and **AnimeBytes** as indexers if you have not. Each indexer's page shows its **Torznab Url**, such as `http://192.0.2.10:9696/1/api`. Its host must be an address seadex-scout can reach, such as Prowlarr's LAN address, not `localhost`. Copy both, and copy Prowlarr's API key from Prowlarr, Settings, General. Save the key and your AnimeBytes passkey in Settings, Indexer. The passkey is needed for the AnimeBytes RSS feed, and leaving it empty keeps that feed off.

Then set the Nyaa and AnimeBytes Torznab URLs in Settings, Indexer, such as `http://192.0.2.10:9696/1/api` and `http://192.0.2.10:9696/2/api`. An empty URL turns that tracker off. A save applies from the next request, with no restart.

The feed is on port `29302`, which `PLAIN_LISTEN_ADDR` moves. The [`compose.yaml`](../compose.yaml) in the quick start already publishes it, so Sonarr and Radarr can reach the feed. A compose file from an earlier version needs these lines in the seadex-scout service:

```yaml
    ports:
      - "29302:29302"
```

While you are in Prowlarr, change one setting on the **Nyaa** indexer. Under its advanced settings, set **Sort requested from site** to `seeders` instead of the default created date. Nyaa returns a single page of results and Prowlarr never asks for the pages behind it. Date-sorted results therefore bury older, well-seeded BD and batch releases beyond that first page. Sorting by seeders brings those up, so a search returns more SeaDex picks for older shows.

For searches, the download links are Prowlarr's own proxy links, so no passkey is needed. Prowlarr grabs with the credentials it holds. A search for a special episode also returns SeaDex's own releases for it, which link straight to Nyaa, or to AnimeBytes through your passkey. Without the passkey, an `/ab` special search returns only what Prowlarr finds. The AnimeBytes RSS feed is the one exception. SeaDex never publishes AnimeBytes download links, so the feed builds them from the AnimeBytes passkey in Settings, Indexer, the token in your AnimeBytes RSS or announce URL. A passkey saved in Settings applies from the next request. Leave it empty and the `/ab` feed has nothing to offer, so it returns a clear error and Prowlarr's save test fails until you set it. Nyaa is public and needs nothing.

The AnimeBytes feed's links contain your passkey, and Prowlarr's own links contain your Prowlarr API key. Keep the feed on your local network, as [Security](../README.md#security) explains.

The RSS check lists only releases SeaDex picks after seadex-scout first starts. Older ones reach Sonarr and Radarr through search. While a tracker's RSS check has nothing in the requested category, it returns one placeholder item titled `seadex-scout online - no curated releases yet`, so the save test in Prowlarr, Sonarr and Radarr passes on a fresh install. RSS sync skips it. Do not grab it from Prowlarr's search page, because the download fails and counts as an indexer failure. When real releases first replace it, Sonarr logs one warning that the RSS sync did not cover the period since 1970. You can ignore it.

## 2. Create a feed key

Sonarr, Radarr and Prowlarr send a feed key with every request. A missing or wrong key gets `<error code="100" description="Incorrect user credentials"/>`, which Sonarr, Radarr and Prowlarr show as an invalid API key ([When the feed refuses a request](#when-the-feed-refuses-a-request) lists every refusal in order). In Settings, Indexer, press **Create feed key**, name the key after the app that will hold it, such as `Sonarr`, and copy the key the dialog shows. It is shown once. Afterwards the list shows only its first and last characters. You can use one key for every app, or create one per app, so each app's reads are listed apart and one app's key can be revoked alone. A feed added through Prowlarr reaches seadex-scout only from Prowlarr, so it needs one key. Two keys in use cannot have the same name, even in a different case.

A key works from its creation, with no restart. **Revoke** stops it at its next request, which gets the same invalid API key answer, or "API Disabled" when no other feed key is left. The feed keys of a [backup that comes back](../README.md#bring-a-backup-back) on a new server are revoked too. An API key made on the Account page never reads the feed, and a feed key never opens the web UI.

## 3. Add the feed to Sonarr and Radarr

In Sonarr or Radarr, open Settings, Indexers, Add, and pick **Torznab** under Custom. Fill in these fields:

- The feed is per tracker. Set **URL** to the address Sonarr reaches seadex-scout at, with `/nyaa` for Nyaa and `/ab` for AnimeBytes, such as `http://192.0.2.10:29302/nyaa` and `http://192.0.2.10:29302/ab`, as two Torznab indexers. If Sonarr shares a Docker network with seadex-scout, `http://seadex-scout:29302/nyaa` works too once `https://seadex-scout` is among [the other names of seadex-scout](hardening.md#the-names-of-seadex-scout). The feed answers only an IP address, `localhost` and these names, as the web UI does, and answers any other host name with `<error code="900">` naming both remedies. A feed added through Prowlarr follows the same rule for the address Prowlarr calls. There is no combined endpoint. A path per tracker lets you choose each tracker's search types on its own, as [Per-tracker search gating](#per-tracker-search-gating) shows.
- Set **API Key** to the feed key from step 2.
- Set **Categories** to `5070` (Anime) in Sonarr and `2000` (Movies) in Radarr. The feed tells Sonarr and Radarr apart by them, so keep each app to its own. An entry with a TMDB movie ID reaches Radarr under its own title. When it also has a TVDB ID and you have its series in Sonarr, Sonarr gets a second item under the series title and the episodes the map names, such as `Code Geass S00E04` or `Initial D S03E01`. When the map names its episodes and the release is not exactly one run of them, the second item carries the film's own title, or that of another entry that is no film and lists the same release. When the map names no episode for it, the entry reaches Radarr only, and it reaches Sonarr once animap places its episodes on TVDB.
- Tick **Anime Standard Format Search**. This is required. It makes Sonarr send the whole-season search the feed answers. Without it, Sonarr sends only single-episode searches, which the feed answers only for specials, and you get nothing else.

The RSS feed lists only the releases SeaDex adds after the feed first starts. On that first start, and again if you start a new store, the feed records every release SeaDex lists at that moment as already offered and serves none of them over RSS, so Sonarr and Radarr do not grab the whole SeaDex list at once. Searches still find those releases. The feed is kept in the store, so after a restart it serves at once what it served before.

You can add the feed to Prowlarr instead and let Prowlarr sync it to Sonarr and Radarr. Either works, and there is no search loop. The Anime Standard Format Search option must still end up ticked on the indexer as Sonarr sees it.

To check the connection, use **Test** on the indexer in Sonarr, Radarr or Prowlarr. Their test reads the URL, the port, the proxy and the key the caller really holds. In seadex-scout, the list of feed keys in Settings, Indexer shows when each key was last used since the last restart.

## When Sonarr runs on the same server

Port `29302` answers only to another machine of your home network. A Sonarr on the same server can come through the published port, and then every such caller seems to be the gateway of the container's network. seadex-scout refuses it with an error that says so. The same happens on Docker setups that hide where a caller comes from, such as Docker Desktop. Use one of these ways:

- Put Sonarr and seadex-scout in one Docker network, and give Sonarr the address `http://seadex-scout:29302/nyaa`. Add `https://seadex-scout` to [the other names of seadex-scout](hardening.md#the-names-of-seadex-scout). This is the simplest way when both are in one compose file.
- Give Sonarr the HTTPS address, such as `https://192.0.2.10:29300/nyaa`. In Sonarr, under Settings, General, set **Certificate Validation** to **Disabled for Local Addresses**, because the certificate is seadex-scout's own.

The same goes for Radarr and Prowlarr.

## When the feed refuses a request

The feed runs its checks in the order of this table, and the first check that fails answers the request. Every refusal but the store's is a Torznab error document: an XML declaration and one `<error>` element, sent as `application/xml`. Sonarr, Radarr and Prowlarr read an error only on a `200` answer, so a refusal uses `200` unless the table names another status.

| Check | Request | Code | Description | Status |
| --- | --- | --- | --- | --- |
| Host | A host name the feed does not answer on | `900` | names the IP address and where you add a name | `200` |
| Plain HTTP | A caller on port `29302` that is not another machine of your home network | `900` | says that the feed answers there only to the home network | `200` |
| Path | A path with a doubled slash or a `.` or `..` segment, such as `/nyaa//api` | `900` | `request path is not canonical` | `200` |
| Store | Any request while the store cannot be opened | none: plain text, not a Torznab answer | names the fault | `503` |
| Setup | Any request while no Prowlarr Torznab URL is set | `910` | `API Disabled:` and the step to take. While seadex-scout's data is gone it says that, because the settings of the feed went with it | `200` |
| Key | A request without a key past the first 10 in a burst | `900` | `Request limit reached` | `429`, with `Retry-After` |
| Key | Any request with a key, the right one too, from an address that sent [ten wrong keys](hardening.md#wrong-feed-keys) within 15 minutes | `900` | `Request limit reached` | `429`, with `Retry-After` |
| Key | Any request while no feed key exists | `910` | `API Disabled:` and the step to take | `200` |
| Key | No `apikey`, a wrong or revoked one, or a web UI API key | `100` | `Incorrect user credentials` | `200` |
| Key | Any request while the feed keys cannot be read | `900` | `the feed keys could not be read` | `503`, with `Retry-After: 5` |
| Function | No `t` parameter | `200` | `Missing parameter: t` | `200` |
| Function | A `t` the feed does not offer, such as `music` or `details` | `203` | `Function not available` | `200` |
| Function | A `t` the Newznab API does not define | `202` | `No such function` | `200` |
| Passkey | An AnimeBytes RSS check with no passkey set, while the AnimeBytes Torznab URL is set | `900` | names the missing passkey | `200` |
| Answer | A search Prowlarr failed to answer, or an internal error while answering | `900` | names the failure | `200` |
| Answer | A search or RSS check while the stored feed is unreadable and no check has published since | `900` | names what could not be read | `503`, with `Retry-After: 5` |

The feed serves `t=caps`, `search`, `tvsearch` and `movie`, and the spellings `tv-search`, `movie-search` and `moviesearch`.

## 4. Create two Custom Formats

Every item the feed marks carries two signals. Its `downloadvolumefactor` names the tier, and a `scene` tag sits beside it. The factor is the share of a download a tracker counts, so Sonarr and Radarr name it by the share that is free. A factor of `0.75` is 25% freeleech, recorded as `Freeleech25`, and `0.25` is 75% freeleech, recorded as `Freeleech75`. Sonarr and Radarr record both signals as Indexer Flags:

| Marked as | `downloadvolumefactor` | Sonarr flags | Radarr flags |
| --- | --- | --- | --- |
| SeaDex best | `0.75` | `Freeleech25`, `Scene` | `G Freeleech25`, `G Scene` |
| SeaDex alt | `0.25` | `Freeleech75`, `Scene` | `G Freeleech75`, `G Scene` |

Open Settings, Custom Formats, Add. Give each Custom Format two conditions of type **Indexer Flag**, and tick **Required** on both:

| Custom Format | Sonarr conditions | Radarr conditions |
| --- | --- | --- |
| `SeaDex (best)` | `Freeleech25` + `Scene` | `G Freeleech25` + `G Scene` |
| `SeaDex (alt)` | `Freeleech75` + `Scene` | `G Freeleech75` + `G Scene` |

Leave **Negate** unticked. Require both flags because some trackers use real 25% and 75% freeleech, OldToonsWorld among them, and their own releases then carry `Freeleech25` or `Freeleech75` too. The Cardigann definitions most Prowlarr and Jackett trackers use cannot set the Scene flag at all. Of Prowlarr's built-in indexers, only GreatPosterWall, a movie tracker, can set Scene beside a 25% or 75% factor.

A Custom Format with only the tier flag, `Freeleech25` or `Freeleech75` alone, still matches every item the feed marks. It also matches those trackers' freeleech releases.

## 5. Score them on your anime quality profile

Open Settings, Profiles, then the quality profile your anime uses. Under Custom Formats, give `SeaDex (best)` a high positive score, such as `100`, and `SeaDex (alt)` a lower one, such as `50`. Sonarr and Radarr then prefer SeaDex's pick among releases of the same quality. If you score other Custom Formats too, give `SeaDex (best)` more points than all of them together.

Two more settings in that profile decide whether a score can also replace a file you already have. In a new profile both stand in the way:

1. Tick **Upgrades Allowed**. It also lets Sonarr and Radarr replace a file whose quality is below **Upgrade Until** with any better quality the profile allows.
2. Set **Upgrade Until Custom Format Score** to a number that no file's total score reaches, such as `10000`. A new profile has `0`, and a file at or above this number is not replaced for its score.
3. Save the profile. If you already have releases SeaDex lists, set their flags first, as the next section shows.

### Files you already have

Sonarr and Radarr score a file by the indexer flags saved with it. A file you imported by hand, or grabbed before you added this feed, does not have SeaDex's flags. Once upgrades are on, Sonarr and Radarr can download SeaDex's pick again although you already have it. To prevent that, set the flags by hand:

1. In Sonarr, open the series and click **Manage Episodes**. In Radarr, open the movie and click **Manage Files**.
2. Tick the files that are exactly the release SeaDex lists as best. Do its alternatives in a second round, because they take other flags.
3. In the list at the bottom, choose **Select Indexer Flags**. Pick the two flags for that release from the first table in [Create two Custom Formats](#4-create-two-custom-formats). Your choice replaces the flags the files had, so pick the ones you want to keep again.
4. Click **Set Indexer Flags**.
5. Click **Import**, or **Apply** in Sonarr 5. This saves the flags and leaves the files where they are.

The flags stay on a file. When SeaDex later picks another release, clear them or change them to the ones for an alternative. Otherwise Sonarr and Radarr can keep the old file, because both releases have the same score.

### Revisions and quality in the titles

An RSS item whose newest file carries a newer revision of the release, a `v2`, `PROPER` or `REPACK`, has that revision in its title where the title has a place for it. That holds even when only one reissued episode of a pack carries it. Sonarr or Radarr can then upgrade a v1 it already holds from the same group. Whether it does depends on the **Propers and Repacks** setting under Settings, Media Management. `Prefer and Upgrade` upgrades automatically. The other two choices leave the upgrade to you.

The titles seadex-scout writes, for RSS items and the series-titled items such as `S00Exx`, name each release's Remux whenever its file names show it, and its source when they also show a resolution, or show a DVD. The qualities your profile leaves out then hold for SeaDex's releases too. A release whose names show a resolution and no source or Remux reads to Sonarr as HDTV at that resolution.

## Series in another episode order

Sonarr 5 lets you number a series in another episode order than TheTVDB's aired one, such as a DVD or book order. The feed translates nothing, so season 1 is season 1. A season or episode it takes from the ID map is TheTVDB's aired one, also in the second item of a film or special, such as `S00E04`, and in the answers to a Sonarr search for one of the series' specials. Numbers the map does not place stay as the file names or the tracker's title give them. Sonarr reads all of them in the series' own order, so for such a series a label can name another episode there, and a search for one special can miss it. The report, unlike the feed, compares such a series on its own order's episodes, as [Series in another episode order](how-it-works.md#series-in-another-episode-order) explains.

## Per-tracker search gating

You can use a tracker for some search types only, for example public Nyaa for manual searches and AnimeBytes for everything. Do it with the per-indexer flags in Sonarr or Radarr. They already enforce **Enable RSS**, **Enable Automatic Search** and **Enable Interactive Search** per indexer, and they are the only component that can. A Torznab request never says which type of search sent it, and only RSS, the no-query recent-releases check, can be told apart. So the feed puts each tracker on its own path and lets Sonarr and Radarr decide when to use each one:

| Feed | Path | Or subdomain |
| --- | --- | --- |
| Nyaa | `…/nyaa` | `nyaa.example.com` |
| AnimeBytes | `…/ab` | `ab.example.com` |

Add the two feeds as two Torznab indexers, each with Anime Standard Format Search ticked, then set their flags under Settings, Indexers. To make Nyaa manual-only, untick **Enable RSS** and **Enable Automatic Search** on the Nyaa indexer and leave the AnimeBytes one fully enabled. Adding them through Prowlarr with a sync profile works too. The flags must end up on the indexer as Sonarr and Radarr see it.

If seadex-scout runs behind a reverse proxy, a name per tracker is simpler than the path. Point `nyaa.example.com` and `ab.example.com` at your proxy, and the proxy at seadex-scout. The feed picks the tracker from the name, with no path to rewrite. Enter both names, such as `https://nyaa.example.com`, and the proxy's address as [Security](hardening.md#the-names-of-seadex-scout) shows. The names work through a listed proxy and over HTTPS. On port `29302` without a proxy, only the paths `/nyaa` and `/ab` lead to the feed. The proxy must pass the `Host` header through unchanged. Caddy's `reverse_proxy` does this by default. In nginx, add `proxy_set_header Host $host;`, because its default sends the upstream's own name.
