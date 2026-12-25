// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

// Package episode reads the season and episode facts in a release name the
// way a given Sonarr line reads them: every matching rule of the line's
// ReportTitleRegex, each reported capture in group order with its byte span
// where the name as given holds it unchanged, the line's own decode of each,
// and the reading the line returns. It runs Sonarr's patterns as written in
// regexp2 and ports Sonarr's C# line by line, quirks included, and decides
// nothing: a consumer applies its own policy.
//
// A name a set cannot read as its Sonarr line does is refused with a
// ReadReason, never guessed. Each set reads as its line does under en-US,
// the culture of its recorded answers; under another, the file extension
// compare and the search for "Special" can read some names otherwise.
//
// The package is licensed GPL-3.0-or-later; the files holding Sonarr's
// patterns or a port of its code also carry Sonarr's GPL-3.0-only grant.
package episode
