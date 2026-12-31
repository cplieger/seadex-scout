package logattr

import (
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cplieger/go/core/textsafe"
)

// FuzzURL holds URL's output to its rule for any input: "" for "",
// otherwise NotShown or an origin originRule accepts.
func FuzzURL(f *testing.F) {
	for _, s := range []string{
		"", "http://other:8989/base?q=1#f", "https://u:p@other/", "http://[fe80::1%25eth0]:8989", "http://[::ffff:192.0.2.1]:80",
		"http://%41bc.lan", "http://ex%C3%A4mple.lan", "ftp://other", "https://" + strings.Repeat("a", maxURLBytes-8),
		"https://" + strings.Repeat("a", maxURLBytes-7), "http://[2001:DB8::1]", "http://my_sonarr:8989",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := URL(s)
		if s == "" || got == NotShown {
			if (s == "") != (got == "") {
				t.Fatalf("URL(%q) = %q", s, got)
			}
			return
		}
		if !originRule(got) {
			t.Fatalf("URL(%q) = %q, want NotShown or an http(s) origin within %d bytes", s, got, maxURLBytes)
		}
	})
}

// originRule is the test's own reading of what URL may emit: http or https,
// a host of ASCII letters, digits, dots, hyphens and underscores, a bracketed
// zone-less IPv6 literal or a dotted IPv4 one, an optional decimal port, and
// nothing after it, within maxURLBytes.
func originRule(s string) bool {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok || (scheme != "http" && scheme != "https") || len(s) > maxURLBytes || strings.ContainsAny(rest, "/?#@%\\ ") {
		return false
	}
	host := rest
	if i := strings.LastIndexByte(rest, ':'); i >= 0 && !strings.HasSuffix(rest, "]") {
		host = rest[:i]
		if port := rest[i+1:]; port == "" || strings.Trim(port, "0123456789") != "" {
			return false
		}
	}
	if inner, ok := strings.CutPrefix(host, "["); ok {
		ip, err := netip.ParseAddr(strings.TrimSuffix(inner, "]"))
		return strings.HasSuffix(inner, "]") && err == nil && ip.Is6() && ip.Zone() == ""
	}
	return host != "" && strings.Trim(host, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_") == ""
}

// FuzzCapBoundsAndPreservesHonestValues fuzzes the volume primitive every
// untrusted SeaDex string is rendered through, on three invariants: the output
// never exceeds the budget plus the marker (CWE-400), it is always valid UTF-8
// (both cuts land on rune boundaries, so no byte offset re-mints a partial rune),
// and an in-budget input renders byte-identically while an over-budget one is
// marked, with the verdict read off the INPUT so an honest "..." tail cannot
// excuse a drop. The seeds carry the boundary shapes a table cannot enumerate: a
// cut landing mid-rune, an invalid byte at the edge, and a shrinking value.
func FuzzCapBoundsAndPreservesHonestValues(f *testing.F) {
	f.Add("")
	f.Add("[SubsPlease] Show - S01E01 (1080p)")
	f.Add("group\u0007name\u202e")
	f.Add(strings.Repeat("A", MaxBytes+1))
	f.Add(strings.Repeat("\xff", MaxBytes+1))
	f.Add(strings.Repeat("日", MaxBytes/3+1))            // multi-byte: the cut lands mid-rune
	f.Add(strings.Repeat("a", MaxBytes-1) + "日")        // rune straddles the budget edge
	f.Add(strings.Repeat("a", MaxBytes-1) + "\xff\xff") // invalid bytes at the budget edge
	f.Add(strings.Repeat("\u202e", MaxBytes/3+100))     // sanitizing SHRINKS below the budget
	f.Add("honest title...")                            // honest value whose own tail is the marker
	f.Add(strings.Repeat("c", MaxBytes+50) + "...")     // truncated AND marker-tailed content
	f.Fuzz(func(t *testing.T, raw string) {
		got := Cap(raw)
		if len(got) > MaxBytes+len(TruncMarker) {
			t.Fatalf("Cap(%d bytes) = %d bytes, want at most %d", len(raw), len(got), MaxBytes+len(TruncMarker))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("Cap(%d bytes) is not valid UTF-8", len(raw))
		}
		// The marker is content, not metadata: an honest value ending in "..." is
		// indistinguishable from a cut one in the OUTPUT, so the expectation is
		// derived from the INPUT. Cap truncates on exactly two conditions: the raw
		// value exceeds the budget, or its sanitized form does (each invalid byte
		// grows to a three-byte U+FFFD).
		want := textsafe.Sanitize(raw)
		truncated := len(raw) > MaxBytes || len(want) > MaxBytes
		if !truncated {
			if got != want {
				t.Errorf("Cap(%d bytes) changed an in-budget value: got %q, want %q", len(raw), got, want)
			}
		} else {
			if !strings.HasSuffix(got, TruncMarker) {
				t.Fatalf("Cap(%d bytes) truncated without the %q marker: got %q", len(raw), TruncMarker, got)
			}
			// Cap only ever cuts a suffix (Sanitize is a per-rune map and both
			// caps land on rune boundaries), so the result minus one marker is
			// always a prefix of the sanitized input - an interior byte dropped
			// silently fails this too.
			if !strings.HasPrefix(want, strings.TrimSuffix(got, TruncMarker)) {
				t.Fatalf("Cap(%d bytes) = %q, want a prefix of the sanitized input (%d bytes)",
					len(raw), got, len(want))
			}
		}
	})
}
