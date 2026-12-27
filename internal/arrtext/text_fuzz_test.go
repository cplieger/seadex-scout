package arrtext

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzText checks Text's promises over arbitrary arr text and a configured
// secret: no http or https URL keeps a path, query or fragment, no
// occurrence of the secret survives (not even one a mark helps spell), the
// result is one line of at most 300 bytes, and Text of the result is the
// result.
func FuzzText(f *testing.F) {
	f.Add("Unable to connect to indexer: https://tracker.example/rss/"+sentinel+"/feed", sentinel)
	f.Add("GET http://user:"+sentinel+"@sonarr:8989/api/v3 failed", sentinel)
	f.Add("HTTPS://H/p?q#f\nhttp://x", "q")
	f.Add("https://proxy.example/fetch?u=https://tracker.example/rss/x", "x")
	f.Add("key "+sentinel+" and "+sentinel[:5], sentinel)
	f.Add(strings.Repeat("a", 296)+"01234"+strings.Repeat("b", 10), "0123456789")
	f.Add(strings.Repeat("é", 200)+"https://h/"+sentinel, sentinel)
	f.Add("https://a\u202e/b https://c\x00/d", "b")
	f.Add("bad\xff\xfe https://h/\xff", "\xff")
	f.Add("", "")
	f.Add("failed https://h next/path now", "h next")
	f.Add("key redacted refused", "redacted")
	f.Fuzz(func(t *testing.T, s, secret string) {
		r := New(secret)
		got := r.Text(s)
		if again := r.Text(got); again != got {
			t.Fatalf("Text(%q) = %q, but Text of that = %q", s, got, again)
		}
		if secret != "" && strings.Contains(got, secret) {
			t.Fatalf("Text(%q) = %q holds the secret %q", s, got, secret)
		}
		if strings.ContainsAny(got, "\r\n") || !utf8.ValidString(got) {
			t.Fatalf("Text(%q) = %q, not one valid line", s, got)
		}
		if n := len(got); n > 300 {
			t.Fatalf("Text(%q) has %d bytes, more than 300", s, n)
		}
		if url, ok := urlWithPath(got); ok {
			t.Fatalf("Text(%q) = %q keeps the URL %q", s, got, url)
		}
	})
}

// urlWithPath finds an http or https URL in got whose text after the scheme,
// up to white space, holds a '/', '?' or '#'.
func urlWithPath(got string) (string, bool) {
	folded := []byte(got)
	for i, c := range folded {
		if 'A' <= c && c <= 'Z' {
			folded[i] = c + 'a' - 'A'
		}
	}
	lower := string(folded)
	for i := range len(lower) {
		for _, scheme := range []string{"http://", "https://"} {
			if !strings.HasPrefix(lower[i:], scheme) {
				continue
			}
			rest := got[i+len(scheme):]
			if end := strings.IndexFunc(rest, unicode.IsSpace); end >= 0 {
				rest = rest[:end]
			}
			if strings.ContainsAny(rest, "/?#") {
				return got[i:], true
			}
		}
	}
	return "", false
}
