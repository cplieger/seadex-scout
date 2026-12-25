// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import "testing"

// TestParseTrailingNUL pins .NET's number parse rule that trailing U+0000
// after the number and its trailing white space are accepted, and nowhere
// else (Number.Parsing's TrailingZeros).
func TestParseTrailingNUL(t *testing.T) {
	for in, want := range map[string]bool{
		"123\x00": true, "123 \x00\x00": true, " 123\x00": true,
		"123\x00 ": false, "\x00123": false, "12\x003": false, "\x00": false,
	} {
		if n, ok := tryParseInt32(in); ok != want || (ok && n != 123) {
			t.Errorf("int.TryParse(%q) = %d, %v; want %v", in, n, ok, want)
		}
	}
	if d, ok := parseDecimalValue("07.5\x00"); !ok || d.integral() {
		t.Errorf(`decimal.TryParse("07.5\x00") = %v, %v; want 7.5`, d.r, ok)
	}
}
