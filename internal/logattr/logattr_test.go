package logattr

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/keyenc"
)

// TestMaxBytesMirrorsKeyencBudget is what keeps a change to keyenc from silently
// diverging the two budgets: the relationship is a comment, not a compile-time
// tie. keyenc imports stdlib only, so the test-only import keeps logattr a
// dependency-free production leaf.
func TestMaxBytesMirrorsKeyencBudget(t *testing.T) {
	if MaxBytes != keyenc.MaxComponentBytes {
		t.Errorf("MaxBytes = %d, want keyenc.MaxComponentBytes (%d)", MaxBytes, keyenc.MaxComponentBytes)
	}
}

// TestCapPassesHonestValuesUnchanged pins the byte-identical guarantee an
// honest attribute relies on: only the rune policy applies, no marker, no cut.
func TestCapPassesHonestValuesUnchanged(t *testing.T) {
	const honest = "SubsPlease · Frieren S01 (1080p)"
	if got := Cap(honest); got != honest {
		t.Errorf("Cap(%q) = %q, want it unchanged", honest, got)
	}
	if got := Cap("group\u0007name\u202e"); got != "group name " {
		t.Errorf("Cap unsafe runes = %q, want them replaced with spaces", got)
	}
}

// TestCapBoundsOversizedValues pins the volume bound plus the truncation
// signal, including the post-sanitize re-cap: every invalid UTF-8 byte grows
// into the three-byte U+FFFD, so a pre-sanitize cap alone would emit ~3x the
// budget and re-mint partial runes.
func TestCapBoundsOversizedValues(t *testing.T) {
	for name, raw := range map[string]string{
		"ascii":   strings.Repeat("A", 4*MaxBytes),
		"invalid": strings.Repeat("\xff", 4*MaxBytes),
	} {
		t.Run(name, func(t *testing.T) {
			got := Cap(raw)
			if len(got) > MaxBytes+len(TruncMarker) {
				t.Errorf("Cap(%d bytes) = %d bytes, want <= %d", len(raw), len(got), MaxBytes+len(TruncMarker))
			}
			if !strings.HasSuffix(got, TruncMarker) {
				t.Errorf("Cap(%d bytes) carries no %q marker", len(raw), TruncMarker)
			}
			if !utf8.ValidString(got) {
				t.Errorf("Cap(%d bytes) is not valid UTF-8", len(raw))
			}
		})
	}
}

// TestCapOrderDivergesOnlyForShrinkingHostileValues pins both sides of the ONE
// observable difference between cap-before-sanitize and sanitize-then-cap.
// Sanitizing can SHRINK (strings.Map maps each unsafe rune to a single-byte
// space), so a raw value over the budget can sanitize to well under it:
// sanitize-then-cap emits it whole and UNMARKED, cap-first cut and MARKED. Both
// are deliberate - the pre-sanitize cap makes the budget bound the WORK
// (CWE-400), and the marker is honest because bytes were dropped. An HONEST value
// must be byte-identical under either order, the half a regression breaks silently.
func TestCapOrderDivergesOnlyForShrinkingHostileValues(t *testing.T) {
	sanitizeThenCap := func(raw string) string {
		clean := textsafe.Sanitize(raw)
		if len(clean) <= MaxBytes {
			return clean
		}
		return textsafe.CapBytes(clean, MaxBytes) + TruncMarker
	}

	t.Run("honest values are identical under either order", func(t *testing.T) {
		for _, raw := range []string{
			"",
			"[SubsPlease] Show - S01E01 (1080p) [ABCD1234].mkv",
			strings.Repeat("a", MaxBytes-1),
			strings.Repeat("a", MaxBytes),
			strings.Repeat("a", MaxBytes+1),
			strings.Repeat("日", MaxBytes), // multi-byte but SAFE: no shrink
		} {
			if got, want := Cap(raw), sanitizeThenCap(raw); got != want {
				t.Errorf("Cap(len %d) = %d bytes, want the sanitize-then-cap form's %d bytes (honest values must not diverge)",
					len(raw), len(got), len(want))
			}
		}
	})

	t.Run("an oversized shrinking value is cut and marked", func(t *testing.T) {
		// Bidi controls: 3 raw bytes each, one byte sanitized. Over the raw
		// budget, well under it once sanitized.
		raw := strings.Repeat("\u202e", MaxBytes/3+100)
		if len(raw) <= MaxBytes {
			t.Fatalf("fixture is %d bytes, want it over the %d-byte budget", len(raw), MaxBytes)
		}
		if n := len(textsafe.Sanitize(raw)); n > MaxBytes {
			t.Fatalf("sanitized fixture is %d bytes, want it UNDER the budget so the two orders diverge", n)
		}
		if other := sanitizeThenCap(raw); strings.HasSuffix(other, TruncMarker) {
			t.Fatal("sanitize-then-cap marked the fixture; the divergence this test pins would not exist")
		}
		got := Cap(raw)
		if !strings.HasSuffix(got, TruncMarker) {
			t.Errorf("Cap(oversized shrinking value) = %d bytes unmarked, want the truncation marker (raw bytes were dropped)", len(got))
		}
		if len(got) > MaxBytes+len(TruncMarker) {
			t.Errorf("Cap() = %d bytes, want at most %d", len(got), MaxBytes+len(TruncMarker))
		}
		if !utf8.ValidString(got) {
			t.Error("Cap() returned invalid UTF-8")
		}
	})
}
