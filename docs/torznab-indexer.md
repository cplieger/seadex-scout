# Torznab feed setup

This page shows how to turn on seadex-scout's optional indexer, a [Torznab feed](how-it-works.md#the-indexer), and connect it to Prowlarr, Sonarr and Radarr. There is no separate command or container. The daemon starts the feed as soon as you give it a Prowlarr Torznab URL. Leave both URLs empty and the daemon opens no network port at all.

## 1. Point the feed at Prowlarr

In Prowlarr, add **Nyaa** and **AnimeBytes** as indexers if you have not. Each indexer's page shows its **Torznab Url**, such as `http://192.0.2.10:9696/1/api`. Its host must be an address seadex-scout can reach, such as Prowlarr's LAN address, not `localhost`. Copy both, and copy Prowlarr's API key from Prowlarr, Settings, General. Fill in the `indexer` section of `config.yaml` and restart:

```yaml
indexer:
  feed_api_key: "a-random-string"                     # generate with: openssl rand -hex 16
  nyaa_torznab_url: "http://192.0.2.10:9696/1/api"  # "" disables Nyaa
  ab_torznab_url: "http://192.0.2.10:9696/2/api"    # "" disables AnimeBytes
  prowlarr_api_key: "${SEADEX_SCOUT_PROWLARR_KEY}"    # secret, never logged
  ab_passkey: "${SEADEX_SCOUT_AB_PASSKEY}"            # AnimeBytes passkey; required for the AB RSS feed, "" leaves it off
```

The port is fixed at `9118`. It is not a config key. Add it to the seadex-scout service in `compose.yaml` so Sonarr and Radarr can reach it:

```yaml
    ports:
      - "9118:9118"
```

While you are in Prowlarr, change one setting on the **Nyaa** indexer. Under its advanced settings, set **Sort requested from site** to `seeders` instead of the default created date. Nyaa returns a single page of results and Prowlarr never asks for the pages behind it. Date-sorted results therefore bury older, well-seeded BD and batch releases beyond that first page. Sorting by seeders brings those up, so a search returns more SeaDex picks for older shows.

For searches, the download links are Prowlarr's own proxy links, so no passkey is needed. Prowlarr grabs with the credentials it holds. A search for a special episode also returns SeaDex's own releases for it, which link straight to Nyaa, or to AnimeBytes through your `ab_passkey`. Without the passkey, an `/ab` special search returns only what Prowlarr finds. The AnimeBytes RSS feed is the one exception. SeaDex never publishes AnimeBytes download links, so the feed builds them from your `ab_passkey`, the token in your AnimeBytes RSS or announce URL. Leave it empty and the `/ab` feed has nothing to offer, so it returns a clear error and Prowlarr's save test fails until you set it. Nyaa is public and needs nothing.

The passkey rides in the AnimeBytes feed's links, so keep the feed on your local network, as [Security](../README.md#security) explains.

The RSS check lists only releases SeaDex picks after seadex-scout first starts. Older ones reach Sonarr and Radarr through search. While a tracker's RSS check has nothing in the requested category, it returns one placeholder item titled `seadex-scout online - no curated releases yet`, so the save test in Prowlarr, Sonarr and Radarr passes on a fresh install. RSS sync skips it. Do not grab it from Prowlarr's search page, because the download fails and counts as an indexer failure. When real releases first replace it, Sonarr logs one warning that the RSS sync did not cover the period since 1970. You can ignore it.

## 2. Add the feed to Sonarr and Radarr

In Sonarr or Radarr, open Settings, Indexers, Add, and pick **Torznab** under Custom. Fill in these fields:

- The feed is per tracker. Set **URL** to the address Sonarr reaches seadex-scout at, with `/nyaa` for Nyaa and `/ab` for AnimeBytes, such as `http://192.0.2.10:9118/nyaa` and `http://192.0.2.10:9118/ab`, as two Torznab indexers. If Sonarr shares a Docker network with seadex-scout, `http://seadex-scout:9118/nyaa` works too. There is no combined endpoint. A path per tracker lets you choose each tracker's search types on its own, as [Per-tracker search gating](#per-tracker-search-gating) shows.
- Set **API Key** to the `indexer.feed_api_key` from step 1.
- Set **Categories** to `5070` (Anime) in Sonarr and `2000` (Movies) in Radarr. The feed tells Sonarr and Radarr apart by them, so keep each app to its own. An entry with a TMDB movie ID reaches Radarr under its own title. When it also has a TVDB ID and you have its series in Sonarr, Sonarr gets a second item under the series title and the episodes the map names, such as `Code Geass S00E04` or `Initial D S03E01`. When the map names no single run of its episodes, the entry reaches Radarr only, and it reaches Sonarr once animap places its episodes on TVDB.
- Tick **Anime Standard Format Search**. This is required. It makes Sonarr send the whole-season search the feed answers. Without it, Sonarr sends only single-episode searches, which the feed answers only for specials, and you get nothing else.

You can add the feed to Prowlarr instead and let Prowlarr sync it to Sonarr and Radarr. Either works, and there is no search loop. The Anime Standard Format Search option must still end up ticked on the indexer as Sonarr sees it.

## 3. Create two Custom Formats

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

## 4. Score them on your anime quality profile

Open Settings, Profiles, then the quality profile your anime uses. Under Custom Formats, give `SeaDex (best)` a high positive score, such as `100`, and `SeaDex (alt)` a lower one, such as `50`. Sonarr and Radarr then prefer SeaDex's pick among releases of the same quality. If you score other Custom Formats too, give `SeaDex (best)` more points than all of them together.

Two more settings in that profile decide whether a score can also replace a file you already have. In a new profile both stand in the way:

1. Tick **Upgrades Allowed**. It also lets Sonarr and Radarr replace a file whose quality is below **Upgrade Until** with any better quality the profile allows.
2. Set **Upgrade Until Custom Format Score** to a number that no file's total score reaches, such as `10000`. A new profile has `0`, and a file at or above this number is not replaced for its score.
3. Save the profile. If you already have releases SeaDex lists, set their flags first, as the next section shows.

### Files you already have

Sonarr and Radarr score a file by the indexer flags saved with it. A file you imported by hand, or grabbed before you added this feed, does not have SeaDex's flags. Once upgrades are on, Sonarr and Radarr can download SeaDex's pick again although you already have it. To prevent that, set the flags by hand:

1. In Sonarr, open the series and click **Manage Episodes**. In Radarr, open the movie and click **Manage Files**.
2. Tick the files that are exactly the release SeaDex lists as best. Do its alternatives in a second round, because they take other flags.
3. In the list at the bottom, choose **Select Indexer Flags**. Pick the two flags for that release from the first table in [Create two Custom Formats](#3-create-two-custom-formats). Your choice replaces the flags the files had, so pick the ones you want to keep again.
4. Click **Set Indexer Flags**.
5. Click **Import**, or **Apply** in Sonarr 5. This saves the flags and leaves the files where they are.

The flags stay on a file. When SeaDex later picks another release, clear them or change them to the ones for an alternative. Otherwise Sonarr and Radarr can keep the old file, because both releases have the same score.

### Revisions and quality in the titles

An RSS title takes the release's revision, a `v2`, `PROPER` or `REPACK`, by the rule [How seadex-scout works](how-it-works.md#revisions) describes, where the title has a place for it. That holds even when only one reissued episode of a pack carries it. A tracker's own title for a pack gets the revision only when it names the whole season, such as `S01`.

Sonarr or Radarr can then upgrade a v1 it already holds from the same group. Whether it does depends on the **Propers and Repacks** setting under Settings, Media Management. `Prefer and Upgrade` upgrades automatically. The other two choices leave the upgrade to you.

The titles seadex-scout writes, for RSS items and the series-titled items such as `S00Exx`, name each release's source and Remux whenever its file names show them with a resolution, or show a DVD. The qualities your profile leaves out then hold for SeaDex's releases too. A release whose names show a resolution and no source or Remux reads to Sonarr as HDTV at that resolution.

## Series in another episode order

Sonarr 5 lets you number a series in another episode order than TheTVDB's aired one, such as a DVD or book order. Sonarr then reads a release's season and episode numbers in that order. The feed's own labels come from TheTVDB's aired seasons, and a release's file names often number its episodes the same way, so for such a series the feed writes no season or episode label at all.

While the rule holds, an RSS item seadex-scout titles itself is served only under the series title with no numbers, and only when both Sonarr 4 and 5 read that title as the series and nothing else. Sonarr does not grab such an item. A release with no such title is held back from RSS, for example one with no series title, or one whose series title and resolution Sonarr reads as another series. A search result keeps the tracker's own release title, which Sonarr reads as it reads any indexer's. The feed serves no second series-titled item, such as `S00Exx`, for a film or special filed under the series either, and does not answer a Sonarr search for one of its specials from SeaDex's own list, because that special number is TheTVDB's and could name another episode in Sonarr's order. Sonarr can still grab the series' episodes and specials when it parses their own names; a film filed under the series reaches only Radarr.

The rule covers every series the Sonarr you configure in seadex-scout lists, including the ones `arr_tags` leaves out of the comparison. seadex-scout reads each series' order at every full pass, and the feed that pass writes already follows it. Once it has seen a series in another order, the rule holds until a clean full pass lists that series in the aired order again, and the whole feed follows from that pass.

A clean pass is one in which every Sonarr and Radarr read succeeded and no arr's library shrank below half its last size, unless seadex-scout has just accepted the smaller library. A short or empty Sonarr list does not lift the rule, nor does deleting the series from Sonarr or removing Sonarr from seadex-scout's configuration, because none of them shows the series' order.

A Sonarr series list that a pass read in full still puts a series under the rule when a later read in that pass fails, such as the tags, an episode read or the Radarr library. It lifts the rule only on a clean pass, because a failure can mean that another Sonarr now answers the URL, and that Sonarr may number the series in another order. So a series that Sonarr moves back to the aired order stays under the rule until the next clean pass. A pass that could not read the Sonarr list changes nothing. A pass that a shutdown stopped after the Sonarr list still saves the series that list put under the rule, so they are under it from the first feed the restarted seadex-scout builds. Removing `state.json` clears what seadex-scout remembers. Until seadex-scout has read a Sonarr, it knows no order, and the feed labels every series in TheTVDB's aired seasons.

An item already in the feed for such a series whose release left SeaDex keeps its title when it is a film and loses its second series-titled item. Any other such item leaves the feed for good, since its title may carry an aired season label and seadex-scout cannot write it again. An item whose release SeaDex still lists but that the feed cannot build again under the rule is held back instead. Once a pass builds it again, such as the first clean full pass that lists the series in the aired order, it is served again under its first-seen time, until its 14 days in the feed are over. Sonarr or Radarr may already have read past that time in its RSS sync and miss it; a search still finds it.

To swap an RSS item's title for the tracker's real release title, seadex-scout looks the release up on Nyaa in the daily full pass. For such a series it searches by the series title alone, without a season, so the lookup returns more results to sort through. Once the lookup finds the release, its RSS item carries the tracker's title as the tracker wrote it, with any season or episode numbers it names. seadex-scout writes no numbers into that title under the rule. It can still add the release's revision, such as `v2`, after the tracker's numbers, and for a season pack only when that title names the whole season. The lookup never changes which releases the feed offers.

## Per-tracker search gating

You can use a tracker for some search types only, for example public Nyaa for manual searches and AnimeBytes for everything. Do it with the per-indexer flags in Sonarr or Radarr. They already enforce **Enable RSS**, **Enable Automatic Search** and **Enable Interactive Search** per indexer, and they are the only component that can. A Torznab request never says which type of search sent it, and only RSS, the recent-releases check with no search term, can be told apart. So the feed puts each tracker on its own path and lets Sonarr and Radarr decide when to use each one:

| Feed | Path | Or subdomain |
| --- | --- | --- |
| Nyaa | `…/nyaa` | `nyaa.example.com` |
| AnimeBytes | `…/ab` | `ab.example.com` |

Add the two feeds as two Torznab indexers, each with Anime Standard Format Search ticked, then set their flags under Settings, Indexers. To make Nyaa manual-only, untick **Enable RSS** and **Enable Automatic Search** on the Nyaa indexer and leave the AnimeBytes one fully enabled. Adding them through Prowlarr with a sync profile works too. The flags must end up on the indexer as Sonarr and Radarr see it.

If seadex-scout runs apart from Sonarr and Radarr behind a reverse proxy, the subdomain form is simpler than the path. Point `nyaa.example.com` and `ab.example.com` at the one port `9118`, and the feed picks the tracker from the hostname, with no path rewrite and no second port. The proxy must pass the `Host` header through unchanged. Caddy's `reverse_proxy` does this by default. In nginx, add `proxy_set_header Host $host;`, because its default sends the upstream's own name.
