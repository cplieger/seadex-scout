// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/releasename/episode/internal/cslex"
	"github.com/cplieger/seadex-scout/internal/releasename/episode/internal/extract"
	"github.com/dlclark/regexp2/v2"
)

var update = flag.Bool("update", false, "rewrite the generated tables from testdata")

// tableSpec says which donor declaration fills which table field.
type tableSpec struct {
	tbl    *table
	set    string // testdata folder
	goFile string
	goVar  string
	goSet  string // the Set constant the table names
	header []string
	oracle []string // the set's oracle files in its testdata folder
	fields []extract.Field
}

// sonarrFields are the table fields both lines fill, where v4 declares them.
var sonarrFields = []extract.Field{
	{Go: "preSubstitution", File: "Parser.cs", Decl: "PreSubstitutionRegex", Shape: extract.Many},
	{Go: "reportTitle", File: "Parser.cs", Decl: "ReportTitleRegex", Shape: extract.ManyMarked},
	{Go: "rejectHashed", File: "Parser.cs", Decl: "RejectHashedReleasesRegexes", Shape: extract.Many},
	{Go: "seasonFolder", File: "Parser.cs", Decl: "SeasonFolderRegexes", Shape: extract.Many},
	{Go: "reversedTitle", File: "Parser.cs", Decl: "ReversedTitleRegex", Shape: extract.One},
	{Go: "normalize", File: "Parser.cs", Decl: "NormalizeRegex", Shape: extract.One},
	{Go: "percent", File: "Parser.cs", Decl: "PercentRegex", Shape: extract.One},
	{Go: "fileExtension", File: "Parser.cs", Decl: "FileExtensionRegex", Shape: extract.One},
	{Go: "simpleTitle", File: "Parser.cs", Decl: "SimpleTitleRegex", Shape: extract.One},
	{Go: "websitePrefix", File: "Parser.cs", Decl: "WebsitePrefixRegex", Shape: extract.One},
	{Go: "websitePostfix", File: "Parser.cs", Decl: "WebsitePostfixRegex", Shape: extract.One},
	{Go: "sixDigitAirDate", File: "Parser.cs", Decl: "SixDigitAirDateRegex", Shape: extract.One},
	{Go: "cleanTorrentSuffix", File: "Parser.cs", Decl: "CleanTorrentSuffixRegex", Shape: extract.One},
	{Go: "cleanQualityBrackets", File: "Parser.cs", Decl: "CleanQualityBracketsRegex", Shape: extract.One},
	{Go: "yearInTitle", File: "Parser.cs", Decl: "YearInTitleRegex", Shape: extract.One},
	{Go: "requestInfo", File: "Parser.cs", Decl: "RequestInfoRegex", Shape: extract.One},
	{Go: "numbers", File: "Parser.cs", Decl: "Numbers", Shape: extract.Strings},
	{Go: "qualityVersion", File: "QualityParser.cs", Decl: "VersionRegex", Shape: extract.One},
	{Go: "qualityRawHD", File: "QualityParser.cs", Decl: "RawHDRegex", Shape: extract.One},
	{Go: "qualitySource", File: "QualityParser.cs", Decl: "SourceRegex", Shape: extract.One},
	{Go: "qualityResolution", File: "QualityParser.cs", Decl: "ResolutionRegex", Shape: extract.One},
	{Go: "qualityAltResolution", File: "QualityParser.cs", Decl: "AlternativeResolutionRegex", Shape: extract.One},
	{Go: "qualityCodec", File: "QualityParser.cs", Decl: "CodecRegex", Shape: extract.One},
	{Go: "qualityOtherSource", File: "QualityParser.cs", Decl: "OtherSourceRegex", Shape: extract.One},
	{Go: "qualityAnimeBluray", File: "QualityParser.cs", Decl: "AnimeBlurayRegex", Shape: extract.One},
	{Go: "qualityAnimeWebDL", File: "QualityParser.cs", Decl: "AnimeWebDlRegex", Shape: extract.One},
	{Go: "qualityRemux", File: "QualityParser.cs", Decl: "RemuxRegex", Shape: extract.One},
	{Go: "mediaExtensions", File: "MediaFileExtensions.cs", Decl: "FileExtensions", Shape: extract.Strings},
}

// lineSpec is what one Sonarr line's table spec takes.
type lineSpec struct {
	tbl     *table
	moved   map[string]string // declaration -> the file it moved to
	line    string            // v4, v5
	licence []string          // the header's SPDX lines
	files   []string          // the header lines naming the donor files
	own     []extract.Field   // the fields only this line fills
}

// donorOwners are the namespace and type that declare each donor file's
// read fields, the same on both lines.
var donorOwners = map[string]string{
	"Parser.cs":                               "NzbDrone.Core.Parser.Parser",
	"ParserCommon.cs":                         "NzbDrone.Core.Parser.ParserCommon",
	"QualityParser.cs":                        "NzbDrone.Core.Parser.QualityParser",
	"FileExtensions.cs":                       "NzbDrone.Core.MediaFiles.FileExtensions",
	"MediaFileExtensions.cs":                  "NzbDrone.Core.MediaFiles.MediaFileExtensions",
	"AdditionalDiacriticsProvider.cs":         "NzbDrone.Common.Globalization.AdditionalDiacriticsProvider",
	"diacritical/DefaultDiacriticProvider.cs": "Diacritical.DefaultDiacriticProvider",
}

// sonarrSpec is a line's spec: its header (the licence lines, then the lines
// naming its donor files and the dated notice of the marked copies), its
// fields where it declares them, then the fields only it fills, each owned
// as donorOwners says for its file.
func sonarrSpec(l lineSpec) tableSpec {
	fields := slices.Concat(sonarrFields, l.own)
	for i := range fields {
		if f, ok := l.moved[fields[i].Decl]; ok {
			fields[i].File = f
		}
		fields[i].Owner = donorOwners[fields[i].File]
	}
	return tableSpec{
		tbl:    l.tbl,
		set:    "sonarr-" + l.line,
		goFile: "sonarr_" + l.line + "_rules.go",
		goVar:  "sonarr" + strings.ToUpper(l.line) + "Table",
		goSet:  "SetSonarr" + strings.ToUpper(l.line),
		header: slices.Concat(l.licence, []string{
			"",
			"The patterns, replacement templates and fixed arrays below are copied as",
		}, l.files, []string{
			"by the extraction in internal/extract. Modified by cplieger on 18 Dec 2026:",
			"each report pattern also has a marked copy, which wraps the marker slots of",
			"testdata/markers.txt as groups _m<N>.",
		}),
		oracle: []string{"sonarr-" + l.line + ".tsv", "sonarr2-" + l.line + ".tsv"},
		fields: fields,
	}
}

var specs = []tableSpec{
	sonarrSpec(lineSpec{tbl: &sonarrV4Table, line: "v4", licence: []string{
		"SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only",
		"SPDX-FileCopyrightText: 2026 cplieger",
		"SPDX-FileCopyrightText: Sonarr contributors",
	}, files: []string{
		"written from Sonarr's Parser.cs, QualityParser.cs and MediaFileExtensions.cs",
		"(testdata/sonarr-v4, manifest.json)",
	}}),
	sonarrSpec(lineSpec{tbl: &sonarrV5Table, line: "v5", licence: []string{
		"SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only AND MIT",
		"SPDX-FileCopyrightText: 2026 cplieger",
		"SPDX-FileCopyrightText: Sonarr contributors",
		"SPDX-FileCopyrightText: 2019 Anthony Halliday",
	}, files: []string{
		"written from Sonarr's Parser.cs, ParserCommon.cs, FileExtensions.cs,",
		"QualityParser.cs, MediaFileExtensions.cs and AdditionalDiacriticsProvider.cs",
		"(testdata/sonarr-v5, manifest.json) and Diacritical.Net's",
		"DefaultDiacriticProvider.cs (testdata/sonarr-v5/diacritical, manifest.json, MIT)",
	}, moved: map[string]string{
		"PreSubstitutionRegex":    "ParserCommon.cs",
		"WebsitePrefixRegex":      "ParserCommon.cs",
		"WebsitePostfixRegex":     "ParserCommon.cs",
		"CleanTorrentSuffixRegex": "ParserCommon.cs",
		"FileExtensionRegex":      "FileExtensions.cs",
	}, own: []extract.Field{
		{Go: "shortMonths", File: "Parser.cs", Decl: "ShortMonths", Shape: extract.IntMap},
		{Go: "animeSpecialMarker", File: "Parser.cs", Decl: "AnimeSpecialMarkerRegex", Shape: extract.One},
		{Go: "animeSeasonReleaseMetadata", File: "Parser.cs", Decl: "AnimeSeasonReleaseMetadataRegex", Shape: extract.One},
		{Go: "duplicateSpaces", File: "Parser.cs", Decl: "DuplicateSpacesRegex", Shape: extract.One},
		{Go: "diacritics", File: "diacritical/DefaultDiacriticProvider.cs", Decl: "Provide", Shape: extract.RuneMap},
		{Go: "additionalDiacritics", File: "AdditionalDiacriticsProvider.cs", Decl: "Provide", Shape: extract.RuneMap},
	}}),
}

// manifest records each donor file of a folder at its repository's commit.
// A dependency's folder beneath a set's donors also names the package and
// version a project file of the set references.
type manifest struct {
	Files      map[string]manifestFile `json:"files"`
	Commit     string                  `json:"commit"`
	Repository string                  `json:"repository"`
	Package    string                  `json:"package"`
	Version    string                  `json:"version"`
}

type manifestFile struct {
	Path   string `json:"path"`   // the file's path in the repository
	SHA256 string `json:"sha256"` // of the copy here, line endings normalized to LF
}

// readManifest reads the manifest of a donor folder under testdata.
func readManifest(t *testing.T, folder string) manifest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// numberGroups are the numeric groups whose marker slots the tables carry.
func numberGroups() []string {
	var out []string
	for _, gc := range groupCaptures {
		if gc.number {
			out = append(out, gc.name)
		}
	}
	return out
}

// readMarkers reads testdata/markers.txt, the report patterns of every set
// with their marker slots.
func readMarkers(t *testing.T) map[string]string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("testdata", "markers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := extract.ParseMarkers(src)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestRuleTables regenerates each set's table from its donor files and the
// markers file and fails on any byte difference; go test -run TestRuleTables
// -update rewrites it. Every markers entry must be some set's report pattern.
func TestRuleTables(t *testing.T) {
	markers := readMarkers(t)
	used := map[string]bool{}
	for _, spec := range specs {
		t.Run(spec.set, func(t *testing.T) {
			m := readManifest(t, spec.set)
			decls := map[string]map[string]extract.Decl{}
			for _, f := range spec.fields {
				if decls[f.File] != nil {
					continue
				}
				src, err := os.ReadFile(filepath.Join("testdata", spec.set, f.File))
				if err != nil {
					t.Fatal(err)
				}
				if decls[f.File], err = extract.Parse(src); err != nil {
					t.Fatalf("%s: %v", f.File, err)
				}
			}
			for _, r := range decls["Parser.cs"][donorOwners["Parser.cs"]+".ReportTitleRegex"].Regexes {
				used[r.Pattern] = true
			}
			got, err := extract.Render(&extract.Table{
				Var: spec.goVar, Set: spec.goSet, Commit: m.Commit, Header: spec.header, Fields: spec.fields, Decls: decls,
				Markers: markers, Numbers: numberGroups(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if *update {
				if err := os.WriteFile(spec.goFile, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(spec.goFile)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s is stale: run go test -run TestRuleTables -update", spec.goFile)
			}
		})
	}
	for plain := range markers {
		if !used[plain] {
			t.Errorf("markers.txt annotates a pattern no set has: %s", plain)
		}
	}
}

// TestDonorManifest fails when a donor file changes or appears without its
// manifest line, so a donor change is never taken without regenerating the
// table and re-reading the port. Each folder of a set's donors (Sonarr's, and
// a dependency's beneath them) has its own manifest.
func TestDonorManifest(t *testing.T) {
	for _, spec := range specs {
		err := filepath.WalkDir(filepath.Join("testdata", spec.set), func(path string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() {
				folder, _ := filepath.Rel("testdata", path)
				checkManifest(t, filepath.ToSlash(folder))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// checkManifest checks one donor folder: its commit, its repository, and
// that it lists exactly the folder's donor files with their sha256, each at
// a repository path that names it.
func checkManifest(t *testing.T, folder string) {
	t.Helper()
	m := readManifest(t, folder)
	if len(m.Commit) != 40 || !strings.HasPrefix(m.Repository, "https://github.com/") {
		t.Errorf("%s: commit %q repository %q, want a full SHA of a GitHub repository", folder, m.Commit, m.Repository)
	}
	entries, err := os.ReadDir(filepath.Join("testdata", folder))
	if err != nil {
		t.Fatal(err)
	}
	var donors []string
	for _, e := range entries {
		if n := e.Name(); strings.HasSuffix(n, ".cs") || strings.HasSuffix(n, ".csproj") || n == "LICENSE.md" || n == "LICENSE" {
			donors = append(donors, n)
		}
	}
	listed := slices.Sorted(maps.Keys(m.Files))
	slices.Sort(donors)
	if !slices.Equal(donors, listed) {
		t.Errorf("%s: donor files %v, manifest lists %v", folder, donors, listed)
	}
	for n, f := range m.Files {
		if path.Base(f.Path) != n {
			t.Errorf("%s/%s: manifest path %q names another file", folder, n, f.Path)
		}
		b, err := os.ReadFile(filepath.Join("testdata", folder, n))
		if err != nil {
			t.Errorf("%s: %v", folder, err)
			continue
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != f.SHA256 {
			t.Errorf("%s/%s: sha256 %s, manifest %s", folder, n, got, f.SHA256)
		}
	}
}

// TestDependencyVersions holds each dependency folder beneath a set's donors
// to the package version the set's project files reference, so a project
// file copied at a new version cannot land beside the old package's files.
func TestDependencyVersions(t *testing.T) {
	reference := regexp.MustCompile(`<PackageReference Include="([^"]+)" Version="([^"]+)" />`)
	for _, spec := range specs {
		entries, err := os.ReadDir(filepath.Join("testdata", spec.set))
		if err != nil {
			t.Fatal(err)
		}
		versions := map[string]string{}
		var deps []string
		for _, e := range entries {
			switch {
			case e.IsDir():
				deps = append(deps, e.Name())
			case strings.HasSuffix(e.Name(), ".csproj"):
				b, err := os.ReadFile(filepath.Join("testdata", spec.set, e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				for _, m := range reference.FindAllStringSubmatch(string(b), -1) {
					versions[m[1]] = m[2]
				}
			}
		}
		for _, dep := range deps {
			m := readManifest(t, spec.set+"/"+dep)
			if v, ok := versions[m.Package]; !ok || v != m.Version {
				t.Errorf("%s/%s: package %q version %q, the set's project files reference %q", spec.set, dep, m.Package, m.Version, v)
			}
		}
	}
}

// TestSeasonTitleLine: seasonTitleLine is the line of v5's Parser.cs that
// declares ParseSeasonTitle.
func TestSeasonTitleLine(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "sonarr-v5", "Parser.cs"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	if seasonTitleLine > len(lines) || !strings.Contains(lines[seasonTitleLine-1], "public static ParsedEpisodeInfo ParseSeasonTitle(") {
		t.Errorf("Parser.cs line %d does not declare ParseSeasonTitle", seasonTitleLine)
	}
}

// tablePatterns is every pattern of one table; a field its line's donors do
// not declare is empty and left out.
func tablePatterns(tbl *table) []pattern {
	return slices.DeleteFunc(slices.Concat(tbl.preSubstitution, tbl.reportTitle, tbl.rejectHashed, tbl.seasonFolder, []pattern{
		tbl.reversedTitle, tbl.normalize, tbl.percent, tbl.fileExtension, tbl.simpleTitle,
		tbl.websitePrefix, tbl.websitePostfix, tbl.sixDigitAirDate, tbl.cleanTorrentSuffix,
		tbl.cleanQualityBrackets, tbl.yearInTitle, tbl.requestInfo, tbl.qualityVersion,
		tbl.qualityRawHD, tbl.qualitySource, tbl.qualityResolution, tbl.qualityAltResolution,
		tbl.qualityCodec, tbl.qualityOtherSource, tbl.qualityAnimeBluray, tbl.qualityAnimeWebDL,
		tbl.qualityRemux, tbl.animeSpecialMarker, tbl.animeSeasonReleaseMetadata, tbl.duplicateSpaces,
	}), func(p pattern) bool { return p.expr == "" })
}

// allPatterns is every pattern of every set.
func allPatterns() []pattern {
	var out []pattern
	for _, spec := range specs {
		out = append(out, tablePatterns(spec.tbl)...)
	}
	return out
}

// TestTablesCompile compiles every pattern and template of every set, so a
// template naming a group its pattern lacks fails here and not at a read.
func TestTablesCompile(t *testing.T) {
	for _, spec := range specs {
		ps := tablePatterns(spec.tbl)
		for i := range ps {
			if _, err := compile(&ps[i], matchTimeout); err != nil {
				t.Errorf("%s: %v", spec.set, err)
			}
		}
	}
}

// unreportedGroups are groups a set's rules hold that are no fact: sep is the
// date separator a backreference repeats.
var unreportedGroups = map[string]bool{"sep": true}

// TestReportedGroups pins that every named group in a set's rules is either
// a Capture or listed as unreported.
func TestReportedGroups(t *testing.T) {
	known := map[string]bool{}
	for _, gc := range groupCaptures {
		known[gc.name] = true
	}
	for _, spec := range specs {
		for _, p := range spec.tbl.reportTitle {
			r := mustCompile(&pattern{expr: p.expr, opts: p.opts}, matchTimeout)
			for _, name := range r.re.GetGroupNames() {
				if name == "" || (name[0] >= '0' && name[0] <= '9') {
					continue
				}
				if !known[name] && !unreportedGroups[name] {
					t.Errorf("%s line %d: group %q is neither a Capture nor unreported", spec.set, p.line, name)
				}
			}
		}
	}
}

// TestProductionTimeouts: every pattern a port runs is compiled with
// matchTimeout; a nil one is a regex the port's line does not run.
func TestProductionTimeouts(t *testing.T) {
	var check func(what string, v reflect.Value)
	check = func(what string, v reflect.Value) {
		switch {
		case v.Type() == reflect.TypeFor[*regex]():
			if v.IsNil() {
				return
			}
			re := v.Elem()
			if got := time.Duration(re.FieldByName("re").Elem().FieldByName("MatchTimeout").Int()); got != matchTimeout {
				t.Errorf("%s (line %d): timeout %v, want %v", what, re.FieldByName("line").Int(), got, matchTimeout)
			}
		case v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[*regex]():
			for i := range v.Len() {
				check(fmt.Sprintf("%s[%d]", what, i), v.Index(i))
			}
		case v.Kind() == reflect.Struct:
			for i := range v.NumField() {
				check(what+"."+v.Type().Field(i).Name, v.Field(i))
			}
		}
	}
	for set, p := range ports {
		check(set.String(), reflect.ValueOf(p.(sonarr).compiled()).Elem())
	}
}

// TestParseTemplate: a $N reference is the whole digit run, as in .NET; a
// group the pattern lacks is refused.
func TestParseTemplate(t *testing.T) {
	re := regexp2.MustCompile(`(x)`, regexp2.None)
	if got, err := parseTemplate(re, "a$1$$b"); err != nil || len(got) != 3 || got[1].group != 1 || string(got[2].lit) != "$b" {
		t.Errorf("a$1$$b: %+v, %v", got, err)
	}
	for _, tmpl := range []string{"$10", "$2", "${y}"} {
		if _, err := parseTemplate(re, tmpl); err == nil {
			t.Errorf("%s: accepted", tmpl)
		}
	}
}

// TestDonorOperatorsEndAtTheirBlocks: Sonarr's Quality.cs writes a block
// bodied operator == and then operator != on both lines, and the member walk
// ends each at its own block, so neither the second operator nor the
// property after it is read as part of the first.
func TestDonorOperatorsEndAtTheirBlocks(t *testing.T) {
	for _, set := range []string{"sonarr-v4", "sonarr-v5"} {
		t.Run(set, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("testdata", set, "Quality.cs"))
			if err != nil {
				t.Fatal(err)
			}
			s, err := cslex.Lex(src)
			if err != nil {
				t.Fatal(err)
			}
			code, err := s.Code()
			if err != nil {
				t.Fatal(err)
			}
			members, err := cslex.Members(code)
			if err != nil {
				t.Fatal(err)
			}
			var heads []string
			for _, m := range members {
				if m.Owner == "NzbDrone.Core.Qualities.Quality" {
					var b strings.Builder
					for _, tok := range code[m.Head:m.End] {
						b.WriteString(tok.Text)
					}
					heads = append(heads, b.String())
				}
			}
			want := []string{"publicstaticbooloperator==(Qualityleft,Qualityright)", "publicstaticbooloperator!=(Qualityleft,Qualityright)", "publicstaticQualityUnknown"}
			at := slices.Index(heads, want[0])
			if at < 0 || at+len(want) > len(heads) || !slices.Equal(heads[at:at+len(want)], want) {
				t.Errorf("members from operator ==: %q, want %q", heads[max(at, 0):min(max(at, 0)+len(want), len(heads))], want)
			}
		})
	}
}
