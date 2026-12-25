// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// spanSeeds are FuzzRead_spans' seeds; TestSpanSeeds holds each to a reading.
var spanSeeds = []string{
	"Series.Title.S06E01b.Fade.Out.Fade.in.Part.2.1080p.DSNP.WEB-DL.AAC2.0.H.264-FLUX",
	"[Grp][中文][Show Name S02][05][1080p]",
	"puorG-462x.VTDH.p027.20E10S.wohS",
	"One Piece - 1234 [1080p]",
	"[SubDESU]_Show_One_07_(1280x720_x264-AAC)_[6B7FD717]",
	"Series.Title.2015.09.07.Part.2.720p.HULU.WEBRip.AAC2.0.H.264-Sonarr",
	"Show S０１E０２ 1080p",
	"【Grp】 Show - 05 【1080p】",
	"Show.1x05x06.720p.HDTV-Grp",
	"Show [01-02] [1080p] [ABCDEF12]",
	"Series T Se.3 afl.3 en 4",
	"Show [HDTV][Cap.101-102]",
}

// FuzzRead_spans: on both sets, Read never panics; every given span lies
// inside the name on rune boundaries and slices to its working text after the
// reader's one-to-one substitutions (a season title's to its text as given);
// every number has a form and a marker; a given marker is the number itself
// for the dash and bare forms and otherwise ends where the number does and
// starts before it, on a rune its form reads, with no digit before the number
// but an x form's bare season at its start; an absent span holds no text; at
// most one reading is chosen; a reading's TitleKey is TitleKey of its title.
func FuzzRead_spans(f *testing.F) {
	for _, s := range spanSeeds {
		f.Add(s)
	}
	brackets := strings.NewReplacer("【", "[", "】", "]")
	title := strings.NewReplacer("【", "[", "】", "]", ".", " ", "_", " ")
	asGiven := strings.NewReplacer()
	f.Fuzz(func(t *testing.T, name string) {
		inName := func(what string, sp Span) {
			if sp.Start < 0 || sp.Start > sp.End || sp.End > len(name) || !utf8.ValidString(name[sp.Start:sp.End]) {
				t.Fatalf("%s span %+v outside %q", what, sp, name)
			}
		}
		check := func(what string, sp Span, raw string, sub *strings.Replacer) {
			switch sp.Origin {
			case OriginNone:
				if raw != "" {
					t.Fatalf("%s %q has no span", what, raw)
				}
			case OriginGiven:
				inName(what, sp)
				if src := sub.Replace(name[sp.Start:sp.End]); src != raw {
					t.Fatalf("%s span %+v holds %q, working text %q", what, sp, src, raw)
				}
			}
		}
		for _, set := range []Set{SetSonarrV4, SetSonarrV5} {
			got := Read(t.Context(), set, name)
			check("subgroup", got.Subgroup.Span, got.Subgroup.Value, brackets)
			check("crc", got.CRC.Span, got.CRC.Value, brackets)
			chosenCount := 0
			for _, rd := range got.Readings {
				if rd.Chosen {
					chosenCount++
				}
				if rd.Rule == -1 {
					check("season title", rd.Title.Span, rd.Title.Value, asGiven)
				} else {
					check("title", rd.Title.Span, rd.Title.Value, title)
				}
				if key, err := TitleKey(t.Context(), set, rd.Title.Value); err == nil && key != rd.TitleKey {
					t.Fatalf("%v rule %d: key %q, TitleKey of %q is %q", set, rd.Rule, rd.TitleKey, rd.Title.Value, key)
				}
				check("subgroup", rd.Info.Subgroup.Span, rd.Info.Subgroup.Value, brackets)
				check("hash", rd.Info.ReleaseHash.Span, rd.Info.ReleaseHash.Value, brackets)
				for _, tok := range rd.Captures {
					check("capture", tok.Span, tok.Raw, brackets)
					if numeric[tok.Capture] {
						checkMarker(t, name, tok)
					}
				}
			}
			if chosenCount > 1 || (chosenCount == 1) != (got.Outcome == OutcomeRead) {
				t.Fatalf("%v: %d chosen readings, outcome %v", set, chosenCount, got.Outcome)
			}
		}
	})
}

// numeric is the set of number captures.
var numeric = func() map[Capture]bool {
	out := map[Capture]bool{}
	for _, gc := range groupCaptures {
		out[gc.capture] = gc.number
	}
	return out
}()

func checkMarker(t *testing.T, name string, tok Token) {
	t.Helper()
	if tok.Form < FormSPrefix || tok.Form > FormOther || tok.Marker.Origin == OriginNone {
		t.Fatalf("number %q: form %v, marker %+v", tok.Raw, tok.Form, tok.Marker)
	}
	alone := tok.Form == FormDash || tok.Form == FormBare
	if alone && tok.Marker != tok.Span {
		t.Fatalf("marker %+v form %v for number %+v", tok.Marker, tok.Form, tok.Span)
	}
	if alone || tok.Marker.Origin != OriginGiven {
		return
	}
	if tok.Marker.Start < 0 || tok.Marker.Start > tok.Marker.End || tok.Marker.End > len(name) || !utf8.ValidString(name[tok.Marker.Start:tok.Marker.End]) {
		t.Fatalf("marker span %+v outside %q", tok.Marker, name)
	}
	if tok.Span.Origin != OriginGiven || tok.Marker.End != tok.Span.End || tok.Marker.Start >= tok.Span.Start {
		t.Fatalf("marker %+v form %v for number %+v", tok.Marker, tok.Form, tok.Span)
	}
	lead := name[tok.Marker.Start:tok.Span.Start]
	if tok.Form == FormX {
		lead = strings.TrimLeftFunc(lead, unicode.IsDigit) // the bare season an x form's marker starts at (1x05)
	}
	if !markerStart(tok.Form, lead) || strings.ContainsFunc(lead, unicode.IsDigit) {
		t.Fatalf("marker %q: form %v reads no such start, or a digit before the number", name[tok.Marker.Start:tok.Marker.End], tok.Form)
	}
}

// markerStart reports whether a marker's first rune is one its form reads:
// its symbol, the s of S02, the e or x of E05, xE05 and an x form, or a
// word's or one-letter prefix's letter.
func markerStart(f Form, s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	switch f {
	case FormBracket:
		return r == '[' || r == '【'
	case FormHash:
		return r == '#'
	case FormTilde:
		return r == '~'
	case FormSPrefix:
		return r == 's' || r == 'S'
	case FormEPrefix, FormX:
		return strings.ContainsRune("eExX", r)
	}
	return unicode.IsLetter(r)
}

// TestSpanSeeds: every seed reads on both sets, so the fuzz target's checks
// run on them.
func TestSpanSeeds(t *testing.T) {
	for _, set := range []Set{SetSonarrV4, SetSonarrV5} {
		for _, s := range spanSeeds {
			if got := Read(t.Context(), set, s); got.Outcome != OutcomeRead {
				t.Errorf("%v %q: outcome %v %v, want read", set, s, got.Outcome, got.Refusal)
			}
		}
	}
}
