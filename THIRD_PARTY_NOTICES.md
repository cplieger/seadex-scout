# Third-party notices

seadex-scout holds no copied third-party code. It follows two upstream projects in design, each named at the line of ours that follows it.

## bbtufty/seadexarr

Design followed, no code included:

- The job itself follows [bbtufty/seadexarr](https://github.com/bbtufty/seadexarr)
  (GPL-3.0): walk a Sonarr/Radarr anime library, resolve each title to its SeaDex
  entry by AniList ID, and report where SeaDex recommends a better release than
  the file on disk. Ours is the comparison in `internal/compare/compare.go:136`
  (`Comparer.Compare`). The README's "Credits" section names the design seadex-scout
  follows.

## Ryder-C/seadexerr

Design followed, no code included:

- The tracker-id extraction in `internal/indexer/match.go:281` (`extractID`, with
  the digits-only check in `validTrackerID` at line 295) follows
  [Ryder-C/seadexerr](https://github.com/Ryder-C/seadexerr): read the id out of a
  tracker's page URL and accept it only when every character is a digit. That
  repository declares no license, carrying no LICENSE file and no `license` field
  in its `Cargo.toml`, so nothing from it is reproduced here.
