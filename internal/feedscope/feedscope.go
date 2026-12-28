// Package feedscope owns the Torznab feed's tracker names and how a request
// names one: by its first path segment, else by its Host's first DNS label.
// The one port sends such a request to the Torznab tree, so no UI route, UI
// host name or public URL may use these names.
package feedscope

import (
	"slices"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
)

// The tracker scopes, which are also the feed's path segments.
const (
	Nyaa = "nyaa"
	AB   = "ab"
)

var names = []string{Nyaa, AB}

// Names is every tracker scope, in the feed's order. The caller owns the
// returned slice.
func Names() []string { return slices.Clone(names) }

// Valid reports whether s is a tracker scope.
func Valid(s string) bool { return slices.Contains(names, s) }

// For is the scope a request addresses: its path's, else its Host's, or ""
// when neither names a tracker.
func For(host, path string) string {
	if s := FromPath(path); s != "" {
		return s
	}
	return FromHost(host)
}

// FromPath is the scope path's first segment names, case-insensitively, or
// "".
func FromPath(path string) string {
	p := strings.TrimLeft(path, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		p = p[:i]
	}
	return fromToken(strings.ToLower(p))
}

// FromHost is the scope host's first DNS label names, read through
// [httpserver.CanonicalHost] so a port is ignored and a malformed authority
// names nothing, or "".
func FromHost(host string) string {
	canonical := httpserver.CanonicalHost(host)
	if canonical == "" {
		return ""
	}
	label, _, _ := strings.Cut(canonical, ".")
	return fromToken(label)
}

func fromToken(s string) string {
	if i := slices.Index(names, s); i >= 0 {
		return names[i] // the own text, so no log line repeats what a request sent
	}
	return ""
}
