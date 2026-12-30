package config

import (
	"net"
	"net/url"
	"strings"

	"golang.org/x/net/idna"
)

// properAddress is an arr's address in the spelling the arr client reads, for what
// Go's own client sends to the same place: letters outside ASCII in the host, zeros or
// nothing after its colon, a path that needs escaping. A dot that ends the host and
// doubled slashes mean something, so they stay, and so does what cannot be read.
func properAddress(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || strings.ContainsAny(raw, "?#") ||
		strings.Contains(strings.ToLower(raw), "%2f") { // which EscapedPath can turn into a slash
		return raw
	}
	host := u.Hostname()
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
	return u.Scheme + "://" + host + strings.ReplaceAll(u.EscapedPath(), "@", "%40")
}
