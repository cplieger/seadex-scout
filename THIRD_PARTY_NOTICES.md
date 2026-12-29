# Third-party notices

The program links the `upstream` package of
[releasename](https://github.com/cplieger/releasename), which holds code of
Sonarr and Radarr (GPL-3.0-only) and TRaSH Guides' custom formats (MIT). Its
license and notices are in the image under
`/usr/share/licenses/github.com/cplieger/releasename/upstream/`.

No third-party code is included in this repository. Three upstream projects are
followed in design only, so no license text is reproduced here.

Each is named at the line of ours that follows it:

- The job itself follows [bbtufty/seadexarr](https://github.com/bbtufty/seadexarr)
  (GPL-3.0): walk a Sonarr/Radarr anime library, resolve each title to its SeaDex
  entry by AniList ID, and report where SeaDex recommends a better release than
  the file on disk. Ours is the comparison in `internal/compare/compare.go:176`
  (`Comparer.Compare`). The README's "Credits" section names the design seadex-scout
  follows.
- The tracker-id extraction in `internal/indexer/match.go:281` (`extractID`, with
  the digits-only check in `validTrackerID` at line 295) follows
  [Ryder-C/seadexerr](https://github.com/Ryder-C/seadexerr): read the id out of a
  tracker's page URL and accept it only when every character is a digit. That
  repository declares no license, carrying no LICENSE file and no `license` field
  in its `Cargo.toml`, so nothing from it is reproduced here.
- The search-title key in `internal/indexer/twin.go:242` (`seriesQueryKey`, with
  `cutLeadingThe`, `isDotNetWordRune` and `removeAccents` below it) follows
  [Sonarr](https://github.com/Sonarr/Sonarr/blob/cab419ade8ac7fcab5bf80394ee492abd35d5f5a/src/NzbDrone.Core/IndexerSearch/Definitions/SearchCriteriaBase.cs#L28-L42)
  (GPL-3.0): the clean title Sonarr puts in a search query, so a special search
  finds the series it names.
