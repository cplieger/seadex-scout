package library

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/cplieger/seadex-scout/internal/release"
)

func placeholder(arr string, id int) Item {
	return Item{Arr: arr, ArrID: id, Failed: true}
}

// TestItemComparable pins the model's placeholder predicate, the one rule every
// consumer that partitions a snapshot routes through: a placeholder's file data
// is missing rather than empty, so it is not comparable, while an ordinary
// fileless item is (its no-file state is real).
func TestItemComparable(t *testing.T) {
	fileless := Item{Arr: ArrRadarr, ArrID: 1}
	if !fileless.Comparable() {
		t.Error("a genuinely fileless item must be comparable: its no-file state is real")
	}
	degraded := placeholder(ArrRadarr, 1)
	if degraded.Comparable() {
		t.Error("a placeholder must not be comparable: its file data is missing, not empty")
	}
}

func TestLegacyItemDecodesWithoutRevisions(t *testing.T) {
	var it Item
	if err := json.Unmarshal([]byte(`{"arr":"sonarr","arr_id":1,"title":"T","season_groups":{"1":["g"]},"groups":["g"],"has_file":true,"current":{"group":"G"}}`), &it); err != nil {
		t.Fatalf("decoding an item written before revisions existed: %v", err)
	}
	if it.SeasonRevisions != nil || it.Revisions != nil {
		t.Errorf("legacy item decoded revisions %+v / %+v, want both nil (every reading unknown)", it.SeasonRevisions, it.Revisions)
	}
	if !slices.Equal(it.Groups, []string{"g"}) || !slices.Equal(it.SeasonGroups[1], []string{"g"}) || it.Current.Group != "G" {
		t.Errorf("legacy item siblings = groups %v, season groups %v, current %q; want them intact", it.Groups, it.SeasonGroups, it.Current.Group)
	}
}

func TestItemRevisionsRoundTrip(t *testing.T) {
	repack := release.ArrRevision(3, true)
	in := Item{
		Arr: ArrSonarr, ArrID: 1, Title: "T",
		SeasonRevisions: map[int]map[string]release.Revision{0: {"udf": repack}},
		Revisions:       map[string]release.Revision{"udf": repack},
		Current:         release.Release{Group: "UDF", Revision: repack},
	}
	b, err := json.Marshal(&in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var out Item
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", b, err)
	}
	if out.SeasonRevisions[0]["udf"] != repack || out.Revisions["udf"] != repack || out.Current.Revision != repack {
		t.Errorf("round trip of %s = %+v / %+v / %+v, want %+v everywhere", b, out.SeasonRevisions, out.Revisions, out.Current.Revision, repack)
	}
}

func TestItemSpecialsRoundTripAndLegacyReadsUnknown(t *testing.T) {
	in := Item{Arr: ArrSonarr, ArrID: 1, Specials: map[int]ListedEpisode{
		9:  {Group: "mtbb", Revision: release.ArrRevision(2, false), HasFile: true},
		10: {},
	}}
	b, err := json.Marshal(&in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var out Item
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", b, err)
	}
	if !maps.Equal(out.Specials, in.Specials) {
		t.Errorf("round trip of %s = %+v, want %+v", b, out.Specials, in.Specials)
	}
	var legacy Item
	if err := json.Unmarshal([]byte(`{"arr":"sonarr","arr_id":1,"title":"T","season_groups":{"0":["g"]},"has_file":true,"current":{}}`), &legacy); err != nil {
		t.Fatalf("decoding an item written before season-0 episodes were read: %v", err)
	}
	if legacy.Specials != nil {
		t.Errorf("legacy item Specials = %+v, want nil (unknown)", legacy.Specials)
	}
}

// A series whose episode list names a season-0 file its file list lacks holds
// unknown specials though no season-0 group is known, and the
// state survives the persisted snapshot and counts as a change.
func TestItemSpecialsFileUnknownWithoutSeasonZeroGroup(t *testing.T) {
	in := Item{Arr: ArrSonarr, ArrID: 1, SeasonGroups: map[int][]string{1: {"g"}}, SpecialsFileUnknown: true}
	if !in.SpecialsUnknown() {
		t.Error("SpecialsUnknown() = false for SpecialsFileUnknown with no season-0 group, want true")
	}
	b, err := json.Marshal(&in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var out Item
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", b, err)
	}
	if !out.SpecialsUnknown() {
		t.Errorf("round trip of %s reads specials known, want unknown", b)
	}
	known := in
	known.SpecialsFileUnknown = false
	if known.SpecialsUnknown() {
		t.Error("SpecialsUnknown() = true for a series with no season-0 file, want false")
	}
}

// TestItemOrderSnapshotShape pins the persisted Order shape: a series in a
// non-aired order round-trips its Order, and an official series (Order nil)
// encodes byte-identically to the snapshot before Order existed (the expected
// bytes were recorded from that code).
func TestItemOrderSnapshotShape(t *testing.T) {
	t.Run("official series unchanged", func(t *testing.T) {
		it := Item{
			Arr: ArrSonarr, ArrID: 7, Title: "Code Geass", TvdbID: 79525, HasFile: true,
			SeasonGroups: map[int][]string{1: {"sam"}}, Groups: []string{"sam"},
		}
		b, err := json.Marshal(&it)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		const want = `{"season_groups":{"1":["sam"]},"arr":"sonarr","title":"Code Geass","groups":["sam"],"current":{},"arr_id":7,"tvdb_id":79525,"has_file":true}`
		if string(b) != want {
			t.Errorf("official item JSON = %s, want %s", b, want)
		}
	})
	t.Run("non-aired order round trip", func(t *testing.T) {
		in := Item{Arr: ArrSonarr, ArrID: 2189, Title: "Monogatari", Order: &Order{Type: "alternate", Name: "Book Order"}}
		b, err := json.Marshal(&in)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", b, err)
		}
		if got, want := string(raw["order"]), `{"type":"alternate","name":"Book Order"}`; got != want {
			t.Errorf("order member = %s, want %s", got, want)
		}
		var out Item
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", b, err)
		}
		if out.Order == nil || *out.Order != *in.Order {
			t.Errorf("round trip Order = %+v, want %+v", out.Order, in.Order)
		}
	})
	// arrapi reports an empty seasonType as sonarr.Order{}, "an unknown order,
	// never aired": it must survive a restart as an order, or the series would
	// compare in aired order after the snapshot reloads.
	t.Run("unknown order round trip", func(t *testing.T) {
		in := Item{Arr: ArrSonarr, ArrID: 2203, Title: "Unknown", Order: &Order{}}
		b, err := json.Marshal(&in)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", b, err)
		}
		if got, want := string(raw["order"]), `{"type":""}`; got != want {
			t.Errorf("order member = %s, want %s", got, want)
		}
		var out Item
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", b, err)
		}
		if out.Order == nil || *out.Order != (Order{}) {
			t.Errorf("round trip Order = %+v, want &Order{}", out.Order)
		}
	})
}

// TestItemAniListIDsSnapshotShape pins the persisted AniList ids
// (anilist_ids, omitted when empty, so a Sonarr 4 series' snapshot is
// unchanged, as TestItemOrderSnapshotShape's official case shows) and that a
// change to them reads as a change: they decide whether a season compares.
func TestItemAniListIDsSnapshotShape(t *testing.T) {
	in := Item{Arr: ArrSonarr, ArrID: 33, Title: "Code Geass", AniListIDs: []int{1575, 2904}}
	b, err := json.Marshal(&in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", b, err)
	}
	if got, want := string(raw["anilist_ids"]), `[1575,2904]`; got != want {
		t.Errorf("anilist_ids member = %s, want %s", got, want)
	}
	var out Item
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", b, err)
	}
	if !slices.Equal(out.AniListIDs, in.AniListIDs) {
		t.Errorf("round trip AniListIDs = %v, want %v", out.AniListIDs, in.AniListIDs)
	}
}
