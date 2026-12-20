// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// This file holds the .NET library behaviour the ports rely on, written from
// .NET's documented rules, under the en-US culture Sonarr's oracle runs with.

// errThrow is a .NET exception other than InvalidDateException: Sonarr's outer
// catch turns it into "unable to parse".
var errThrow = errors.New("exception")

// errInvalidDate is Sonarr's InvalidDateException.
var errInvalidDate = errors.New("invalid date")

// isWhiteSpace is char.IsWhiteSpace.
func isWhiteSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x85, 0xA0:
		return true
	}
	return r > 0xFF && unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

// isNullOrWhiteSpace is string.IsNullOrWhiteSpace.
func isNullOrWhiteSpace(s string) bool {
	return strings.TrimFunc(s, isWhiteSpace) == ""
}

// trimSpace is string.Trim() with no arguments.
func trimSpace(s string) string { return strings.TrimFunc(s, isWhiteSpace) }

// parseInt is int.Parse and int.TryParse with NumberStyles.Integer: optional
// leading and trailing white space (U+0009 to U+000D and U+0020), an optional
// sign, then ASCII digits, within int32. Like every .NET number parse, it
// accepts trailing U+0000 after the rest.
func parseInt(s string, bits int) (int, bool) {
	s = strings.Trim(strings.TrimRight(s, "\x00"), "\t\n\v\f\r ")
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" || strings.TrimLeft(s, "0123456789") != "" {
		return 0, false
	}
	if neg {
		s = "-" + s
	}
	v, err := strconv.ParseInt(s, 10, bits)
	if err != nil {
		return 0, false
	}
	return int(v), true
}

// tryParseInt32 is int.TryParse.
func tryParseInt32(s string) (int, bool) { return parseInt(s, 32) }

// convertToInt32 is Convert.ToInt32(string) on a non-null value: int.Parse,
// which throws on anything int.TryParse refuses.
func convertToInt32(s string) (int, error) {
	v, ok := parseInt(s, 32)
	if !ok {
		return 0, errThrow
	}
	return v, nil
}

// tryParseInt64 is long.TryParse.
func tryParseInt64(s string) bool {
	_, ok := parseInt(s, 64)
	return ok
}

// convertToNumerals is Sonarr's ConvertToNumerals over a FormKC-normalized
// value: every char.IsNumber char becomes char.GetNumericValue(c) as text. A
// decimal digit's value is its place in its run of ten (Unicode encodes each
// decimal digit set as a contiguous 0 to 9); any other number has a value this
// package does not hold, so the reading refuses the name.
func convertToNumerals(s string) (string, error) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case !unicode.IsNumber(r):
			b.WriteRune(r)
		case unicode.IsDigit(r):
			b.WriteByte("0123456789"[digitValue(r)])
		default:
			return "", errRune
		}
	}
	return b.String(), nil
}

// digitValue is a decimal digit rune's value. The guard leaves only BMP
// runes, and each BMP range of Go's Nd table holds whole runs of zero to nine
// (TestDigitRanges).
func digitValue(r rune) int {
	for _, rg := range unicode.Nd.R16 {
		if lo := rune(rg.Lo); lo <= r && r <= rune(rg.Hi) {
			return int(r-lo) % 10
		}
	}
	return 0
}

// normalizeKC is string.Normalize(NormalizationForm.FormKC).
func normalizeKC(s string) string { return norm.NFKC.String(s) }

// decimalValue is a parsed .NET decimal.
type decimalValue struct{ r *big.Rat }

// parseDecimalValue is decimal.TryParse with NumberStyles.Float and the
// invariant culture: optional white space around, an optional sign, digits
// with an optional '.' fraction (digits on at least one side), an optional
// exponent, then any trailing U+0000.
func parseDecimalValue(s string) (decimalValue, bool) {
	s = strings.Trim(strings.TrimRight(s, "\x00"), "\t\n\v\f\r ")
	body := s
	if body != "" && (body[0] == '+' || body[0] == '-') {
		body = body[1:]
	}
	mant, exp, hasExp := strings.Cut(strings.ToLower(body), "e")
	intPart, frac, _ := strings.Cut(mant, ".")
	if intPart+frac == "" || strings.TrimLeft(intPart+frac, "0123456789") != "" {
		return decimalValue{}, false
	}
	if hasExp {
		e := strings.TrimLeft(exp, "+-")
		if e == "" || strings.TrimLeft(e, "0123456789") != "" || len(e) > 4 {
			return decimalValue{}, false
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return decimalValue{}, false
	}
	// .NET's decimal holds magnitudes below 2^96.
	if new(big.Rat).Abs(r).Cmp(new(big.Rat).SetFloat64(math.Ldexp(1, 96))) >= 0 {
		return decimalValue{}, false
	}
	return decimalValue{r: r}, true
}

func (d decimalValue) cmp(o decimalValue) int { return d.r.Cmp(o.r) }

func (d decimalValue) integral() bool { return d.r.IsInt() }

func (d decimalValue) int() int { return int(d.r.Num().Int64()) }
