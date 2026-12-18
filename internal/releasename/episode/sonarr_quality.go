// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors
//
// Modified by cplieger on 17 Dec 2026: ported to Go from Sonarr v4.0.20.3014
// (commit cab419ad): QualityParser.cs and QualityFinder.cs, whose code is the
// same at 5.0.0.3119 (commit 5c6c271f), listed in THIRD_PARTY_NOTICES.md.

package episode

import (
	"strings"
	"time"
)

type qualityRules struct {
	version, rawHD, source, resolution, altResolution *regex
	codec, otherSource, animeBluray, animeWebDL       *regex
	remux                                             *regex
}

func compileQuality(t *table, timeout time.Duration) qualityRules {
	return qualityRules{
		version:       mustCompile(&t.qualityVersion, timeout),
		rawHD:         mustCompile(&t.qualityRawHD, timeout),
		source:        mustCompile(&t.qualitySource, timeout),
		resolution:    mustCompile(&t.qualityResolution, timeout),
		altResolution: mustCompile(&t.qualityAltResolution, timeout),
		codec:         mustCompile(&t.qualityCodec, timeout),
		otherSource:   mustCompile(&t.qualityOtherSource, timeout),
		animeBluray:   mustCompile(&t.qualityAnimeBluray, timeout),
		animeWebDL:    mustCompile(&t.qualityAnimeWebDL, timeout),
		remux:         mustCompile(&t.qualityRemux, timeout),
	}
}

// parseQuality is ParseQuality as far as it can throw: ParseQualityName's
// modifiers convert VersionRegex's version capture with Convert.ToInt32,
// which throws on a digit that is not ASCII.
func (q *qualityRules) parseQuality(c *clock, name string) error {
	if isNullOrWhiteSpace(name) {
		return nil
	}
	return q.modifiers(c, normalizedQualityName(trimSpace(name)))
}

func normalizedQualityName(name string) string {
	return trimSpace(strings.ReplaceAll(name, "_", " "))
}

// modifiers is ParseQualityModifiers' throw sites. Its ProperRegex and
// RepackRegex branches convert the same capture again, so the first
// conversion decides.
func (q *qualityRules) modifiers(c *clock, normalized string) error {
	m, ok, err := c.first(q.version, newText(normalized))
	if err != nil || !ok {
		return err
	}
	_, err = convertToInt32(groupString(m, "version"))
	return err
}

// known is ParseQualityName(bracket).Quality != Unknown for one whole match
// of CleanQualityBracketsRegex, brackets included, which no file extension
// ends. Every branch gives a known quality but one: a remux at 360p, 540p or
// 576p with no source match, for which QualityFinder has no BlurayRaw quality
// at 480 (QualityParser.cs:486).
func (q *qualityRules) known(c *clock, bracket string) (bool, error) {
	normalized := normalizedQualityName(bracket)
	if err := q.modifiers(c, normalized); err != nil {
		return false, err
	}
	t := newText(normalized)
	for _, re := range []*regex{q.rawHD, q.source} {
		if ok, err := c.isMatch(re, t); err != nil || ok {
			return ok, err
		}
	}
	if low, err := q.lowRemux(c, t); err != nil || low {
		return false, err
	}
	for _, re := range []*regex{q.resolution, q.altResolution, q.animeBluray, q.animeWebDL, q.otherSource} {
		if ok, err := c.isMatch(re, t); err != nil || ok {
			return ok, err
		}
	}
	m, ok, err := c.first(q.codec, t)
	if err != nil {
		return false, err
	}
	return ok && success(m, "x264") || knownSize(normalized), nil
}

// knownSize is ParseQualityName's last tests, on the frame size written out.
func knownSize(normalized string) bool {
	lower := strings.ToLower(normalized)
	return strings.Contains(normalized, "848x480") ||
		strings.Contains(lower, "1280x720") ||
		strings.Contains(lower, "1920x1080") ||
		strings.Contains(lower, "bluray720p") ||
		strings.Contains(lower, "bluray1080p") ||
		strings.Contains(lower, "bluray2160p")
}

// lowRemux reports a remux whose resolution is 360p, 540p or 576p and that
// neither anime rule reads, for a name with no raw-HD or source match.
func (q *qualityRules) lowRemux(c *clock, t text) (bool, error) {
	m, ok, err := c.first(q.resolution, t)
	if err != nil || !ok || !lowResolution(m) {
		return false, err
	}
	for _, re := range []*regex{q.animeBluray, q.animeWebDL} {
		if ok, err := c.isMatch(re, t); err != nil || ok {
			return false, err
		}
	}
	return c.isMatch(q.remux, t)
}

// lowResolution is ParseResolution's 360p, 540p or 576p.
func lowResolution(m match) bool {
	return success(m, "R360p") || success(m, "R540p") || success(m, "R576p")
}
