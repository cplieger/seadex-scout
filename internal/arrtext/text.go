// Package arrtext prepares text an arr wrote (an error message, a rejection
// reason, a queue item's status message) to be stored and shown. The
// composition root builds the one Redactor over the secrets it holds and
// hands its Text to every table that stores such text, so the store keeps
// none of them; the server applies Text again on the way out, which changes
// nothing Text already did (TestTextIsIdempotent).
package arrtext

import (
	"slices"
	"strings"
	"unicode"

	"github.com/cplieger/go/core/textsafe"
)

const (
	// maxBytes caps Text's result; textsafe counts bytes, so the result is
	// also at most maxBytes runes.
	maxBytes = 300
	cutMark  = "…"
	// redactedMark is what textsafe writes in place of a secret.
	redactedMark = "[redacted]"
)

// Redactor replaces the configured outbound secrets in arr-written text. Its
// zero value replaces no secret and still cuts URLs and caps the text
// (TestZeroRedactorCutsURLs).
type Redactor struct {
	secrets []string
}

// New returns a Redactor over secrets; an empty secret is ignored.
func New(secrets ...string) *Redactor {
	return &Redactor{secrets: slices.Clone(secrets)}
}

// Text returns s as one line of at most 300 bytes: every http or https URL,
// which runs to the next white space or control rune, cut to its scheme and
// host, followed by "…" when it had more; every occurrence of a secret, r's or
// one of extra, replaced by "[redacted]"; every unsafe rune a space; and a
// longer result cut, ending in "…". A secret holding white space can take the
// white space that ended a URL, and the URL then runs on through the mark, so
// it is cut again. A result in which a mark and its neighbours spell a secret
// is "[redacted]" whole, or empty when "[redacted]" itself holds a secret; so
// no result holds a secret, and Text of a result is that result. TestText and
// FuzzText hold each rule.
func (r *Redactor) Text(s string, extra ...string) string {
	secrets := r.secrets
	if len(extra) > 0 {
		secrets = append(slices.Clip(secrets), extra...)
	}
	text, _ := textsafe.SanitizeSingleLineCapped(cutURLs(s), maxBytes, cutMark, secrets...)
	if recut := cutURLs(text); recut != text {
		text, _ = textsafe.SanitizeSingleLineCapped(recut, maxBytes, cutMark)
	}
	if holds(text, secrets) {
		if holds(redactedMark, secrets) {
			return ""
		}
		return redactedMark
	}
	return text
}

// Holds reports whether s contains a secret r replaces.
func (r *Redactor) Holds(s string) bool { return holds(s, r.secrets) }

func holds(s string, secrets []string) bool {
	for _, secret := range secrets {
		if secret != "" && strings.Contains(s, secret) {
			return true
		}
	}
	return false
}

// cutURLs drops everything after each URL's host, marking the cut. A link
// in an arr's message can carry a tracker passkey or an indexer key in its
// path or query that no configured secret names. A URL with nothing to cut,
// a cut one included, is kept as it is.
func cutURLs(s string) string {
	var b strings.Builder
	for {
		i, n := schemeIndex(s)
		if i < 0 {
			if b.Len() == 0 {
				return s
			}
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i+n])
		rest := s[i+n:]
		end := strings.IndexFunc(rest, endsURL)
		if end < 0 {
			end = len(rest)
		}
		u := rest[:end]
		h := host(u)
		b.WriteString(h)
		if h != u {
			b.WriteString(cutMark)
		}
		s = rest[end:]
	}
}

// schemeIndex returns where the first "http://" or "https://" in s starts,
// in any letter case, and its length, or -1.
func schemeIndex(s string) (start, length int) {
	for i := range len(s) {
		for _, scheme := range [...]string{"https://", "http://"} {
			if len(s)-i >= len(scheme) && strings.EqualFold(s[i:i+len(scheme)], scheme) {
				return i, len(scheme)
			}
		}
	}
	return -1, 0
}

func endsURL(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

// host returns the host and port of a URL's text after its scheme: the
// authority up to the path, query or fragment, less any userinfo.
func host(u string) string {
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndexByte(u, '@'); i >= 0 {
		u = u[i+1:]
	}
	return u
}
