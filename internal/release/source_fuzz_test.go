package release

import (
	"strings"
	"testing"
)

// FuzzParseSource asserts ParseSource stays inside the family enum, reads
// nothing from a text holding none of the families' letter runs, and lets a
// trailing space-bounded token win, as Sonarr's last source match does.
func FuzzParseSource(f *testing.F) {
	f.Add("Show S04E01 2022 1080p Bluray REMUX AVC -ZR-.mkv")
	f.Add("[LostYears] Show - 02 (WEB 1080p x264) [94794818].mkv")
	f.Add("Show.1080p.BluRay.WEB-DL.mkv")
	f.Add("[Grp] Show - 01 (1080p) [BD3390B4].mkv")
	f.Add("Show HD-DVD (BD&DVD CM) [BDRip]")
	f.Add("[U3-Web] Show - Web Preview")
	f.Add("")
	f.Fuzz(func(t *testing.T, text string) {
		got := ParseSource(text)
		switch got {
		case "", SourceBluray, SourceWebDL, SourceWebRip, SourceTV, SourceDVD:
		default:
			t.Fatalf("ParseSource(%q) = %q outside the enum", text, got)
		}
		lower := strings.ToLower(text)
		if got != "" && !strings.Contains(lower, "web") && !strings.Contains(lower, "blu") &&
			!strings.Contains(lower, "hd") && !strings.Contains(lower, "bd") &&
			!strings.Contains(lower, "br") && !strings.Contains(lower, "dvd") {
			t.Errorf("ParseSource(%q) = %q from a text naming no family", text, got)
		}
		if last := ParseSource(text + " BluRay"); last != SourceBluray {
			t.Errorf("ParseSource(%q + \" BluRay\") = %q, want the trailing token's %q", text, last, SourceBluray)
		}
	})
}
