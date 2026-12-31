package copyquery

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestPositionKeepsThePlace(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		rows, q := rowsGen().Draw(t, "rows"), queryGen().Draw(t, "q")
		if len(rows) == 0 {
			return
		}
		r := rows[rapid.IntRange(0, len(rows)-1).Draw(t, "at")]
		if rapid.Bool().Draw(t, "long") {
			r.Title = strings.Repeat("Ｆrieren ", rapid.IntRange(80, 400).Draw(t, "repeat"))
		}
		b := Position(&r)
		if len(b) > 1024 {
			t.Fatalf("Position is %d bytes, want at most 1,024", len(b))
		}
		got, err := ParsePosition(b)
		if err != nil {
			t.Fatalf("ParsePosition(Position(r)) = %v", err)
		}
		if c := compare(&q)(&got, &r); c != 0 {
			t.Fatalf("the parsed position compares %d against its row, want 0", c)
		}
		for _, backward := range []bool{false, true} {
			want, wantOff, _ := Page(rows, &q, &r, backward, 5)
			page, off, _ := Page(rows, &q, &got, backward, 5)
			if off != wantOff || !equalKeys(keys(page), keys(want)) {
				t.Fatalf("backward=%v from the parsed position = %v at %d, want %v at %d", backward, keys(page), off, keys(want), wantOff)
			}
		}
	})
}

func equalKeys(a, b []key) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParsePositionRefusesTruncation(t *testing.T) {
	r := Row{Arr: "sonarr", Title: "Frieren", Shape: ShapeJudged, Verdict: "have_alt", Action: "better_release", ALID: 154587, StateSeq: 9}
	b := Position(&r)
	if len(b) == 0 {
		t.Fatal("Position is empty")
	}
	for n := range b {
		if _, err := ParsePosition(b[:n]); err == nil {
			t.Errorf("ParsePosition of the first %d of %d bytes = nil error, want an error", n, len(b))
		}
	}
	if _, err := ParsePosition(append(b, 0)); err == nil {
		t.Error("ParsePosition with a trailing byte = nil error, want an error")
	}
}
