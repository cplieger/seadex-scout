package payload

import (
	"testing"
	"unicode/utf8"
)

// FuzzReadTitle: whatever a tracker sends, a reading is either empty or names
// a token inside the title, on rune boundaries, with its ranges ascending.
func FuzzReadTitle(f *testing.F) {
	for _, s := range []string{
		"[Grp] Show - 01-12 [1080p]", "Show S01 1080p 05", "【Grp】 Show S01E05", "Show.S01.E02",
		"[Grp] Show S01 - E02 [1080p]", "進撃の巨人 - 07 [1080p]", "Show Season 1 Extras", "Show 07.5", "",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, title string) {
		got := ReadTitle(title)
		if got.Kind == TitleUnparsed {
			if got != (Title{}) {
				t.Fatalf("ReadTitle(%q) = %+v, want the zero Title for an unparsed title", title, got)
			}
			return
		}
		if got.Start < 0 || got.Start >= got.End || got.End > len(title) {
			t.Fatalf("ReadTitle(%q) span [%d, %d) is outside the title", title, got.Start, got.End)
		}
		if utf8.ValidString(title) && !utf8.ValidString(title[got.Start:got.End]) {
			t.Fatalf("ReadTitle(%q) span [%d, %d) splits a rune", title, got.Start, got.End)
		}
		if got.Season > got.LastSeason || got.First > got.Last {
			t.Fatalf("ReadTitle(%q) = %+v, want ascending ranges", title, got)
		}
	})
}
