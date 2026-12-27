package logattr

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestText(t *testing.T) {
	t.Run("honest", func(t *testing.T) {
		if got := Text("Frieren: Beyond Journey's End"); got != "Frieren: Beyond Journey's End" {
			t.Errorf("Text = %q, want it unchanged", got)
		}
	})
	t.Run("newline and bidi", func(t *testing.T) {
		if got := Text("Frieren\nlevel=ERROR\u202egnp."); got != "Frieren level=ERROR gnp." {
			t.Errorf("Text = %q, want CR, LF and the bidi override as spaces", got)
		}
	})
	t.Run("over cap", func(t *testing.T) {
		got := Text(strings.Repeat("é", MaxTextBytes))
		if len(got) > MaxTextBytes || !strings.HasSuffix(got, TruncMarker) || !utf8.ValidString(got) {
			t.Errorf("Text over the cap = %d bytes, marked %v, valid %v; want at most %d, marked, valid",
				len(got), strings.HasSuffix(got, TruncMarker), utf8.ValidString(got), MaxTextBytes)
		}
	})
}

func TestTexts(t *testing.T) {
	t.Run("joined", func(t *testing.T) {
		if got := Texts([]string{"SubsPlease", "Erai\r\nraws"}); got != "SubsPlease, Erai  raws" {
			t.Errorf("Texts = %q, want the values joined by \", \", single-line", got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		if got := Texts(nil); got != "" {
			t.Errorf("Texts(nil) = %q, want empty", got)
		}
	})
	t.Run("over cap", func(t *testing.T) {
		got := Texts([]string{strings.Repeat("a", MaxTextBytes), "b"})
		if len(got) > MaxTextBytes || !strings.HasSuffix(got, TruncMarker) {
			t.Errorf("Texts over the cap = %d bytes, marked %v; want at most %d, marked", len(got), strings.HasSuffix(got, TruncMarker), MaxTextBytes)
		}
	})
}

func TestURL(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	for _, c := range []struct{ name, in, want string }{
		{"a plain address", "http://other:8989/base", "http://other:8989"},
		{"a Docker service name", "http://my_sonarr:8989/", "http://my_sonarr:8989"},
		{"no port, a query and a fragment", "https://seadex.example.com/a/b?c=d#e", "https://seadex.example.com"},
		{"a secret percent-encoded in the path", "http://other:8989/%30%31" + secret[2:] + "/sonarr", "http://other:8989"},
		{"a secret after a space in the path", "http://other:8989/a b/%30%31" + secret[2:], "http://other:8989"},
		{"user information", "https://user:" + secret + "@other:8989/", "https://other:8989"},
		{"an escaped host", "http://%C3%A9" + secret + ".lan", NotShown},
		{"a host that is not a plain name", "http://%C3%A9xample.lan:8989", NotShown},
		{"an IPv6 zone holding a secret", "http://[fe80::1%25" + secret + "]:8989", NotShown},
		{"an IPv6 zone", "http://[fe80::1%25eth0]:8989", NotShown},
		{"an IPv6 address", "http://[2001:DB8::1]:8989", "http://[2001:db8::1]:8989"},
		{"an IPv4 address", "https://192.168.1.10", "https://192.168.1.10"},
		{"another scheme", "ftp://other/", NotShown},
		{"a rendering at the bound", "https://" + strings.Repeat("a", MaxURLBytes-8) + "/x", "https://" + strings.Repeat("a", MaxURLBytes-8)},
		{"a rendering one byte over the bound", "https://" + strings.Repeat("a", MaxURLBytes-7), NotShown},
		{"a line break", "https://nyaa.si/view/1\n", NotShown},
		{"no URL", "%zz", NotShown},
		{"empty", "", ""},
	} {
		if got := URL(c.in); got != c.want {
			t.Errorf("%s: URL(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}
