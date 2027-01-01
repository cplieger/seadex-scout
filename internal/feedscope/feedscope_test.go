package feedscope_test

import (
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/feedscope"
)

func TestNames(t *testing.T) {
	if got := feedscope.Names(); !slices.Equal(got, []string{"nyaa", "ab"}) {
		t.Errorf("Names() = %v, want [nyaa ab]", got)
	}
	got := feedscope.Names()
	got[0] = "x"
	if feedscope.Names()[0] != "nyaa" {
		t.Error("a caller's edit reached the next Names()")
	}
}

func TestFromPath(t *testing.T) {
	tests := []struct{ path, want string }{
		{"/", ""},         // no tracker segment -> 404
		{"/api", ""},      // bare API path, no tracker -> 404
		{"", ""},          // empty
		{"/nyaa", "nyaa"}, // per-tracker base path
		{"/nyaa/api", "nyaa"},
		{"/NYAA", "nyaa"}, // case-insensitive
		{"/ab", "ab"},
		{"/ab/api", "ab"},
		{"/about", ""}, // not the "ab" segment
	}
	for _, tc := range tests {
		if got := feedscope.FromPath(tc.path); got != tc.want {
			t.Errorf("FromPath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

// TestFromHost pins the Host-fallback routing table, read through
// httpserver.CanonicalHost, so a bare tracker host carrying a port routes and
// a malformed authority routes nowhere.
func TestFromHost(t *testing.T) {
	tests := []struct{ host, want string }{
		{"nyaa.example.org", "nyaa"},
		{"nyaa.example.org:443", "nyaa"}, // port ignored
		{"AB.example.com", "ab"},         // case-insensitive
		{"ab.example.com", "ab"},
		{"seadex.example.org", ""}, // non-tracker subdomain -> 404
		{"seadex-scout:29302", ""}, // internal docker name + port
		{"seadex-scout", ""},       // internal docker name
		{"", ""},
		{"ab:29302", "ab"},
		{"nyaa:29302", "nyaa"},
		{"nyaa.example.com.", "nyaa"}, // one trailing FQDN dot is legal
		{"ab..example", ""},
		{"ab.example.com:", ""},
		{"ab.example.com:notaport", ""},
		{"nyaa.example.com..", ""},
		{"[ab.example.com]", ""}, // bracketed non-IPv6
	}
	for _, tc := range tests {
		if got := feedscope.FromHost(tc.host); got != tc.want {
			t.Errorf("FromHost(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestFor(t *testing.T) {
	tests := []struct{ host, path, want string }{
		{"seadex-scout:29302", "/nyaa/api", "nyaa"}, // path (internal direct use)
		{"seadex-scout:29302", "/ab", "ab"},         // path
		{"seadex-scout:29302", "/api", ""},          // neither names a tracker -> 404
		{"nyaa.example.org", "/api", "nyaa"},        // host fallback (proxy subdomain)
		{"ab.example.org", "/api", "ab"},            // host fallback
		{"seadex.example.org", "/nyaa/api", "nyaa"}, // path over aggregate host
		{"nyaa.example.org", "/ab/api", "ab"},       // explicit path wins over host
	}
	for _, tc := range tests {
		if got := feedscope.For(tc.host, tc.path); got != tc.want {
			t.Errorf("For(%q,%q) = %q, want %q", tc.host, tc.path, got, tc.want)
		}
	}
}
