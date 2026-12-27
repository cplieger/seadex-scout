//go:build functional || seadex_scout_e2e

// Package fakeup serves in-process fakes of the upstreams seadex-scout calls,
// for the functional and e2e builds only: SeaDex's PocketBase entries
// collection, AniList's GraphQL endpoint, the animap release host, Sonarr and
// Radarr. Each fake answers in its upstream's wire shape from a JSON state,
// which its control endpoint, [ControlPath] on the fake's own origin, answers
// to a GET and replaces on a PUT, so a test in another process changes what
// the fake answers the same way a Go test's Set does.
package fakeup
