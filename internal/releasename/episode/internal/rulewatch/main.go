// Command rulewatch reports when Sonarr changed a file this repository's
// title reader was written from. It compares each copy under
// ../../testdata/<set> with the file at the head of the Sonarr branch its
// manifest.json names, and writes a proposal in the form
// cplieger/ci's community-data-refresh reads: no file to change, and one
// notice for each set that is behind.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// maxAnswer bounds one answer; Sonarr's Parser.cs has 100 KB.
const maxAnswer = 4 << 20

// notice is one entry of notices.json (cplieger/ci docs/workflows.md).
type notice struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Body     string   `json:"body"`
	Upstream string   `json:"upstream"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Labels   []string `json:"labels"`
}

// set is a manifest.json.
type set struct {
	Files map[string]struct {
		Path string `json:"path"`
	} `json:"files"`
	Commit     string `json:"commit"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
}

// source answers with a repository's files; tests use one of their own.
type source struct {
	client   *http.Client
	api, raw string // the addresses of GitHub's API and of its raw files
	token    string
}

func main() {
	data := flag.String("data", "internal/releasename/episode/testdata", "folder of the sets")
	out := flag.String("out", "", "folder for the proposal")
	flag.Parse()
	src := source{
		client: &http.Client{Timeout: time.Minute, CheckRedirect: stay}, token: os.Getenv("GITHUB_TOKEN"),
		api: "https://api.github.com", raw: "https://raw.githubusercontent.com",
	}
	if err := run(context.Background(), src, *data, *out); err != nil {
		log.Fatal(err)
	}
}

// stay follows no redirect, so the token goes to GitHub's API alone and a
// moved repository is an error to look at.
func stay(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func run(ctx context.Context, src source, data, out string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	entries, err := os.ReadDir(data)
	if err != nil {
		return err
	}
	notices, sets := []notice{}, 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sets++
		name := e.Name()
		n, behind, checkErr := src.check(ctx, name, filepath.Join(data, name, "manifest.json"))
		if checkErr != nil {
			return fmt.Errorf("%s: %w", name, checkErr)
		}
		if behind {
			notices = append(notices, n)
		}
	}
	if sets == 0 {
		return fmt.Errorf("no set under %s", data)
	}
	list, err := json.MarshalIndent(notices, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	return errors.Join(
		os.WriteFile(filepath.Join(out, "proposal.json"), []byte(`{"changes": []}`+"\n"), 0o600),
		os.WriteFile(filepath.Join(out, "notices.json"), append(list, '\n'), 0o600),
	)
}

// check compares one set with its branch. A file that is gone there counts as
// changed; any other failure is an error, never "nothing changed".
func (s source) check(ctx context.Context, name, manifest string) (notice, bool, error) {
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return notice{}, false, err
	}
	var m set
	err = json.Unmarshal(raw, &m)
	if err != nil {
		return notice{}, false, err
	}
	repo, ok := strings.CutPrefix(m.Repository, "https://github.com/")
	if !ok || len(m.Files) == 0 || m.Branch == "" {
		return notice{}, false, errors.New("manifest.json names no GitHub repository, no branch or no file")
	}
	var head struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	answer, found, err := s.get(ctx, s.api+"/repos/"+repo+"/branches/"+url.PathEscape(m.Branch))
	switch {
	case err != nil:
		return notice{}, false, err
	case !found:
		return notice{}, false, fmt.Errorf("%s has no branch %q any more: choose the one to follow in manifest.json", repo, m.Branch)
	}
	if err := json.Unmarshal(answer, &head); err != nil || len(head.Commit.SHA) != 40 {
		return notice{}, false, fmt.Errorf("the head of %s is unreadable: %w", m.Branch, err)
	}
	var changed []string
	for _, file := range slices.Sorted(maps.Keys(m.Files)) {
		copied, err := os.ReadFile(filepath.Join(filepath.Dir(manifest), file))
		if err != nil {
			return notice{}, false, err
		}
		now, found, err := s.get(ctx, s.raw+"/"+repo+"/"+head.Commit.SHA+"/"+m.Files[file].Path)
		if err != nil {
			return notice{}, false, err
		}
		if !found || !bytes.Equal(relevant(file, now), relevant(file, copied)) {
			changed = append(changed, m.Files[file].Path)
		}
	}
	return notice{
		ID: "title-reader-" + name, Upstream: "sonarr", From: m.Commit, To: head.Commit.SHA, Labels: []string{"sonarr"},
		Title: "Sonarr changed how it reads titles (" + name + ")",
		Body: "The title reader was written from these files, and they are different now on the branch " + code(m.Branch) + ":\n\n" + list(changed) +
			"\nLook whether a rule for titles changed. If so, bring the reader and its recorded answers up to date; if not, copy the files anew and record their commit and checksums in " + code("testdata/"+name+"/manifest.json") + ".\n",
	}, len(changed) > 0, nil
}

// relevant is what counts of a file. Sonarr's files partly have CRLF line
// ends, a checkout here LF. Of a project file only the version of
// Diacritical.Net counts, whose character map the reader holds: the rest
// changes with every library Sonarr updates.
func relevant(file string, b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	if filepath.Ext(file) != ".csproj" {
		return b
	}
	var kept []byte
	for line := range bytes.Lines(b) {
		if bytes.Contains(line, []byte("Diacritical.Net")) {
			kept = append(kept, line...)
		}
	}
	return kept
}

func (s source) get(ctx context.Context, address string) (body []byte, found bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return nil, false, err
	}
	if s.token != "" && strings.HasPrefix(address, s.api+"/") {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, false, nil
	default:
		return nil, false, fmt.Errorf("%s answers %s", address, resp.Status)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err == nil && len(body) > maxAnswer {
		err = fmt.Errorf("%s: more than %d bytes", address, maxAnswer)
	}
	return body, true, err
}

func code(s string) string { return "`" + s + "`" }

func list(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		b.WriteString("- " + code(p) + "\n")
	}
	return b.String()
}
