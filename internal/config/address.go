package config

import (
	"net"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/idna"
)

// properAddress is an arr's address in the one spelling the arr client reads, for a
// spelling that can mean only one place: a dot that ends the host, letters outside
// ASCII, zeros before a port, a path that needs escaping or cleaning. What it cannot
// read, or what the client refuses for its meaning, comes back as written.
func properAddress(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(raw, "?#") {
		return raw
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if strings.ContainsFunc(host, func(r rune) bool { return r > 0x7f }) {
		if host, err = idna.Lookup.ToASCII(host); err != nil {
			return raw
		}
	}
	if port := strings.TrimLeft(u.Port(), "0"); port != "" {
		host = net.JoinHostPort(host, port)
	} else if u.Port() != "" { // only zeros
		return raw
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	at := strings.ReplaceAll(u.EscapedPath(), "@", "%40")
	if at != "" {
		at = strings.TrimSuffix(path.Clean(at), "/")
	}
	return u.Scheme + "://" + host + at
}
