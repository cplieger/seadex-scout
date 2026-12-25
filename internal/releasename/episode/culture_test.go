// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	cultureProbes  = flag.String("culture-probes", "", "write the culture probe names, one per line, to this file")
	cultureAnswers = flag.String("culture-answers", "", "SET=FILE: record Sonarr's answers (ask.sh output, gzip allowed) as testdata/SET/culture.tsv")
	cultureHeader  = flag.String("culture-header", "", "the recording facts, written as culture.tsv's first line")
)

// cultureSets are the sets whose recorded culture answers certify a rune,
// each with the Sonarr build its recording must come from; a rune is
// certified only when every one of them reads it as plain text.
var cultureSets = map[string]string{"sonarr-v4": "4.0.20.3014", "sonarr-v5": "5.0.0.3119"}

const (
	cultureNeedle = "special"
	cultureFrame  = "Show.S01.1080p.WEB-DL-GRP"
)

// cultureInstances is what Sonarr is asked about rune r: r inside the needle
// at each inner position and in place of each run of its letters, and for
// printable ASCII also right before and right after it.
func cultureInstances(r rune) []string {
	n := cultureNeedle
	var out []string
	for k := 1; k < len(n); k++ {
		out = append(out, n[:k]+string(r)+n[k:])
	}
	for i := range len(n) {
		for j := i + 1; j <= len(n); j++ {
			out = append(out, n[:i]+string(r)+n[j:])
		}
	}
	if printable(r) {
		out = append(out, string(r)+n, n+string(r))
	}
	return out
}

// cultureCandidates is every rune a probe can ask about: printable ASCII,
// then every other BMP rune except the surrogates and NUL, LF and CR, which
// a probe line cannot carry. It does not depend on the refusal table, so a
// recording stays valid when that table changes.
func cultureCandidates() []rune {
	var out []rune
	for r := rune(0x20); r <= 0x7E; r++ {
		out = append(out, r)
	}
	for r := rune(1); r <= 0xFFFF; r++ {
		switch {
		case printable(r), r == '\n', r == '\r', r >= 0xD800 && r <= 0xDFFF:
			continue
		}
		out = append(out, r)
	}
	return out
}

// cultureNames is the probe names in recording order: one per instance for
// printable ASCII, whose answers differ by instance, and one holding all
// instances for every other rune.
func cultureNames() []string {
	var out []string
	for _, r := range cultureCandidates() {
		insts := cultureInstances(r)
		if printable(r) {
			for _, in := range insts {
				out = append(out, cultureFrame+" "+in)
			}
			continue
		}
		out = append(out, cultureFrame+" "+strings.Join(insts, " "))
	}
	return out
}

// TestCultureProbes writes the probe names when -culture-probes is set.
func TestCultureProbes(t *testing.T) {
	if *cultureProbes == "" {
		t.Skip("no -culture-probes")
	}
	if err := os.WriteFile(*cultureProbes, []byte(strings.Join(cultureNames(), "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// answer is one parse answer: t when Sonarr turned the season pack into a
// special, f when it kept it, x when the name did not reach the compare as
// asked (no season pack, or other release tokens). An answer for another
// name is an error.
func answer(line []byte, name string) (byte, error) {
	var a struct {
		Title string `json:"title"`
		Info  *struct {
			FullSeason    bool   `json:"fullSeason"`
			Special       bool   `json:"special"`
			ReleaseTokens string `json:"releaseTokens"`
		} `json:"parsedEpisodeInfo"`
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return 0, err
	}
	if a.Title != name {
		return 0, fmt.Errorf("answer for %q, asked %q", a.Title, name)
	}
	switch tail := strings.TrimPrefix(name, cultureFrame); {
	case a.Info == nil || !strings.HasSuffix(a.Info.ReleaseTokens, tail):
		return 'x', nil
	case a.Info.Special && !a.Info.FullSeason:
		return 't', nil
	case a.Info.FullSeason && !a.Info.Special:
		return 'f', nil
	}
	return 'x', nil
}

// TestCultureRecord writes testdata/SET/culture.tsv from Sonarr's answers
// when -culture-answers is set: per printable ASCII rune its answers in
// instance order, then every other rune grouped into ranges of one answer.
func TestCultureRecord(t *testing.T) {
	if *cultureAnswers == "" {
		t.Skip("no -culture-answers")
	}
	set, file, ok := strings.Cut(*cultureAnswers, "=")
	if !ok || *cultureHeader == "" {
		t.Fatal("want -culture-answers SET=FILE and -culture-header")
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rd io.Reader = f
	if strings.HasSuffix(file, ".gz") {
		if rd, err = gzip.NewReader(f); err != nil {
			t.Fatal(err)
		}
	}
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<24)
	if !sc.Scan() {
		t.Fatal("no answers")
	}
	build, known := cultureSets[set]
	if !known || sc.Text() != "#version "+build || !strings.HasPrefix(*cultureHeader, "Sonarr "+build+" ") {
		t.Fatalf("answers of %q: set %s records Sonarr %q, and the header must name it", sc.Text(), set, build)
	}
	if !recordsRun(*cultureHeader, readManifest(t, set).Commit) {
		t.Fatal("the header must name the set's donor commit, the .NET build and the ICU version")
	}
	names := cultureNames()
	got := make([]byte, 0, len(names))
	for i := 0; sc.Scan(); i++ {
		if i >= len(names) {
			t.Fatal("more answers than probe names")
		}
		a, err := answer(sc.Bytes(), names[i])
		if err != nil {
			t.Fatalf("answer %d: %v", i+1, err)
		}
		got = append(got, a)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(names) {
		t.Fatalf("%d answers for %d probe names", len(got), len(names))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", *cultureHeader)
	b.WriteString("# Per printable ASCII rune: its hex, then one answer per instance (t: Sonarr made the pack a special, f: it kept it, x: the name did not reach the compare as asked). Then each range of other runes with one answer for its single name. To re-record: write the names with -culture-probes, ask each through the set's parse endpoint (one JSON answer per line after a #version line), then run -culture-answers and -culture-header.\n")
	k := 0
	var rs []rune
	var as []byte
	for _, r := range cultureCandidates() {
		if printable(r) {
			n := len(cultureInstances(r))
			fmt.Fprintf(&b, "%04X\t%s\n", r, got[k:k+n])
			k += n
			continue
		}
		rs, as = append(rs, r), append(as, got[k])
		k++
	}
	for i := 0; i < len(rs); {
		j := i
		for j+1 < len(rs) && rs[j+1] == rs[j]+1 && as[j+1] == as[i] {
			j++
		}
		fmt.Fprintf(&b, "%04X-%04X\t%c\n", rs[i], rs[j], as[i])
		i = j + 1
	}
	if err := os.WriteFile(filepath.Join("testdata", set, "culture.tsv"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// recordsRun reports whether a recording's header names the build it ran:
// the set's donor commit, the .NET build and the ICU version, so a recording
// from another commit or runtime of the same Sonarr version certifies
// nothing.
func recordsRun(header, commit string) bool {
	return strings.Contains(header, "Sonarr source commit "+commit+",") && runtimeVersions.MatchString(header)
}

var runtimeVersions = regexp.MustCompile(`\.NET \d+\.\d+\.\d+\b.*\bICU \d+\b`)

// TestCultureRecordsRun: a recording certifies only for the donor commit it
// names, with its .NET and ICU stated.
func TestCultureRecordsRun(t *testing.T) {
	v4, v5 := readManifest(t, "sonarr-v4").Commit, readManifest(t, "sonarr-v5").Commit
	header := "# Sonarr 5.0.0.3119 GET /api/v5/parse; Sonarr source commit " + v5 + ", .NET 10.0.15; ICU 76 loaded"
	if !recordsRun(header, v5) {
		t.Error("the v5 header does not record its run")
	}
	if recordsRun(header, v4) {
		t.Error("a v5 recording certifies v4's commit")
	}
	if recordsRun(strings.Replace(header, "ICU 76", "ICU", 1), v5) || recordsRun(strings.Replace(header, ".NET 10.0.15", "", 1), v5) {
		t.Error("a header without the ICU version or the .NET build records the run")
	}
}

// readCulture reads a set's culture.tsv into the answers per candidate.
func readCulture(t *testing.T, set string) map[rune]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", set, "culture.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(string(b), "\n")
	if !strings.HasPrefix(header, "# Sonarr "+cultureSets[set]+" ") || !recordsRun(header, readManifest(t, set).Commit) {
		t.Fatalf("%s culture.tsv is not a recording of Sonarr %s at the donor commit, with its .NET and ICU", set, cultureSets[set])
	}
	out := map[rune]string{}
	for i, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		runes, ans, ok := strings.Cut(l, "\t")
		lo, hi, _ := strings.Cut(runes, "-")
		if hi == "" {
			hi = lo
		}
		a, err1 := strconv.ParseUint(lo, 16, 32)
		z, err2 := strconv.ParseUint(hi, 16, 32)
		if !ok || err1 != nil || err2 != nil || a > z {
			t.Fatalf("%s culture.tsv:%d: %q", set, i+1, l)
		}
		for r := rune(a); r <= rune(z); r++ {
			if _, dup := out[r]; dup {
				t.Fatalf("%s culture.tsv:%d: U+%04X twice", set, i+1, r)
			}
			out[r] = ans
		}
	}
	return out
}

// computeCulture checks each set's recording against the ASCII compare and
// lists the runes outside printable ASCII that every set reads as plain
// text: inserted in the needle or put in place of its letters, the season
// pack stays a season pack.
func computeCulture(t *testing.T) []rune {
	certified := map[rune]int{}
	for set := range cultureSets {
		rec := readCulture(t, set)
		for _, r := range cultureCandidates() {
			got, ok := rec[r]
			switch {
			case !ok:
				t.Errorf("%s: U+%04X was not asked; re-record", set, r)
			case printable(r):
				var want []byte
				for _, in := range cultureInstances(r) {
					want = append(want, "ft"[b2i(strings.Contains(asciiLower(in), cultureNeedle))])
				}
				if got != string(want) {
					t.Errorf("%s reads ASCII %q as %s, the ASCII compare as %s", set, r, got, want)
				}
			case got == "f":
				certified[r]++
			}
		}
	}
	var out []rune
	for _, r := range cultureCandidates() {
		if certified[r] == len(cultureSets) {
			out = append(out, r)
		}
	}
	return out
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func renderCulture(rs []rune) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by the episode package's TestCultureTable; DO NOT EDIT.\n\n")
	b.WriteString("// SPDX-License-Identifier: GPL-3.0-or-later\n// SPDX-FileCopyrightText: 2026 cplieger\n\n")
	b.WriteString("package episode\n\nvar cultureRanges = []runeRange{\n")
	for i := 0; i < len(rs); {
		j := i
		for j+1 < len(rs) && rs[j+1] == rs[j]+1 {
			j++
		}
		fmt.Fprintf(&b, "\t{0x%04X, 0x%04X},\n", rs[i], rs[j])
		i = j + 1
	}
	b.WriteString("}\n")
	return format.Source(b.Bytes())
}

// TestCultureTable regenerates culture_table.go from the recordings;
// -update rewrites it.
func TestCultureTable(t *testing.T) {
	got, err := renderCulture(computeCulture(t))
	if err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}
	if *update {
		if err := os.WriteFile("culture_table.go", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("culture_table.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("culture_table.go is stale: run go test -run TestCultureTable -update")
	}
}
