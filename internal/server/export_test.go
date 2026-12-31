package server

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// exportedCopies are one copy of each kind the tables word on their own, with titles and
// groups that try to be a formula, a cell, a link or a note of ours.
func exportedCopies(t *testing.T) *readsFixture {
	t.Helper()
	f := newReadsFixture(t)
	judged := func(alid int, title, verdict, action string, with func(*view.Judged)) (view.Key, *view.Copy) {
		c := &view.Copy{Shape: view.ShapeJudged, Title: title, Item: alid, Judged: view.Judged{
			Verdict: verdict, Action: action, MatchedBy: "mapping", Monitored: new(true), Scope: view.Scope{Kind: "season", Season: 2},
		}}
		with(&c.Judged)
		return view.Key{Arr: "sonarr", AniListID: alid}, c
	}
	f.write(t, func(tx *store.Tx) error {
		if err := f.rd.Inputs.ReplaceLibrary(tx, "sonarr", []library.Item{{
			Arr: "sonarr", ArrID: 1, Title: "=HYPERLINK(1)", AltTitles: []string{"Other"}, ArrURL: "https://sonarr.example/series/a_(b)|c",
		}}); err != nil {
			return err
		}
		put := func(k view.Key, c *view.Copy) {
			t.Helper()
			if _, err := f.rd.View.Put(tx, k, c, view.PutOptions{Now: readsT0}); err != nil {
				t.Fatal(err)
			}
		}
		put(judged(1, "=HYPERLINK(1)", "have_alt", "better_release", func(j *view.Judged) {
			j.Scope = view.Scope{
				Kind: "episodes", Episodes: []view.Episode{{Season: 1, Episode: 1}, {Season: 1, Episode: 2}, {Season: 2, Episode: 1}},
				Missing: []view.Episode{{Season: 1, Episode: 2}},
			}
			j.BySize, j.Approx, j.HiddenAnimeBytes = true, true, 2
			j.Holds.Groups = []string{"-A|B", "C;D"}
			j.Offers = []view.Offer{
				{Pos: 0, Group: "Cut", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Best: true, Notes: []wire.ReleaseNote{wire.NoteBroken, wire.NoteFiltered}},
				{Pos: 1, Group: "SEV, PMR (broken)", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Best: true},
				{Pos: 2, Group: "sev, pmr (BROKEN)", Tracker: "](https://evil.example)", URL: "https://nyaa.si/view/3", Best: true},
				{Pos: 3, Group: "Alt", Tracker: "Nyaa", URL: "https://nyaa.si/view/4"},
			}
		}))
		put(judged(2, "Older", "have_older_revision", "newer_revision", func(j *view.Judged) {
			j.Holds = view.Holds{Groups: []string{"Best"}, Revision: "v1", NewestRevision: "v2"}
			j.Offers = []view.Offer{{Group: "Best", Tracker: "Nyaa", URL: "https://nyaa.si/view/5", Best: true}}
			j.Finding, j.Headline = "f2", view.Headline{
				Release: "r5", Link: "https://nyaa.si/view/5", Tracker: "Nyaa", Group: "Best", Revision: "v2",
				Kind: "remux", Resolution: "1080p", DualAudio: true, Bytes: 24 << 30, CurrentBytes: 700 << 20,
			}
		}))
		put(judged(3, "Linked", "withheld", "none_not_judged", func(j *view.Judged) {
			j.Withheld, j.SeriesAniListIDs = "anilist", []int{8, 9}
		}))
		put(judged(4, "Not there", "not_on_seadex", "none_not_judged", func(j *view.Judged) { j.Scope = view.Scope{Kind: "series"} }))
		put(judged(6, "＝1+1;2", "unattributed", "none_not_judged", func(j *view.Judged) {
			j.Scope, j.Approx, j.Holds.Groups = view.Scope{Kind: "offered"}, true, []string{"A"}
		}))
		put(view.Key{Arr: "sonarr", AniListID: 5}, &view.Copy{Shape: view.ShapeHidden, Title: "Gone", Item: 5, HiddenReason: "specials_off"})
		return nil
	})
	return f
}

// fullCheckEnded stores a full check that ended an hour and a half before the fixture's now.
func fullCheckEnded(t *testing.T, f *readsFixture) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		rec := passes.Record{ID: 2, Kind: passes.KindFull, Started: readsT0.Add(-2 * time.Hour)}
		rec.At, rec.Result, rec.Compared = readsT0.Add(-90*time.Minute), passes.ResultOK, true
		_, err := f.rd.Runs.Finish(tx, &rec)
		return err
	})
}

// TestExportFilesTellWhatTheyRestOn: each file leads with the last full check that compared
// the library, the CSV in its name alone, and with what that one lacked. A whole one is named
// where its row is still there, and none is denied unless every row is.
func TestExportFilesTellWhatTheyRestOn(t *testing.T) {
	f := exportedCopies(t)
	type check struct {
		Ended   time.Time `json:"ended"`
		Outcome string    `json:"outcome"`
		Reasons []string  `json:"reasons"`
		Missing []string  `json:"missing"`
	}
	type about struct {
		LastCheck      *check    `json:"last_check"`
		LaterCheck     *check    `json:"later_check"`
		GeneratedAt    time.Time `json:"generated_at"`
		LastWholeCheck time.Time `json:"last_whole_check"`
	}
	want := func(when, name, says string, is about) {
		t.Helper()
		if got := f.get(t, "/api/library/export?format=csv", nil).Header().Get("Content-Disposition"); got != `attachment; filename="seadex-scout-library-2026-11-09T1200Z`+name+`.csv"` {
			t.Errorf("%s: the file is %s, want %q in its name", when, got, name)
		}
		body, _ := f.export(t, "format=json")
		var got about
		is.GeneratedAt = readsT0
		if err := json.Unmarshal(body, &got); err != nil || !reflect.DeepEqual(got, is) {
			t.Errorf("%s: the JSON says %+v, last %+v, later %+v, %v; want %+v, last %+v, later %+v", when, got, got.LastCheck, got.LaterCheck, err, is, is.LastCheck, is.LaterCheck)
		}
		if body, _ = f.export(t, "format=md"); !strings.HasPrefix(string(body), "# The library against SeaDex\n\nMade 2026-11-09 12:00 UTC. "+says+"\n\n") {
			t.Errorf("%s: md =\n%.400s\nwant %q", when, body, says)
		}
	}
	id := uint64(0)
	ended := func(ago time.Duration, fin passes.Finish) *check {
		at := readsT0.Add(-ago)
		f.write(t, func(tx *store.Tx) error {
			id++
			rec := passes.Record{ID: id, Kind: passes.KindFull, Started: at, Finish: fin}
			rec.At = at
			_, err := f.rd.Runs.Finish(tx, &rec)
			return err
		})
		out := &check{Ended: at, Outcome: string(fin.Result), Reasons: fin.Reasons}
		for _, m := range fin.Missing {
			out.Missing = append(out.Missing, string(m))
		}
		return out
	}
	partial := func(missing ...passes.Missing) passes.Finish {
		return passes.Finish{Result: passes.ResultDegraded, Compared: true, Reasons: []string{"partial-walk"}, Missing: missing}
	}
	want("before a check", "", "No whole check has ended yet.", about{})
	first := ended(3*time.Hour, passes.Finish{Result: passes.ResultFailed, Reasons: []string{"pass failed"}})
	want("after a first one that failed", "", "No whole check has ended yet. The last one failed at 2026-11-09 09:00 UTC.", about{LaterCheck: first})

	fullCheckEnded(t, f)
	id++
	whole := readsT0.Add(-90 * time.Minute)
	want("after a whole one", "-full-check-2026-11-09T1030Z", "The last full check ended 2026-11-09 10:30 UTC.",
		about{LastCheck: &check{Ended: whole, Outcome: "ok"}, LastWholeCheck: whole})

	last := ended(time.Hour, partial(passes.MissingTitle("sonarr", 7)))
	want("after one that lacked a title", "-full-check-2026-11-09T1100Z-partial",
		"The last full check ended 2026-11-09 11:00 UTC. It could not read 1 title of Sonarr, which stands as it was last read. The last whole one ended 2026-11-09 10:30 UTC.",
		about{LastCheck: last, LastWholeCheck: whole})

	last = ended(50*time.Minute, partial(passes.MissingTitle("sonarr", 7), passes.MissingSeaDex, passes.MissingTitle("sonarr", 8), passes.MissingTitle("radarr", 0), passes.MissingMap))
	lacked := "The last full check ended 2026-11-09 11:10 UTC. It could not read SeaDex, the ID map, 2 titles of Sonarr and any title of Radarr, which stand as they were last read. " +
		"The last whole one ended 2026-11-09 10:30 UTC."
	want("after one that lacked more", "-full-check-2026-11-09T1110Z-partial", lacked, about{LastCheck: last, LastWholeCheck: whole})

	ended(30*time.Minute, passes.Finish{Result: passes.ResultInterrupted})
	later := ended(20*time.Minute, passes.Finish{Result: passes.ResultDegraded, Reasons: []string{"walk-failed"}, Missing: []passes.Missing{passes.MissingLibrary("sonarr"), passes.MissingLibrary("radarr")}})
	want("after one that compared nothing", "-full-check-2026-11-09T1110Z-partial",
		lacked+" A later one ended 2026-11-09 11:40 UTC and compared nothing, because it could not read Sonarr and Radarr.",
		about{LastCheck: last, LaterCheck: later, LastWholeCheck: whole})
	later = ended(15*time.Minute, passes.Finish{Result: passes.ResultFailed, Reasons: []string{"pass failed"}})
	want("after one that failed", "-full-check-2026-11-09T1110Z-partial", lacked+" A later one failed at 2026-11-09 11:45 UTC.",
		about{LastCheck: last, LaterCheck: later, LastWholeCheck: whole})

	for i := range 100 {
		last = ended(10*time.Minute-time.Duration(i)*time.Second, partial(passes.MissingLibrary("sonarr")))
	}
	since := "The last full check ended 2026-11-09 11:51 UTC. It could not read Sonarr, which stands as it was last read."
	want("after a hundred more", "-full-check-2026-11-09T1151Z-partial", since+" The last whole one ended 2026-11-09 10:30 UTC.", about{LastCheck: last, LastWholeCheck: whole})
	forget := func(where string) {
		f.write(t, func(tx *store.Tx) error {
			_, err := tx.Exec("delete from runs where " + where)
			return err
		})
	}
	forget("id < 50")
	want("once the row of the whole one is gone", "-full-check-2026-11-09T1151Z-partial", since, about{LastCheck: last})
	forget("true")
	id = 200
	ended(time.Hour, passes.Finish{Result: passes.ResultCancelled})
	want("once every full check's row is gone", "", "When the last full check ended is not known any more.", about{})
}

func TestExportCSV(t *testing.T) {
	body, _ := exportedCopies(t).export(t, "format=csv&with_hidden=1&sort=title")
	recs := csvRecords(t, body)
	byID := map[string]map[string]string{}
	for _, r := range recs[1:] {
		row := map[string]string{}
		for i, v := range r {
			if v != "" {
				row[recs[0][i]] = v
			}
		}
		byID[row["al_id"]] = row
	}
	for id, want := range map[string]map[string]string{
		"1": {
			"al_id": "1", "arr": "sonarr", "title": "'=HYPERLINK(1)", "verdict": "have_alt", "action": "better_release", "monitored": "yes",
			"special": "no", "change": "added", "scope": "S01E01-E02, S02E01", "missing": "S01E02", "groups": "'-A|B; C,D",
			"seadex_best": "SEV, PMR (broken); Cut", "notes": "none; broken, filtered", "hidden_animebytes": "2", "matched_by": "mapping",
			"by_size": "yes", "approx": "yes", "arr_url": "https://sonarr.example/series/a_(b)|c", "seadex_url": "https://seadex.moe/1/",
			"release_urls": "https://nyaa.si/view/2 https://nyaa.si/view/3",
		},
		"3": {
			"al_id": "3", "arr": "sonarr", "title": "Linked", "verdict": "withheld", "action": "none_not_judged", "monitored": "yes", "special": "no",
			"change": "added", "scope": "S2", "matched_by": "mapping", "by_size": "no", "approx": "no", "reason": "anilist", "seadex_url": "https://seadex.moe/3/",
		},
		"5": {
			"al_id": "5", "arr": "sonarr", "title": "Gone", "hidden_reason": "specials_off", "special": "yes", "change": "added", "by_size": "no", "approx": "no",
			"seadex_url": "https://seadex.moe/5/",
		},
	} {
		if !maps.Equal(byID[id], want) {
			t.Errorf("row %s =\n%v\nwant\n%v", id, byID[id], want)
		}
	}
	if six := byID["6"]; six["title"] != "'＝1+1,2" || six["scope"] != "offered" || six["approx"] != "yes" {
		t.Errorf("row 6 = %v, want a title no spreadsheet runs or splits, the scope's code and approx", six)
	}
	if two := byID["2"]; two["revision"] != "v1" || two["newest_revision"] != "v2" || two["seadex_best"] != "Best" || two["notes"] != "" {
		t.Errorf("row 2 = %v, want v1, v2 and a best one without a note", two)
	}
	want := map[string]string{
		"group": "Best", "tracker": "Nyaa", "url": "https://nyaa.si/view/5", "revision": "v2", "kind": "remux", "resolution": "1080p",
		"dual_audio": "yes", "bytes": "25769803776", "current_bytes": "734003200",
	}
	for column, value := range want {
		if got := byID["2"]["upgrade_"+column]; got != value {
			t.Errorf("upgrade_%s = %q, want %q", column, got, value)
		}
	}
}

func TestExportMarkdown(t *testing.T) {
	f := exportedCopies(t)
	body, _ := f.export(t, "format=md&with_hidden=1&sort=title")
	if !strings.HasPrefix(string(body), "# The library against SeaDex\n\nMade 2026-11-09 12:00 UTC. No whole check has ended yet.\n") {
		t.Errorf("md before a full check =\n%.200s", body)
	}
	fullCheckEnded(t, f)
	body, _ = f.export(t, "format=md&with_hidden=1&sort=title")
	const head = "| Title | Scope | Your group | SeaDex best | Notes | Links |\n| --- | --- | --- | --- | --- | --- |\n"
	want := "# The library against SeaDex\n\nMade 2026-11-09 12:00 UTC. The last full check ended 2026-11-09 10:30 UTC.\n\n" +
		"| Judgement | Copies |\n| --- | --- |\n| Not a SeaDex release | 0 |\n| On a SeaDex alt | 1 |\n| Older revision of the best | 1 |\n" +
		"| Cannot verify | 0 |\n| Not placed on episodes | 1 |\n| Withheld | 1 |\n| Not downloaded | 0 |\n| On the SeaDex best | 0 |\n| Not on SeaDex | 1 |\n| Hidden | 1 |\n\n" +
		"## On a SeaDex alt (1)\n\nSeaDex lists your release as an alternative and recommends another one.\n\n" + head +
		"| =HYPERLINK(1) | S01E01-E02, S02E01 (missing S01E02, approx, by file size) | -A&#124;B, C;D | " +
		"SEV&#44; PMR &#40;broken&#41;, Cut (2 best hidden: animebytes) | -; broken, filtered | " +
		"[sonarr](https://sonarr.example/series/a_%28b%29%7Cc) · [seadex](https://seadex.moe/1/) · [Nyaa](https://nyaa.si/view/2) · " +
		"[&#93;(https://evil.example)](https://nyaa.si/view/3) |\n\n" +
		"## Older revision of the best (1)\n\n" + markdownSays[wire.VerdictHaveOlderRevision] + "\n\n" + head +
		"| Older | S2 (revision v1, SeaDex v2) | Best | Best (24 GB for 700 MB) | - | [seadex](https://seadex.moe/2/) · [Nyaa](https://nyaa.si/view/5) |\n\n" +
		"## Not placed on episodes (1)\n\n" + markdownSays[wire.VerdictUnattributed] + "\n\n" + head +
		"| ＝1+1;2 | Among the specials (approx) | A | - | - | [seadex](https://seadex.moe/6/) |\n\n" +
		"## Withheld (1)\n\n" + markdownSays[wire.VerdictWithheld] + "\n\n" + head +
		"| Linked | S2 | - | - | Sonarr links this series to AniList 8, 9, not to this entry's 3, so it is not compared. | [seadex](https://seadex.moe/3/) |\n\n" +
		"## Not on SeaDex (1)\n\n" + markdownSays[wire.VerdictNotOnSeaDex] + "\n\n" + head + "| Not there | Whole series | - | - | - | - |\n\n" +
		"## Hidden (1)\n\nLeft out of the comparison. The notes say why.\n\n" + head + "| Gone | - | - | - | hidden: specials off | [seadex](https://seadex.moe/5/) |\n\n" + markdownKey
	if got := string(body); got != want {
		t.Errorf("md =\n%s\nwant\n%s", got, want)
	}
	for _, v := range wire.Verdict("").Values() {
		if markdownSays[wire.Verdict(v)] == "" {
			t.Errorf("nothing says what %s means", v)
		}
	}
	for _, note := range wire.ReleaseNote("").Values() {
		if word := "`" + wire.ReleaseNote(note).Label() + "`"; !strings.Contains(markdownKey, word) {
			t.Errorf("the key does not explain %s", word)
		}
	}
}

// TestExportJSONIsTheLibrarysAnswer: a row is what GET /api/library answers for the copy,
// less what only an open page needs.
func TestExportJSONIsTheLibrarysAnswer(t *testing.T) {
	f := exportedCopies(t)
	body, _ := f.export(t, "format=json&sort=title")
	var file struct {
		Copies []map[string]any `json:"copies"`
		Schema int              `json:"schema_version"`
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &file); err != nil || file.Schema != 2 || len(file.Copies) != 5 {
		t.Fatalf("the file: %v, schema %d, %d copies; want schema 2 and 5 copies", err, file.Schema, len(file.Copies))
	}
	if err := json.Unmarshal(f.get(t, "/api/library?sort=title", nil).Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	for i, want := range page.Items {
		for _, k := range []string{"id", "state_seq", "version", "new"} {
			if _, ok := want[k]; !ok {
				t.Errorf("GET /api/library has no %q to leave out", k)
			}
			delete(want, k)
		}
		got := file.Copies[i]
		added := []any{got["arr_url"], got["seadex_url"], got["special"]}
		delete(got, "arr_url")
		delete(got, "seadex_url")
		delete(got, "special")
		if a, b := asText(t, got), asText(t, want); a != b {
			t.Errorf("copy %d in the file =\n%s\nin the list\n%s", i, a, b)
		}
		if got["al_id"] == 1.0 && !slices.Equal(added, []any{"https://sonarr.example/series/a_(b)|c", "https://seadex.moe/1/", false}) {
			t.Errorf("copy 1's pages and special = %v", added)
		}
	}
}

func asText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
