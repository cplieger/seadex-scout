package audit

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/align"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/release"
)

// TestReportJSONWireShapeKeys pins the report JSON's KEY SET, which no round-trip
// test can see: a renamed struct tag round-trips perfectly through Report while
// every external consumer of report-<stamp>.json breaks. A minimal row pins the
// omitempty half. "scope" is always present deliberately: it is the comparison
// the row's verdict was reached under, so a consumer that cannot read it has to
// re-derive align's dispatch, and it carries align.ScopeKind's own String()
// vocabulary rather than the iota. The "full" fixture is MAXIMAL rather than
// realistic, so it carries mutually exclusive facts.
func TestReportJSONWireShapeKeys(t *testing.T) {
	t.Run("maximal fixture", func(t *testing.T) {
		full := &Report{
			GeneratedAt: time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC),
			Totals:      map[string]int{string(verdictAlt): 1},
			Rows: []reportRow{{
				Title: "Frieren", Arr: "sonarr", ArrURL: "https://sonarr.example/series/frieren",
				SeaDexURL: "https://seadex.moe/154587/", Verdict: verdictAlt, Qualifier: QualifierMixed,
				MatchSource: "id", CurrentGroups: []string{"erai"}, AniListID: 154587, Season: 2,
				Scope:   align.ScopeSeason,
				Special: true, Incomplete: true, Approx: true, HiddenAnimeBytes: 3, HiddenAnimeBytesBest: 1,
				GroupsUnknown:    true,
				Withheld:         align.WithheldAniList,
				Unplaced:         align.NotPlaced.String(),
				Order:            library.Order{Type: "alternate", Name: "Book Order"},
				SeriesAniListIDs: []int{154587, 182255},
				CurrentRevision:  release.Revision{Version: 1, Marker: release.RevisionNone},
				BestRevision:     release.Revision{Version: 2, Marker: release.RevisionRepack},
				Releases: []rowRelease{{
					Tracker: "Nyaa", Group: "PMR", URL: "https://nyaa.si/view/1",
					Warnings: []string{"broken"}, Best: true, Filtered: true,
					Unobtainable: true, URLError: true, UnknownTracker: true,
				}},
			}},
			Incomplete: []incompleteEntry{{SeaDexURL: "https://seadex.moe/7/", AniListID: 7}},
		}

		data, err := renderJSON(full)
		if err != nil {
			t.Fatalf("renderJSON: %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("report json does not parse: %v", err)
		}
		wantReportKeys := []string{"generated_at", "incomplete_mappings", "items", "rows", "totals"}
		if keys := slices.Sorted(maps.Keys(decoded)); !slices.Equal(keys, wantReportKeys) {
			t.Errorf("report JSON keys = %v, want %v", keys, wantReportKeys)
		}
		items, _ := decoded["items"].(map[string]any)
		wantItemKeys := []string{"all_best", "all_best_or_alt", "anime", "with_entry"}
		if keys := slices.Sorted(maps.Keys(items)); !slices.Equal(keys, wantItemKeys) {
			t.Errorf("items JSON keys = %v, want %v", keys, wantItemKeys)
		}

		rows, _ := decoded["rows"].([]any)
		if len(rows) != 1 {
			t.Fatalf("rows = %v, want 1", decoded["rows"])
		}
		row, _ := rows[0].(map[string]any)
		wantRowKeys := []string{
			"al_id", "approx", "arr", "arr_url", "best_revision", "current_groups", "current_revision",
			"groups_unknown", "hidden_animebytes", "hidden_animebytes_best", "incomplete", "match_source",
			"order", "qualifier", "reason", "releases", "scope", "seadex_url", "season", "series_anilist_ids", "special", "title",
			"unplaced", "verdict",
		}
		if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, wantRowKeys) {
			t.Errorf("row JSON keys = %v, want %v", keys, wantRowKeys)
		}

		if got, want := row["reason"], "anilist"; got != want {
			t.Errorf("row reason = %v, want %q", got, want)
		}
		if ids, _ := row["series_anilist_ids"].([]any); len(ids) != 2 || ids[0] != 154587.0 || ids[1] != 182255.0 {
			t.Errorf("row series_anilist_ids = %v, want [154587 182255]", row["series_anilist_ids"])
		}
		order, _ := row["order"].(map[string]any)
		if keys := slices.Sorted(maps.Keys(order)); !slices.Equal(keys, []string{"name", "type"}) {
			t.Errorf("order JSON keys = %v, want [name type]", keys)
		}

		rels, _ := row["releases"].([]any)
		if len(rels) != 1 {
			t.Fatalf("releases = %v, want 1", row["releases"])
		}
		rel, _ := rels[0].(map[string]any)
		wantReleaseKeys := []string{
			"best", "filtered", "group", "tracker", "unknown_tracker", "unobtainable",
			"url", "url_error", "warnings",
		}
		if keys := slices.Sorted(maps.Keys(rel)); !slices.Equal(keys, wantReleaseKeys) {
			t.Errorf("release JSON keys = %v, want %v", keys, wantReleaseKeys)
		}

		inc, _ := decoded["incomplete_mappings"].([]any)
		if len(inc) != 1 {
			t.Fatalf("incomplete_mappings = %v, want 1", decoded["incomplete_mappings"])
		}
		incEntry, _ := inc[0].(map[string]any)
		wantIncompleteKeys := []string{"al_id", "seadex_url"}
		if keys := slices.Sorted(maps.Keys(incEntry)); !slices.Equal(keys, wantIncompleteKeys) {
			t.Errorf("incomplete_mapping JSON keys = %v, want %v", keys, wantIncompleteKeys)
		}
	})

	t.Run("minimal fixture", func(t *testing.T) {
		minimal := &Report{
			GeneratedAt: time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC),
			Totals:      map[string]int{},
			Rows: []reportRow{{
				Title: "Bare", Arr: "sonarr", SeaDexURL: "https://seadex.moe/1/",
				Verdict: VerdictNoFile, MatchSource: "id", AniListID: 1,
			}},
		}
		data, err := renderJSON(minimal)
		if err != nil {
			t.Fatalf("renderJSON(minimal): %v", err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("minimal report json does not parse: %v", err)
		}
		wantReportKeys := []string{"generated_at", "items", "rows", "totals"}
		if keys := slices.Sorted(maps.Keys(decoded)); !slices.Equal(keys, wantReportKeys) {
			t.Errorf("minimal report JSON keys = %v, want %v", keys, wantReportKeys)
		}

		rows, _ := decoded["rows"].([]any)
		if len(rows) != 1 {
			t.Fatalf("minimal rows = %v, want 1", decoded["rows"])
		}
		row, _ := rows[0].(map[string]any)
		wantRowKeys := []string{"al_id", "arr", "match_source", "scope", "seadex_url", "title", "verdict"}
		if keys := slices.Sorted(maps.Keys(row)); !slices.Equal(keys, wantRowKeys) {
			t.Errorf("minimal row JSON keys = %v, want %v", keys, wantRowKeys)
		}
	})
}
