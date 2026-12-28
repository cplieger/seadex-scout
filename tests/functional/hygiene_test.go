//go:build functional

package functional

import (
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

type publicHost struct {
	host  string
	files []string // path.Match patterns
}

// publicHosts are the real hosts a committed fixture may name, each with the
// fixtures that carry it. A host matches itself and its subdomains.
var publicHosts = []publicHost{
	// SeaDex and AniList, in the recorded animap answer, the v2 feed, the wire
	// goldens and the durable store's frozen alert labels.
	{"seadex.moe", []string{"internal/indexer/testdata/v2-rss/*.xml", "internal/wire/testdata/entry.json", "testdata/store-durable.db"}},
	{"anilist.co", []string{"internal/scout/testdata/route_by_mapping.animap.json"}},
	// The recorded animap answers name their sources and licence, and the
	// entry golden carries the Report to animap links to animap's issue form.
	{"github.com", []string{"internal/mapping/testdata/animap-v2.json", "internal/scout/testdata/route_by_mapping.animap.json", "internal/wire/testdata/entry.json"}},
	{"anidb.net", []string{"internal/mapping/testdata/animap-v2.json", "internal/scout/testdata/route_by_mapping.animap.json"}},
	{"thetvdb.com", []string{"internal/scout/testdata/route_by_mapping.animap.json"}},
	{"opendatacommons.org", []string{"internal/mapping/testdata/animap-v2.json", "internal/scout/testdata/route_by_mapping.animap.json"}},
	// The trackers SeaDex links to.
	{"nyaa.si", []string{
		"internal/compare/testdata/v2-compare.json",
		"internal/fakeup/fakeup_test.go",
		"internal/indexer/testdata/prowlarr-nyaa-search.xml",
		"internal/indexer/testdata/v2-rss/*",
		"internal/view/testdata/v2-report.json",
		"internal/wire/testdata/entry.json",
		"internal/wire/testdata/library.json",
		"testdata/store-durable.db",
	}},
	{"animebytes.tv", []string{"internal/compare/testdata/v2-compare.json", "internal/indexer/testdata/v2-rss/ab-*.xml", "testdata/store-durable.db"}},
	{"animetosho.org", []string{"internal/compare/testdata/v2-compare.json"}},
	// The announce trackers in the recorded Nyaa answer's magnet links.
	{"nyaa.tracker.wf", []string{"internal/indexer/testdata/prowlarr-nyaa-search.xml"}},
	{"open.stealth.si", []string{"internal/indexer/testdata/prowlarr-nyaa-search.xml"}},
	{"tracker.opentrackr.org", []string{"internal/indexer/testdata/prowlarr-nyaa-search.xml"}},
	{"exodus.desync.com", []string{"internal/indexer/testdata/prowlarr-nyaa-search.xml"}},
	{"tracker.torrent.eu.org", []string{"internal/indexer/testdata/prowlarr-nyaa-search.xml"}},
}

// TestPublicHygiene holds every committed fixture to public names: no address
// of a real deployment reaches the public repository.
func TestPublicHygiene(t *testing.T) {
	fsys := os.DirFS(filepath.Join("..", ".."))
	files, err := fixtureFiles(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, "internal/indexer/testdata/prowlarr-nyaa-search.xml") {
		t.Fatalf("the walk missed internal/indexer/testdata/prowlarr-nyaa-search.xml: %v", files)
	}
	for _, p := range hygieneProblems(fsys, files, publicHosts) {
		t.Error(p)
	}
}

func TestPublicHygieneRules(t *testing.T) {
	cases := []struct {
		name  string
		fsys  fstest.MapFS
		allow []publicHost
		want  []string
	}{
		{
			name: "a private address in the smoke fixture",
			fsys: fstest.MapFS{"tests/fixtures/config.yaml": file(`url: "http://192.168.1.10:8989"`)},
			want: []string{"tests/fixtures/config.yaml: IPv4 192.168.1.10"},
		},
		{
			name: "a LAN host in a package's testdata",
			fsys: fstest.MapFS{"internal/x/testdata/in.json": file(`{"url":"http://nas.lan/"}`)},
			want: []string{"internal/x/testdata/in.json: host nas.lan"},
		},
		{
			name: "a private address in a fake",
			fsys: fstest.MapFS{"internal/fakeup/arr.go": file(`const base = "http://10.0.0.5:8989"`)},
			want: []string{"internal/fakeup/arr.go: IPv4 10.0.0.5"},
		},
		{
			name: "public names and documentation addresses pass",
			fsys: fstest.MapFS{"tests/fixtures/ok.yaml": file(`
a: "http://127.0.0.1:1/1/api"
b: "https://user:pw@sonarr.example.com:8989/x"
c: "http://[::1]:80/" d: "http://[2001:db8::1]/" e: 192.0.2.10 198.51.100.7 203.0.113.255
f: "http://radarr.test" g: "https://tracker.example/rss" h: "http://localhost:9118"
version: "4.0.20.3014" other: "6.4.4.10685" build: "10.1.2.3.4"
tmpl: fmt.Sprintf("http://%s/", addr) + "https://" + host`)},
		},
		{
			name: "a URL nested in JSON escapes or percent-encoding is judged",
			fsys: fstest.MapFS{
				"internal/x/testdata/a.json": file(`{"u":"https:\/\/nas.lan\/x"}`),
				"internal/x/testdata/b.xml":  file(`magnet:?xt=urn:btih:00&amp;tr=http%3A%2F%2Fnas.lan%3A7777%2Fannounce`),
			},
			want: []string{"internal/x/testdata/a.json: host nas.lan", "internal/x/testdata/b.xml: host nas.lan"},
		},
		{
			name: "a namespace URI is skipped and the element beside it is not",
			fsys: fstest.MapFS{
				"internal/x/testdata/feed.xml": file(`<rss xmlns:atom="http://nas.lan/ns" xmlns='http://nas.lan/2'><link>http://box.lan/</link></rss>`),
			},
			want: []string{"internal/x/testdata/feed.xml: host box.lan"},
		},
		{
			name: "a non-documentation IPv6 host is refused",
			fsys: fstest.MapFS{"internal/x/testdata/in.json": file(`"http://[fe80::1]:80/"`)},
			want: []string{"internal/x/testdata/in.json: host [fe80::1]"},
		},
		{
			name: "fuzz corpora, code and dependency trees are not fixtures",
			fsys: fstest.MapFS{
				"internal/x/testdata/fuzz/FuzzX/0a": file(`192.168.1.10`),
				"internal/x/x.go":                   file(`192.168.1.10`),
				"web/node_modules/p/testdata/a":     file(`192.168.1.10`),
				".git/testdata/a":                   file(`192.168.1.10`),
				"tests/other/a":                     file(`192.168.1.10`),
			},
		},
		{
			name:  "a public host passes only in the fixtures listed for it",
			allow: []publicHost{{"nyaa.si", []string{"internal/a/testdata/*.json"}}},
			fsys: fstest.MapFS{
				"internal/a/testdata/in.json": file(`"https://nyaa.si/view/1" "https://sukebei.nyaa.si/view/2"`),
				"internal/b/testdata/in.json": file(`"https://nyaa.si/view/1"`),
			},
			want: []string{"internal/b/testdata/in.json: host nyaa.si"},
		},
		{
			name:  "a listed fixture that no longer carries its host is reported",
			allow: []publicHost{{"anidb.net", []string{"internal/a/testdata/in.json"}}},
			fsys:  fstest.MapFS{"internal/a/testdata/in.json": file(`{}`)},
			want:  []string{"publicHosts: no fixture matching internal/a/testdata/in.json carries anidb.net"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files, err := fixtureFiles(tc.fsys)
			if err != nil {
				t.Fatal(err)
			}
			if got := hygieneProblems(tc.fsys, files, tc.allow); !slices.Equal(got, tc.want) {
				t.Errorf("problems = %q, want %q", got, tc.want)
			}
		})
	}
}

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

// fixtureFiles lists the committed fixtures: tests/fixtures/, internal/fakeup/
// and every testdata/ but the generated fuzz corpora.
func fixtureFiles(fsys fs.FS) ([]string, error) {
	var files []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return fs.SkipDir
			}
			if d.Name() == "fuzz" && path.Base(path.Dir(p)) == "testdata" {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(p, "tests/fixtures/") || strings.HasPrefix(p, "internal/fakeup/") ||
			slices.Contains(strings.Split(path.Dir(p), "/"), "testdata") {
			files = append(files, p)
		}
		return nil
	})
	return files, err
}

var (
	// An XML namespace URI is a name, never fetched.
	xmlnsAttr = regexp.MustCompile(`xmlns(?::[\w.-]+)?\s*=\s*(?:"[^"]*"|'[^']*')`)
	pctByte   = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
	digitRun  = regexp.MustCompile(`[0-9.]+`)
	authority = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://([A-Za-z0-9._~%:@\[\]-]*)`)

	// Loopback is checked apart; these are RFC 5737's and RFC 3849's
	// documentation ranges.
	documentation = []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
)

// fixtureText is the text the checks read: XML namespace URIs dropped, and
// JSON's escaped slash and URL percent-encoding undone, so a URL nested in a
// query (a magnet link's trackers) or a JSON string is read as one.
func fixtureText(data []byte) string {
	s := xmlnsAttr.ReplaceAllString(string(data), "")
	s = strings.ReplaceAll(s, `\/`, "/")
	return pctByte.ReplaceAllStringFunc(s, func(m string) string {
		b, _ := strconv.ParseUint(m[1:], 16, 8)
		return string([]byte{byte(b)})
	})
}

func documentationAddr(a netip.Addr) bool {
	if a.IsLoopback() {
		return true
	}
	for _, p := range documentation {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func under(host, parent string) bool {
	return host == parent || strings.HasSuffix(host, "."+parent)
}

// reservedName reports a name RFC 2606 and RFC 6761 reserve for tests and
// documentation, which no deployment can hold.
func reservedName(host string) bool {
	for _, p := range []string{"localhost", "example.com", "example.net", "example.org", "test", "example", "invalid"} {
		if under(host, p) {
			return true
		}
	}
	return false
}

// urlHost is the host of a URL authority, lowercased with its user info and
// port dropped; false for an empty or templated one (`"http://%s"`).
func urlHost(auth string) (string, bool) {
	if i := strings.LastIndex(auth, "@"); i >= 0 {
		auth = auth[i+1:]
	}
	if rest, ok := strings.CutPrefix(auth, "["); ok {
		ip, _, found := strings.Cut(rest, "]")
		return ip, found && ip != ""
	}
	host, _, _ := strings.Cut(auth, ":")
	host = strings.ToLower(strings.TrimRight(host, ".]"))
	return host, host != "" && !strings.ContainsAny(host, "%[]")
}

// hygieneProblems judges each file's IPv4 literals and URL hosts, and reports
// an allowlist entry whose listed fixtures no longer carry its host.
func hygieneProblems(fsys fs.FS, files []string, allow []publicHost) []string {
	used := map[[2]string]bool{}
	var problems []string
	for _, name := range files {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			problems = append(problems, name+": "+err.Error())
			continue
		}
		found := map[string]bool{}
		text := fixtureText(data)
		for _, run := range digitRun.FindAllString(text, -1) {
			run = strings.Trim(run, ".")
			if strings.Count(run, ".") != 3 {
				continue
			}
			if a, err := netip.ParseAddr(run); err == nil && !documentationAddr(a) {
				found["IPv4 "+run] = true
			}
		}
		for _, m := range authority.FindAllStringSubmatch(text, -1) {
			host, ok := urlHost(m[1])
			if !ok {
				continue
			}
			if a, err := netip.ParseAddr(host); err == nil {
				if a.Is6() && !documentationAddr(a) {
					found["host ["+host+"]"] = true
				}
				continue
			}
			if reservedName(host) || allowed(host, name, allow, used) {
				continue
			}
			found["host "+host] = true
		}
		for _, p := range slices.Sorted(maps.Keys(found)) {
			problems = append(problems, name+": "+p)
		}
	}
	for _, e := range allow {
		for _, glob := range e.files {
			if !used[[2]string{e.host, glob}] {
				problems = append(problems, fmt.Sprintf("publicHosts: no fixture matching %s carries %s", glob, e.host))
			}
		}
	}
	return problems
}

func allowed(host, name string, allow []publicHost, used map[[2]string]bool) bool {
	for _, e := range allow {
		if !under(host, e.host) {
			continue
		}
		for _, glob := range e.files {
			if ok, _ := path.Match(glob, name); ok {
				used[[2]string{e.host, glob}] = true
				return true
			}
		}
	}
	return false
}
