// Package logattr renders untrusted strings as bounded, sanitized slog
// attribute values: Text and URL for a line, one line each, and Cap, which
// keeps CR/LF, for a value a later step bounds again. Text, Texts and Cap cap
// before they sanitize, so the budget bounds the work and not just the output.
package logattr

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/cplieger/go/core/textsafe"
)

// MaxBytes is Cap's volume budget. It mirrors keyenc.MaxComponentBytes, the
// bound the dedupe-key path already applies to the same SeaDex data, so one
// hostile entry cannot amplify memory in the 256 MiB container.
const MaxBytes = 8 << 10

// TruncMarker is the suffix a truncated value carries, so a reader can tell a cut
// value from an honest one.
const TruncMarker = "..."

// Cap renders one untrusted value under MaxBytes: an honest value passes
// byte-identical, an oversized one is cut on a rune boundary and marked, the
// marker past the budget.
func Cap(s string) string {
	b := textsafe.NewBudget(MaxBytes, "")
	b.Write(s)
	text, cut := b.Result()
	if cut {
		return text + TruncMarker
	}
	return text
}

// linkDestEscaper backs EscapeLinkDestination; built once, safe for concurrent use.
var linkDestEscaper = strings.NewReplacer(
	" ", "%20", "\t", "%09", "\\", "%5C", "`", "%60", `"`, "%22", "'", "%27",
	"\v", "%0B", "\f", "%0C", "(", "%28", ")", "%29", "<", "%3C", ">", "%3E",
	"|", "%7C", "\n", "%0A", "\r", "%0D",
)

// EscapeLinkDestination percent-encodes the ASCII characters an untrusted value
// must not carry into a Markdown link destination: the CommonMark inline
// metacharacters still active inside a destination, both quotes (attribute-context
// defense for a downstream MD-to-HTML conversion), the pipe (table-cell break),
// and every ASCII whitespace form.
func EscapeLinkDestination(s string) string { return linkDestEscaper.Replace(s) }

// MaxTextBytes bounds upstream or user text in a line attribute, and
// MaxURLBytes a URL's rendering.
const (
	MaxTextBytes = 512
	MaxURLBytes  = 256
)

// Text renders upstream or user text (a title, a group name, a key name)
// for a line attribute: single-line and at most MaxTextBytes.
func Text(s string) string {
	text, _ := textsafe.SanitizeSingleLineCapped(s, MaxTextBytes, TruncMarker)
	return text
}

// Texts renders several such values as one attribute joined by ", ", under
// Text's bound for the whole.
func Texts(xs []string) string {
	b := textsafe.NewSingleLineBudget(MaxTextBytes, TruncMarker)
	for i, x := range xs {
		if i > 0 && !b.Write(", ") || !b.Write(x) {
			break
		}
	}
	text, _ := b.Result()
	return text
}

// NotShown is URL's rendering of a URL it does not show.
const NotShown = "(not shown)"

// plainHost is the charset of a host name URL shows (an IP literal is
// checked as an address): ASCII letters, digits, dots and hyphens, and the
// underscore Docker allows in a service name.
const plainHost = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-_"

// URL renders a URL for a line attribute as scheme://host[:port], only when
// the scheme is http or https, the host is a plain DNS name or an IP address
// without a zone (in canonical form), and the whole fits MaxURLBytes. Any
// other non-empty value renders as NotShown, so no path, query, fragment or
// user information reaches a line, in any encoding; "" stays "".
func URL(s string) string {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return NotShown
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return NotShown
		}
		host = ip.String()
		if ip.Is6() {
			host = "[" + host + "]"
		}
	} else if host == "" || strings.Trim(host, plainHost) != "" {
		return NotShown
	}
	shown := u.Scheme + "://" + host
	if port := u.Port(); port != "" {
		shown += ":" + port
	}
	if len(shown) > MaxURLBytes {
		return NotShown
	}
	return shown
}
