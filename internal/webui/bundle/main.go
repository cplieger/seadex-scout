// Command bundle builds the web UI's bundle with webbundle from the
// repository's web/ into dist, the tree internal/webui embeds; with -pages it writes the
// client's page table and page corpus instead. go generate
// ./internal/webui/... runs both from internal/webui, the -pages step first,
// since a build refuses page files that no longer match webui.Pages.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cplieger/go/webbundle"
	"github.com/cplieger/seadex-scout/internal/webui"
)

const (
	src        = "../../web"
	out        = "dist"
	pagesFile  = "pages.gen.ts"
	corpusFile = "pages.corpus.gen.json"
	// themeFile is what web's npm run system:sync writes with ui's
	// cp-shell-colours from v3's seeds; it sits under src, out of go:embed's reach.
	themeFile = "theme-color.gen.json"
)

func main() {
	pages := flag.Bool("pages", false, "write the page table and page corpus under "+src+", then stop")
	flag.Parse()
	var err error
	if *pages {
		err = writePages(src)
	} else {
		err = build()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bundle:", err)
		os.Exit(1)
	}
}

// configAt is the bundle's configuration over the source tree src, writing
// out. It fails when src holds no readable, decodable theme-color.gen.json.
func configAt(src, out string) (webbundle.Config, error) {
	b, err := os.ReadFile(filepath.Join(src, themeFile))
	if err != nil {
		return webbundle.Config{}, err
	}
	var theme webbundle.ThemeColor
	if err := json.Unmarshal(b, &theme); err != nil {
		return webbundle.Config{}, fmt.Errorf("%s: %w", themeFile, err)
	}
	return webbundle.Config{
		Src:       src,
		Out:       out,
		Shells:    []string{"index.html", "sign-in.html"},
		Pages:     pages(),
		APIPrefix: webui.APIPrefix,
		Entries: []webbundle.Entry{
			{Name: "prepaint", Path: "src/prepaint.ts", Kind: webbundle.Classic, Allow: []string{"@cplieger/ui/theme"}},
			{Name: "app", Path: "src/main.ts", Kind: webbundle.Module},
			{Name: "app", Path: "src/app.css", Kind: webbundle.Style},
		},
		Brand:      webbundle.Brand{Mark: "brand/mark.svg", Fill: "#3372bf"},
		ThemeColor: theme,
		Manifest: webbundle.Manifest{
			Name:        "seadex-scout",
			ShortName:   "seadex-scout",
			Description: "seadex-scout keeps your Sonarr and Radarr anime library in sync with the best releases on SeaDex, the community list of the best release for each show.",
			Shortcuts: []webbundle.Shortcut{
				{Name: "Upgrades", URL: "/library?need=upgrade", Icon: "arrow-up"},
				{Name: "Releases", URL: "/releases", Icon: "radio-tower"},
				{Name: "Activity", URL: "/activity", Icon: "history"},
			},
		},
		PagesFile:      pagesFile,
		PageCorpusFile: corpusFile,
	}, nil
}

func pages() []webbundle.Page {
	p := make([]webbundle.Page, len(webui.Pages))
	for i, page := range webui.Pages {
		p[i] = webbundle.Page(page)
	}
	return p
}

func build() error {
	cfg, err := configAt(src, out)
	if err != nil {
		return err
	}
	_, err = webbundle.Build(cfg)
	return err
}

// renderPages returns each committed page file's name under dir and the
// bytes it must hold.
func renderPages(dir string) (map[string][]byte, error) {
	table, err := webbundle.RenderPages(pages(), webui.APIPrefix)
	if err != nil {
		return nil, err
	}
	corpus, err := webbundle.RenderPageCorpus(pages(), webui.APIPrefix)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{filepath.Join(dir, pagesFile): table, filepath.Join(dir, corpusFile): corpus}, nil
}

func writePages(dir string) error {
	files, err := renderPages(dir)
	if err != nil {
		return err
	}
	for name, body := range files {
		if err := os.WriteFile(name, body, 0o600); err != nil {
			return err
		}
	}
	return nil
}
