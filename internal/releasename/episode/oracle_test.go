// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"bufio"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dlclark/regexp2/v2"
)

// oracleRow is one title as Sonarr's parse endpoint read it.
type oracleRow struct {
	cells map[string]string
	file  string
	line  int
}

// readOracle reads an oracle file: comment lines, then the column header,
// then one row per title, a title that starts with # included.
func readOracle(t *testing.T, set, file string) []oracleRow {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", set, file))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	var cols []string
	var rows []oracleRow
	line := 0
	for sc.Scan() {
		line++
		text := sc.Text()
		if cols == nil {
			if !strings.HasPrefix(text, "#") {
				cols = strings.Split(text, "\t")
			}
			continue
		}
		vals := strings.Split(text, "\t")
		if len(vals) != len(cols) {
			t.Fatalf("%s:%d: %d cells, want %d", file, line, len(vals), len(cols))
		}
		row := oracleRow{file: file, line: line, cells: map[string]string{}}
		for i, c := range cols {
			row.cells[c] = vals[i]
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

// difference is a row the set refuses on purpose, with its closed reason.
type difference struct {
	reason ReadReason
}

func readDifferences(t *testing.T, set string) map[string]difference {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", set, "differences.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]difference{}
	for i, l := range strings.Split(string(b), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		key, reason, ok := strings.Cut(l, "\t")
		if !ok {
			t.Fatalf("differences.tsv:%d: want <file>:<line>\\t<reason>", i+1)
		}
		switch reason {
		case "rune":
			out[key] = difference{reason: ReasonRune}
		case "utf8":
			out[key] = difference{reason: ReasonUTF8}
		default:
			t.Fatalf("differences.tsv:%d: reason %q is not rune or utf8", i+1, reason)
		}
	}
	return out
}

func expand(r Range) string {
	if !r.OK {
		return ""
	}
	parts := make([]string, 0, r.Last-r.First+1)
	for n := r.First; n <= r.Last; n++ {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, ",")
}

func decimals(ds []string) string {
	parts := make([]string, 0, len(ds))
	for _, d := range ds {
		r, ok := new(big.Rat).SetString(d)
		if !ok {
			return "bad " + d
		}
		parts = append(parts, strings.TrimSuffix(strings.TrimRight(r.FloatString(4), "0"), "."))
	}
	return strings.Join(parts, ",")
}

func chosen(r SetReading) (Reading, bool) {
	for _, rd := range r.Readings {
		if rd.Chosen {
			return rd, true
		}
	}
	return Reading{}, false
}

func boolCell(b bool) string { return strconv.FormatBool(b) }

// seasonNumber is v4's SeasonNumber from its one single-season range, or a
// cell no oracle row holds.
func seasonNumber(rs []Range) string {
	if len(rs) != 1 || !rs[0].OK || rs[0].First != rs[0].Last {
		return fmt.Sprintf("not one season: %v", rs)
	}
	return strconv.Itoa(rs[0].First)
}

// seasonNumbers is v5's SeasonNumbers as the oracle writes them.
func seasonNumbers(rs []Range) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		parts = append(parts, expand(r))
	}
	return strings.Join(parts, ",")
}

// oracleFields compares a chosen reading with the oracle row's fields: both
// lines' fields, then v4's SeasonNumber or v5's SeasonNumbers, IsSeasonTitle
// and IsSplitEpisode, which only the v5 recording holds.
func oracleFields(set Set, rd Reading) map[string]string {
	in := rd.Info
	out := map[string]string{
		"seriesTitle":                   rd.Title.Value,
		"episodeNumbers":                expand(in.Episodes),
		"absoluteEpisodeNumbers":        expand(in.Absolute),
		"specialAbsoluteEpisodeNumbers": decimals(in.SpecialAbsolute),
		"airDate":                       in.AirDate,
		"fullSeason":                    boolCell(in.FullSeason),
		"isPartialSeason":               boolCell(in.PartialSeason),
		"seasonPart":                    strconv.Itoa(in.SeasonPart),
		"isMultiSeason":                 boolCell(in.MultiSeason),
		"isSeasonExtra":                 boolCell(in.SeasonExtra),
		"special":                       boolCell(in.Special),
		"isMiniSeries":                  boolCell(in.MiniSeries),
		"isDaily":                       boolCell(in.Daily),
		"isAbsoluteNumbering":           boolCell(in.AbsoluteNumbers),
		"isPossibleSpecialEpisode":      boolCell(in.PossibleSpecial),
		"releaseHash":                   in.ReleaseHash.Value,
	}
	if set == SetSonarrV4 {
		out["seasonNumber"] = seasonNumber(in.Seasons)
	} else {
		out["seasonNumbers"] = seasonNumbers(in.Seasons)
		out["isSeasonTitle"] = boolCell(in.SeasonTitle)
		out["isSplitEpisode"] = boolCell(in.SplitEpisode)
	}
	return out
}

// TestOracleSonarrV4 and TestOracleSonarrV5 read every oracle title of their
// set, with no deadline, and require Sonarr's own answer, field by field. A
// row listed in the set's differences.tsv must be refused for its reason
// instead. With -v they log the p99 and the maximum time per name.
func TestOracleSonarrV4(t *testing.T) {
	// The oracle ran on 17 Dec 2026 at about 12:36 local time (UTC).
	testOracle(t, SetSonarrV4, time.Date(2026, 12, 17, 12, 36, 0, 0, time.Local))
}

func TestOracleSonarrV5(t *testing.T) {
	// The oracle ran on 17 Dec 2026 at about 17:46 local time (UTC).
	testOracle(t, SetSonarrV5, time.Date(2026, 12, 17, 17, 46, 0, 0, time.Local))
}

func testOracle(t *testing.T, set Set, recorded time.Time) {
	now = func() time.Time { return recorded }
	t.Cleanup(func() { now = time.Now })
	folder := set.String()
	diffs := readDifferences(t, folder)
	var rows []oracleRow
	for _, spec := range specs {
		if spec.set == folder {
			for _, f := range spec.oracle {
				rows = append(rows, readOracle(t, folder, f)...)
			}
		}
	}
	mismatched := 0
	took := make([]time.Duration, 0, len(rows))
	for _, row := range rows {
		key := fmt.Sprintf("%s:%d", row.file, row.line)
		title := row.cells["title"]
		start := time.Now()
		got := readSet(t.Context(), set, unbounded[set], title, 0)
		took = append(took, time.Since(start))
		if d, ok := diffs[key]; ok {
			if got.Outcome != OutcomeRefused || got.Refusal != d.reason {
				t.Errorf("%s %q: outcome %v %v, want refused %v", key, title, got.Outcome, got.Refusal, d.reason)
			}
			continue
		}
		if got.Outcome == OutcomeRefused {
			mismatched++
			t.Errorf("%s %q: refused %v", key, title, got.Refusal)
			continue
		}
		rd, ok := chosen(got)
		if row.cells["parsed"] != "true" {
			if ok {
				mismatched++
				t.Errorf("%s %q: chose rule line %d, Sonarr reads nothing", key, title, rd.Line)
			}
			continue
		}
		if !ok {
			mismatched++
			t.Errorf("%s %q: no reading, Sonarr reads %q", key, title, row.cells["seriesTitle"])
			continue
		}
		var diff []string
		for k, v := range oracleFields(set, rd) {
			if want, ok := row.cells[k]; !ok || want != v {
				diff = append(diff, fmt.Sprintf("%s=%q want %q", k, v, want))
			}
		}
		if diff != nil {
			mismatched++
			slices.Sort(diff)
			t.Errorf("%s %q (rule line %d): %s", key, title, rd.Line, strings.Join(diff, ", "))
		}
	}
	if mismatched > 0 {
		t.Logf("%d of %d rows differ", mismatched, len(rows))
	}
	slices.Sort(took)
	t.Logf("%d names: p99 %v, max %v", len(took), took[len(took)*99/100], took[len(took)-1])
}

// unbounded holds each set's port with no match timeout: run with no set
// budget, a read's verdict does not depend on the host's speed.
var unbounded = portsOf(regexp2.DefaultMatchTimeout)

// unboundedRules is set's compiled rules in unbounded.
func unboundedRules(set Set) *rules { return unbounded[set].(sonarr).compiled() }
