package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/webbundle"
	"github.com/cplieger/seadex-scout/internal/webui"
	"golang.org/x/net/html"
)

var committedSrc = filepath.Join("..", src)

// committedInputs are the files under web/ a build reads besides the
// entries' sources and node_modules.
var committedInputs = []string{"index.html", "login.html", themeFile, pagesFile, corpusFile, "brand"}

// standIns are the entries' sources and a @cplieger/ui holding what they
// import, a font its stylesheet names by url() and its licence files, so a
// build of v3's config needs no npm install.
var standIns = map[string]string{
	"src/prepaint.ts": "import { applyTheme } from \"@cplieger/ui/theme\";\napplyTheme();\n",
	"src/main.ts":     "document.title = \"fixture\";\n",
	"src/app.css":     "@import \"@cplieger/ui/css/system\";\n",
	"node_modules/@cplieger/ui/package.json": `{"name": "@cplieger/ui", "version": "1.0.0", "type": "module",
  "exports": {"./theme": "./theme.ts", "./css/system": "./css/system.css"}}`,
	"node_modules/@cplieger/ui/theme.ts":                  "export function applyTheme(): void {\n  document.documentElement.dataset.theme = \"light\";\n}\n",
	"node_modules/@cplieger/ui/css/system.css":            "@font-face {\n  font-family: f;\n  src: url(\"../fonts/f.woff2\") format(\"woff2\");\n}\nbody {\n  font-family: f;\n}\n",
	"node_modules/@cplieger/ui/fonts/f.woff2":             "wOF2 stand-in",
	"node_modules/@cplieger/ui/fonts/LICENSE-f":           "font licence\n",
	"node_modules/@cplieger/ui/LICENSE":                   "package licence\n",
	"node_modules/@cplieger/ui/icons/svg/arrow-up.svg":    standInIcon,
	"node_modules/@cplieger/ui/icons/svg/radio-tower.svg": standInIcon,
	"node_modules/@cplieger/ui/icons/svg/history.svg":     standInIcon,
}

const standInIcon = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><path d="M5 12l7-7 7 7M12 19V5"/></svg>`

const standInFont = "node_modules/@cplieger/ui/fonts/f.woff2"

func writeFile(t *testing.T, name string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixture lays out a Src and an Out beside it, Out holding the committed
// keep file, and returns their paths.
func fixture(t *testing.T) (srcDir, outDir string) {
	t.Helper()
	root := t.TempDir()
	srcDir, outDir = filepath.Join(root, "web"), filepath.Join(root, "dist")
	for _, name := range committedInputs {
		from := filepath.Join(committedSrc, name)
		info, err := os.Stat(from)
		if err != nil {
			t.Fatal(err)
		}
		if info.IsDir() {
			if err := os.CopyFS(filepath.Join(srcDir, name), os.DirFS(from)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		writeFile(t, filepath.Join(srcDir, name), readFile(t, from))
	}
	for name, body := range standIns {
		writeFile(t, filepath.Join(srcDir, filepath.FromSlash(name)), []byte(body))
	}
	writeFile(t, filepath.Join(outDir, ".gitignore"), committedKeepFile(t))
	return srcDir, outDir
}

func config(t *testing.T, srcDir, outDir string) webbundle.Config {
	t.Helper()
	cfg, err := configAt(srcDir, outDir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func committedKeepFile(t *testing.T) []byte {
	t.Helper()
	return readFile(t, filepath.Join("..", out, ".gitignore"))
}

func sha(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// bundleFiles reads bundle.json's file list under outDir.
func bundleFiles(t *testing.T, outDir string) map[string]string {
	t.Helper()
	var b struct {
		Files map[string]string `json:"files"`
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(outDir, "bundle.json")), &b); err != nil {
		t.Fatal(err)
	}
	return b.Files
}

func TestBuildOverAFixture(t *testing.T) {
	srcDir, outDir := fixture(t)
	cfg := config(t, srcDir, outDir)
	if _, err := webbundle.Build(cfg); err != nil {
		t.Fatal(err)
	}
	files := bundleFiles(t, outDir)

	t.Run("the tree matches bundle.json", func(t *testing.T) {
		held := map[string]bool{}
		err := filepath.WalkDir(outDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(outDir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "bundle.json" || rel == ".gitignore" {
				return nil
			}
			held[rel] = true
			switch want, ok := files[rel]; {
			case !ok:
				t.Errorf("%s is in the tree and not in bundle.json", rel)
			case want != sha(readFile(t, p)):
				t.Errorf("%s does not match its bundle.json hash", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for name := range files {
			if !held[name] {
				t.Errorf("bundle.json lists %s, which the tree does not hold", name)
			}
		}
	})

	t.Run("the keep file is kept byte for byte", func(t *testing.T) {
		if got := readFile(t, filepath.Join(outDir, ".gitignore")); !bytes.Equal(got, committedKeepFile(t)) {
			t.Errorf(".gitignore after a build = %q, want the committed %q", got, committedKeepFile(t))
		}
	})

	t.Run("a bundled package's licence files are under licenses", func(t *testing.T) {
		for name, want := range map[string]string{
			"licenses/@cplieger/ui@1.0.0/LICENSE":         "package licence\n",
			"licenses/@cplieger/ui@1.0.0/fonts/LICENSE-f": "font licence\n",
		} {
			if got := string(readFile(t, filepath.Join(outDir, filepath.FromSlash(name)))); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
		}
		if index := string(readFile(t, filepath.Join(outDir, "licenses", "index.txt"))); !slices.Contains(strings.Split(index, "\n"), "@cplieger/ui 1.0.0") {
			t.Errorf("licenses/index.txt = %q, want a line @cplieger/ui 1.0.0", index)
		}
	})
}

func TestBuildRefusesAMissingURLTarget(t *testing.T) {
	srcDir, outDir := fixture(t)
	if _, err := webbundle.Build(config(t, srcDir, outDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(srcDir, filepath.FromSlash(standInFont))); err != nil {
		t.Fatal(err)
	}
	_, err := webbundle.Build(config(t, srcDir, outDir))
	if err == nil || !strings.Contains(err.Error(), "f.woff2") {
		t.Fatalf("Build = %v, want an error naming f.woff2", err)
	}
	if _, serr := os.Stat(filepath.Join(outDir, "bundle.json")); !os.IsNotExist(serr) {
		t.Errorf("a failed build left bundle.json (%v), which SPA would serve as built", serr)
	}
	if got := readFile(t, filepath.Join(outDir, ".gitignore")); !bytes.Equal(got, committedKeepFile(t)) {
		t.Errorf(".gitignore after a failed build = %q", got)
	}
}

// themeColour is theme-color.gen.json as cp-shell-colours writes it.
type themeColour struct {
	Light struct{ Shell, Page string } `json:"light"`
	Dark  struct{ Shell, Page string } `json:"dark"`
}

func committedThemeColour(t *testing.T) themeColour {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(committedSrc, themeFile))
	if err != nil {
		t.Fatalf("%v; run npm run system:sync in web/", err)
	}
	var c themeColour
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// headTags returns every meta and link element of the HTML file at name.
func headTags(t *testing.T, name string) []map[string]string {
	t.Helper()
	var tags []map[string]string
	z := html.NewTokenizer(bytes.NewReader(readFile(t, name)))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return tags
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			if tok.Data != "meta" && tok.Data != "link" {
				continue
			}
			attrs := map[string]string{"tag": tok.Data}
			for _, a := range tok.Attr {
				attrs[a.Key] = a.Val
			}
			tags = append(tags, attrs)
		default:
		}
	}
}

// servedFile reads the tree file a root-relative URL the bundle wrote names.
func servedFile(t *testing.T, outDir string, files map[string]string, href string) []byte {
	t.Helper()
	rel := strings.TrimPrefix(href, "/")
	if _, ok := files[rel]; !ok {
		t.Fatalf("%s is not in bundle.json", href)
	}
	return readFile(t, filepath.Join(outDir, filepath.FromSlash(rel)))
}

func TestEachShellCarriesTheHeadBlock(t *testing.T) {
	srcDir, outDir := fixture(t)
	cfg := config(t, srcDir, outDir)
	if _, err := webbundle.Build(cfg); err != nil {
		t.Fatal(err)
	}
	files := bundleFiles(t, outDir)
	theme := committedThemeColour(t)
	for _, shell := range cfg.Shells {
		t.Run(shell, func(t *testing.T) {
			links := map[string][]map[string]string{}
			metas := map[string]string{}
			for _, tag := range headTags(t, filepath.Join(outDir, shell)) {
				switch {
				case tag["tag"] == "link":
					links[tag["rel"]] = append(links[tag["rel"]], tag)
				case tag["name"] == "theme-color":
					if _, dup := metas[tag["media"]]; dup {
						t.Errorf("two theme-color metas for %q", tag["media"])
					}
					metas[tag["media"]] = tag["content"]
				}
			}
			if m := links["manifest"]; len(m) != 1 || !strings.HasSuffix(m[0]["href"], ".webmanifest") {
				t.Errorf("manifest links = %v, want one .webmanifest", m)
			} else {
				servedFile(t, outDir, files, m[0]["href"])
			}
			var svg, png32 bool
			for _, l := range links["icon"] {
				servedFile(t, outDir, files, l["href"])
				svg = svg || l["type"] == "image/svg+xml"
				png32 = png32 || (l["type"] == "image/png" && l["sizes"] == "32x32")
			}
			if !svg || !png32 {
				t.Errorf("icon links = %v, want the SVG mark and the 32x32 PNG", links["icon"])
			}
			if a := links["apple-touch-icon"]; len(a) != 1 || a[0]["sizes"] != "180x180" {
				t.Errorf("apple-touch-icon links = %v, want one at 180x180", a)
			} else {
				servedFile(t, outDir, files, a[0]["href"])
			}
			want := map[string]string{
				"(prefers-color-scheme: light)": theme.Light.Shell,
				"(prefers-color-scheme: dark)":  theme.Dark.Shell,
			}
			if len(metas) != len(want) {
				t.Errorf("theme-color metas = %v, want %v", metas, want)
			}
			for media, colour := range want {
				if metas[media] != colour {
					t.Errorf("theme-color for %s = %q, want %q from theme-color.gen.json", media, metas[media], colour)
				}
			}
		})
	}
}

// pageAt returns the name of the webui.Pages route serving the URL's path.
func pageAt(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	names := map[string]string{}
	for _, p := range webui.Pages {
		mux.HandleFunc("GET "+p.Pattern, func(http.ResponseWriter, *http.Request) {})
		names["GET "+p.Pattern] = p.Name
	}
	_, pattern := mux.Handler(&http.Request{Method: http.MethodGet, URL: u, Host: "x"})
	return names[pattern]
}

func TestManifestHoldsTheShortcuts(t *testing.T) {
	srcDir, outDir := fixture(t)
	cfg := config(t, srcDir, outDir)
	if _, err := webbundle.Build(cfg); err != nil {
		t.Fatal(err)
	}
	files := bundleFiles(t, outDir)
	var href string
	for _, tag := range headTags(t, filepath.Join(outDir, "index.html")) {
		if tag["tag"] == "link" && tag["rel"] == "manifest" {
			href = tag["href"]
		}
	}
	if href == "" {
		t.Fatal("index.html links no manifest")
	}
	var m struct {
		Shortcuts []struct {
			Name, URL string
			Icons     []struct{ Src string }
		}
	}
	if err := json.Unmarshal(servedFile(t, outDir, files, href), &m); err != nil {
		t.Fatal(err)
	}
	want := []struct{ name, url, icon, page string }{
		{"Upgrades", "/library?need=upgrade", "arrow-up", "library"},
		{"Releases", "/releases", "radio-tower", "releases"},
		{"Activity", "/activity", "history", "activity"},
	}
	if len(m.Shortcuts) != len(want) {
		t.Fatalf("shortcuts = %+v, want %d", m.Shortcuts, len(want))
	}
	for i, w := range want {
		got := m.Shortcuts[i]
		if got.Name != w.name || got.URL != w.url {
			t.Errorf("shortcut %d = %s %s, want %s %s", i, got.Name, got.URL, w.name, w.url)
		}
		if page := pageAt(t, got.URL); page != w.page {
			t.Errorf("shortcut %s URL %s routes to page %q, want %q", got.Name, got.URL, page, w.page)
		}
		if len(got.Icons) != 1 || !strings.HasPrefix(got.Icons[0].Src, "/assets/shortcut-"+w.icon+"-192-") {
			t.Errorf("shortcut %s icons = %+v, want ui's %s drawn at 192", got.Name, got.Icons, w.icon)
		} else {
			servedFile(t, outDir, files, got.Icons[0].Src)
		}
	}
}

// tabInk is the tab tile's mark colour: white has the higher WCAG contrast
// ratio with Brand.Fill #3372bf.
const tabInk = "#ffffff"

var tabIconURL = regexp.MustCompile(`^/assets/icon-any-[A-Za-z0-9]+\.svg$`)

// svgElement is one start tag of an SVG file and its depth, the root at 0.
type svgElement struct {
	name  string
	depth int
	attrs map[string]string
}

func svgElements(t *testing.T, body []byte) []svgElement {
	t.Helper()
	var els []svgElement
	d := xml.NewDecoder(bytes.NewReader(body))
	for depth := 0; ; {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return els
		}
		if err != nil {
			t.Fatal(err)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			attrs := map[string]string{}
			for _, a := range tok.Attr {
				if a.Name.Space == "" {
					attrs[a.Name.Local] = a.Value
				}
			}
			els = append(els, svgElement{tok.Name.Local, depth, attrs})
			depth++
		case xml.EndElement:
			depth--
		default:
		}
	}
}

func TestTabIconIsTheAnyTile(t *testing.T) {
	srcDir, outDir := fixture(t)
	cfg := config(t, srcDir, outDir)
	if _, err := webbundle.Build(cfg); err != nil {
		t.Fatal(err)
	}
	var href string
	for _, tag := range headTags(t, filepath.Join(outDir, "index.html")) {
		if tag["tag"] == "link" && tag["rel"] == "icon" && tag["type"] == "image/svg+xml" {
			href = tag["href"]
		}
	}
	if !tabIconURL.MatchString(href) {
		t.Fatalf("the SVG icon link = %q, want /assets/icon-any-<hash>.svg", href)
	}
	tile := svgElements(t, servedFile(t, outDir, bundleFiles(t, outDir), href))
	mark := svgElements(t, readFile(t, filepath.Join(committedSrc, filepath.FromSlash(cfg.Brand.Mark))))
	if len(tile) != len(mark)+2 || tile[0].name != "svg" || tile[1].name != "rect" || tile[2].name != "svg" {
		t.Fatalf("tab icon elements = %+v, want an svg holding a rect, then the %d elements of the mark", tile, len(mark))
	}
	if vb := strings.Fields(tile[0].attrs["viewBox"]); len(vb) != 4 || tile[1].attrs["width"] != vb[2] || tile[1].attrs["height"] != vb[3] {
		t.Errorf("the tile's rect is %sx%s in a view box of %q, want it full-bleed", tile[1].attrs["width"], tile[1].attrs["height"], tile[0].attrs["viewBox"])
	}
	if got := tile[1].attrs["fill"]; got != cfg.Brand.Fill {
		t.Errorf("the tile's rect fill = %q, want Brand.Fill %q", got, cfg.Brand.Fill)
	}
	if got, want := tile[2].attrs["viewBox"], mark[0].attrs["viewBox"]; got != want {
		t.Errorf("the nested mark's view box = %q, want the mark's %q", got, want)
	}
	for i, m := range mark[1:] {
		got := tile[i+3]
		if got.name != m.name || got.depth != m.depth+1 {
			t.Errorf("tab icon element %d = %s at depth %d, want the mark's %s at depth %d", i+3, got.name, got.depth, m.name, m.depth+1)
			continue
		}
		for k, v := range m.attrs {
			if want := strings.ReplaceAll(v, "currentColor", tabInk); got.attrs[k] != want {
				t.Errorf("the mark's %s %s = %q in the tab icon, want %q", m.name, k, got.attrs[k], want)
			}
		}
	}
}

func TestBuildRefusesAShellThemeColorMeta(t *testing.T) {
	srcDir, outDir := fixture(t)
	shell := filepath.Join(srcDir, "index.html")
	body := string(readFile(t, shell))
	held := strings.Replace(body, `<meta charset="utf-8" />`, `<meta charset="utf-8" /><meta name="theme-color" content="#3372bf" />`, 1)
	if held == body {
		t.Fatal("index.html has no <meta charset> to insert after")
	}
	writeFile(t, shell, []byte(held))
	_, err := webbundle.Build(config(t, srcDir, outDir))
	if err == nil || !strings.Contains(err.Error(), "index.html") || !strings.Contains(err.Error(), "theme-color") {
		t.Fatalf("Build = %v, want a refusal naming index.html and theme-color", err)
	}
	if _, serr := os.Stat(filepath.Join(outDir, "bundle.json")); !os.IsNotExist(serr) {
		t.Errorf("a refused build left bundle.json (%v)", serr)
	}
}
