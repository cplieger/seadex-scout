# Contributing to seadex-scout

The [shared rules](https://github.com/cplieger/.github/blob/main/CONTRIBUTING.md) for commits, releases, synced files and checks apply here.

## Scope

- A direct push to a download client is out of scope: Sonarr and Radarr decide what is fetched.
- A matching change is judged first by the false findings it adds. A mapping rule must hold for every title the sources describe. Code never special-cases one show.

## Rules

- **Nothing known is never "nothing there".** A source that did not answer keeps its last list, and every answer built on it says so.
- **What a person decided is kept, what a check can read again may be emptied.** A new table goes into the group it belongs to (`internal/app/store.go`). A stored field that is removed or changes its meaning needs a step, see [bolttable's guide](https://github.com/cplieger/bolttable/blob/main/docs/updates.md).
- **A call, a field or a permission is a promise.** Add one rather than rename one, and raise `APIVersion` in `internal/app/app.go`.
- **`openapi.json` is written, not edited:** `go generate` after a change to a call, its types or their comments. A test fails when it is out of date.
- `tests/real/run.sh` follows the README beside a real Sonarr 4 and 5. It needs Docker; run it on a machine that is thrown away.
