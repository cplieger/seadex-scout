// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

// Package episode reads the season and episode facts in a release name the
// way a given Sonarr line reads them: every rule of the line's
// ReportTitleRegex that matches, each reported capture in group order with
// its byte span when the name as given holds it unchanged, the line's own
// decode of each, and which reading the line returns. It runs Sonarr's
// patterns as written in regexp2 and ports Sonarr's C# line by line, quirks
// included. It decides nothing: a consumer applies its own policy.
//
// A name a set cannot read the way its Sonarr line does is refused with a
// ReadReason, never guessed: over MaxNameLen bytes, invalid UTF-8, a rune the
// engines read differently, or a call over its time budget.
//
// Each set reads as its Sonarr line does on an en-US host, the culture its
// recorded answers come from: Sonarr's culture-sensitive steps (the file
// extension compare, the search for "Special") can read some names
// otherwise on a host with another culture.
//
// The package is licensed GPL-3.0-or-later; the files holding Sonarr's
// patterns or a port of its code also carry Sonarr's GPL-3.0-only grant.
package episode
