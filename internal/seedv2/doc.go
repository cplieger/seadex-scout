// Package seedv2 is the headless upgrade from v2: on a store that has never
// held settings, it seeds the settings, the overrides and the feed key from
// v2's config.yaml and overrides.json, and the connections from SONARR_URL
// and RADARR_URL, through the write functions the UI's saves call. Only
// build.go imports it.
//
// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).
package seedv2
