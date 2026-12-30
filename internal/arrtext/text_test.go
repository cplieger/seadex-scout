package arrtext

import (
	"strings"
	"testing"
)

const sentinel = "PASSKEY-SENTINEL-7f3a"

// TestTextRecutKeepsTheCap: a replacement that lets a URL run on, in a text
// already at the cap, is cut again, and the second cut's mark is longer than
// the path it replaces, yet the result stays within 300 bytes with no path.
func TestTextRecutKeepsTheCap(t *testing.T) {
	r := New("h x")
	in := strings.Repeat("a", 281) + "https://h x/"
	got := r.Text(in)
	if len(got) > 300 || strings.Contains(got, "]/") || r.Text(got) != got {
		t.Errorf("Text(%q) = %q (%d bytes), want at most 300 bytes, no path after the host, and a fixed point", in, got, len(got))
	}
}

func TestText(t *testing.T) {
	cases := []struct {
		name    string
		secrets []string
		in      string
		want    string
	}{
		{
			name: "plain text is unchanged",
			in:   "Indexer returned no results",
			want: "Indexer returned no results",
		},
		{
			name:    "a passkey URL is cut to its host",
			secrets: []string{sentinel},
			in:      "Unable to connect to indexer: https://tracker.example/rss/" + sentinel + "/feed",
			want:    "Unable to connect to indexer: https://tracker.example…",
		},
		{
			name: "a URL with nothing to cut keeps no mark",
			in:   "Unable to reach https://tracker.example",
			want: "Unable to reach https://tracker.example",
		},
		{
			name: "a cut URL is kept as it is",
			in:   "Unable to reach https://tracker.example… now",
			want: "Unable to reach https://tracker.example… now",
		},
		{
			name:    "a neighbour that would spell a secret with the mark goes with it",
			secrets: []string{"k3y", "]z"},
			in:      "key k3yz",
			want:    "key [redacted]",
		},
		{
			name:    "a secret that takes the white space ending a URL leaves no path",
			secrets: []string{"h next"},
			in:      "failed https://h next/path now",
			want:    "failed https://[redacted]… now",
		},
		{
			name:    "a secret the mark holds gets another mark",
			secrets: []string{"redacted"},
			in:      "key redacted refused",
			want:    "key *** refused",
		},
		{
			name: "userinfo goes and the port stays",
			in:   "GET http://user:" + sentinel + "@sonarr:8989/api/v3/series failed",
			want: "GET http://sonarr:8989… failed",
		},
		{
			name: "a query and a fragment go",
			in:   "see https://prowlarr.example/?apikey=" + sentinel + "#top now",
			want: "see https://prowlarr.example… now",
		},
		{
			name: "the scheme matches in any case",
			in:   "HTTPS://Tracker.Example/rss/" + sentinel + " and Http://h/p",
			want: "HTTPS://Tracker.Example… and Http://h…",
		},
		{
			name: "a URL glued to a word is still cut",
			in:   "link:https://tracker.example/rss/x",
			want: "link:https://tracker.example…",
		},
		{
			name: "a line break ends a URL",
			in:   "https://tracker.example/rss/x\nnext line",
			want: "https://tracker.example… next line",
		},
		{
			name: "a URL inside a URL goes with it",
			in:   "https://proxy.example/fetch?u=https://tracker.example/rss/x",
			want: "https://proxy.example…",
		},
		{
			name:    "a secret outside a URL is redacted",
			secrets: []string{sentinel},
			in:      "API key " + sentinel + " was refused",
			want:    "API key [redacted] was refused",
		},
		{
			name:    "a secret in a host is redacted",
			secrets: []string{sentinel},
			in:      "https://" + sentinel + ".example/x",
			want:    "https://[redacted].example…",
		},
		{
			name:    "every configured secret is redacted",
			secrets: []string{"prowlarr-key-1", "sonarr-key-2"},
			in:      "keys prowlarr-key-1 and sonarr-key-2",
			want:    "keys [redacted] and [redacted]",
		},
		{
			name:    "an empty secret redacts nothing",
			secrets: []string{""},
			in:      "nothing to hide",
			want:    "nothing to hide",
		},
		{
			name: "control and bidi runes become spaces",
			in:   "bad\x1b[31m answer\u202e here\r\n",
			want: "bad [31m answer  here  ",
		},
		{
			name: "a long text is cut to 300 bytes with the mark inside",
			in:   strings.Repeat("a", 400),
			want: strings.Repeat("a", 297) + "…",
		},
		{
			name:    "a cut does not leave a secret's prefix",
			secrets: []string{"0123456789"},
			in:      strings.Repeat("a", 296) + "0123456789" + strings.Repeat("b", 10),
			want:    strings.Repeat("a", 296) + "[…",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := New(tc.secrets...).Text(tc.in); got != tc.want {
				t.Errorf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestTextIsIdempotent: Text of a result is that result, so the server's
// Text over text the store kept through Text changes nothing.
func TestTextIsIdempotent(t *testing.T) {
	r := New(sentinel, "k3y", "]z")
	for _, in := range []string{
		"Unable to connect to indexer: https://tracker.example/rss/" + sentinel + "/feed",
		"GET http://user:" + sentinel + "@sonarr:8989/api/v3/series failed",
		"https://" + sentinel + ".example/x and https://h",
		"key k3yz",
		"bad\x1b[31m answer\u202e here https://h\u202e/p\r\n",
		strings.Repeat("a", 296) + "01234" + strings.Repeat("b", 10),
		strings.Repeat("é", 200) + "https://h/" + sentinel,
	} {
		once := r.Text(in)
		if twice := r.Text(once); twice != once {
			t.Errorf("Text(%q) = %q, and Text of that = %q", in, once, twice)
		}
	}
}

func TestHolds(t *testing.T) {
	r := New("", sentinel)
	if !r.Holds("http://"+sentinel+".lan") || r.Holds("http://sonarr.lan") || (&Redactor{}).Holds(sentinel) {
		t.Error("Holds misreads a held secret, a text without one, or a zero Redactor")
	}
}

func TestZeroRedactorCutsURLs(t *testing.T) {
	var r Redactor
	if got, want := r.Text("https://tracker.example/rss/x"), "https://tracker.example…"; got != want {
		t.Errorf("Text = %q, want %q", got, want)
	}
}

func TestNewCopiesSecrets(t *testing.T) {
	secrets := []string{sentinel}
	r := New(secrets...)
	secrets[0] = "other"
	if got, want := r.Text("key "+sentinel), "key [redacted]"; got != want {
		t.Errorf("Text = %q, want %q", got, want)
	}
}
