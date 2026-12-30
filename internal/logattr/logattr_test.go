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

// TestJoinerBoundsAggregateAndMarksTruncation pins the multi-source contract:
// separators are charged against the same budget, a piece that no longer fits
// stops the joiner, and the aggregate carries one truncation marker.
func TestJoinerBoundsAggregateAndMarksTruncation(t *testing.T) {
	j := NewJoiner()
	piece := strings.Repeat("B", MaxBytes/2)
	if !j.Write(piece) {
		t.Fatal("first piece did not fit the budget")
	}
	for range 8 {
		if !j.WriteSep(",") || !j.Write(piece) {
			break
		}
	}
	got := j.String()
	if len(got) > MaxBytes+len(TruncMarker) {
		t.Errorf("joined attribute = %d bytes, want <= %d", len(got), MaxBytes+len(TruncMarker))
	}
	if !strings.HasSuffix(got, TruncMarker) {
		t.Errorf("joined attribute carries no %q marker despite dropped pieces", TruncMarker)
	}

	// An exhausted joiner keeps refusing, so a caller's loop terminates.
	if j.Write("more") {
		t.Error("exhausted joiner accepted another piece")
	}
}

// TestJoinerHonestAggregateMatchesJoinThenCap pins the equivalence the
// streaming design rests on: for values within the budget, writing each piece
// and the raw ASCII separators yields the same bytes as joining first.
func TestJoinerHonestAggregateMatchesJoinThenCap(t *testing.T) {
	parts := []string{"pmr", "SubsPlease", "LostYears"}
	j := NewJoiner()
	for i, p := range parts {
		if i > 0 {
			j.WriteSep(",")
		}
		j.Write(p)
	}
	if got, want := j.String(), Cap(strings.Join(parts, ",")); got != want {
		t.Errorf("streamed aggregate = %q, want the joined-then-capped form %q", got, want)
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

// TestJoinerPairIsAllOrNothing pins WritePair's atomicity, the property a pair
// charged piece by piece cannot hold. Three writes admit a budget running out
// after the left, after the separator or after nothing at all, each leaving an
// element that is not a pair, and the "..." marker cannot distinguish "there was
// more" from "this element is malformed".
func TestJoinerPairIsAllOrNothing(t *testing.T) {
	const (
		key   = "Nyaa"
		sep   = "="
		value = "https://nyaa.si/view/1"
	)
	for _, tc := range []struct {
		name string
		room int // budget left when the pair is charged
	}{
		{"room for part of the key", len(key) - 1},
		{"room for the key but not the separator", len(key)},
		{"room for the key and the separator but not the value", len(key) + len(sep)},
		{"room for all but the last byte of the value", len(key) + len(sep) + len(value) - 1},
		{"no room at all", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := NewJoiner()
			head := strings.Repeat("h", MaxBytes-tc.room)
			if !j.Write(head) {
				t.Fatalf("filling the budget to %d bytes of room reported a cut", tc.room)
			}
			if j.WritePair(key, sep, value) {
				t.Errorf("WritePair reported success with %d bytes of room, want refusal", tc.room)
			}
			got := j.String()
			if rest := strings.TrimPrefix(got, head); strings.ContainsAny(rest, key+sep) {
				t.Errorf("aggregate tail = %q, want the refused pair absent entirely", rest)
			}
			if !strings.HasSuffix(got, TruncMarker) {
				t.Errorf("aggregate carries no %q marker despite a refused pair", TruncMarker)
			}
			if len(got) > MaxBytes {
				t.Errorf("aggregate = %d bytes, want <= %d", len(got), MaxBytes)
			}
		})
	}
}

// TestJoinerPairLandsWholeWhenItFits is the other half of the contract: a pair
// the budget can hold arrives byte-identical to its three separate writes, so
// atomicity costs an honest value nothing.
func TestJoinerPairLandsWholeWhenItFits(t *testing.T) {
	pair := NewJoiner()
	if !pair.WritePair("Nyaa", "=", "https://nyaa.si/view/1") {
		t.Fatal("WritePair refused a pair well inside the budget")
	}
	pieces := NewJoiner()
	pieces.Write("Nyaa")
	pieces.WriteSep("=")
	pieces.Write("https://nyaa.si/view/1")
	if got, want := pair.String(), pieces.String(); got != want {
		t.Errorf("WritePair = %q, want %q (identical to the piecewise writes)", got, want)
	}
}

// TestJoinerPairLandsAtExactlyTheRemainingBudget pins the inclusive edge of
// that fit: a pair whose sanitized triple is exactly the budget's remainder
// lands whole and unmarked. The refusal table cannot state this - every row
// there is a refusal - so a budget read one byte tight would drop the last
// honest pair of an aggregate and mark the whole attribute truncated, which
// reads to an operator as a hostile entry rather than a full one.
func TestJoinerPairLandsAtExactlyTheRemainingBudget(t *testing.T) {
	const (
		key   = "Nyaa"
		sep   = "="
		value = "https://nyaa.si/view/1"
	)
	room := len(key) + len(sep) + len(value)
	j := NewJoiner()
	head := strings.Repeat("h", MaxBytes-room)
	if !j.Write(head) {
		t.Fatalf("filling the budget to %d bytes of room reported a cut", room)
	}

	if !j.WritePair(key, sep, value) {
		t.Errorf("WritePair(%q, %q, %q) refused a pair that exactly fills the remaining %d bytes", key, sep, value, room)
	}
	got := j.String()
	if want := head + key + sep + value; got != want {
		t.Errorf("aggregate = %d bytes ending %q, want the pair written whole (%d bytes)", len(got), got[min(len(got), len(head)):], len(want))
	}
	if strings.HasSuffix(got, TruncMarker) {
		t.Errorf("aggregate carries the %q marker although nothing was cut or refused", TruncMarker)
	}
}

// TestJoinerPairRefusesAValueThatGrowsPastTheBudget pins that the fit is
// measured on the SANITIZED pieces: every invalid UTF-8 byte becomes the
// three-byte U+FFFD, so a value that fits raw can triple past the budget. A
// raw-byte fit test would admit the pair and then cut it, which is the half-link
// atomicity exists to prevent.
func TestJoinerPairRefusesAValueThatGrowsPastTheBudget(t *testing.T) {
	j := NewJoiner()
	const key = "Nyaa"
	// Raw, the pair fits with a byte to spare; sanitized, the value triples.
	room := len(key) + len("=") + 8
	if !j.Write(strings.Repeat("h", MaxBytes-room)) {
		t.Fatalf("filling the budget to %d bytes of room reported a cut", room)
	}
	if j.WritePair(key, "=", strings.Repeat("\xff", 4)) {
		t.Error("WritePair accepted a value whose sanitized form exceeds the budget")
	}
	if got := j.String(); strings.Contains(got, key) {
		t.Error("the refused pair's key was emitted")
	}
}
