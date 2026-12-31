package copyquery

import (
	"slices"
	"testing"

	"github.com/cplieger/go/httpwire"
)

// The need groups, one row per verdict and action pair.
func TestNeedGroups(t *testing.T) {
	cases := []struct {
		name, verdict, action string
		alt                   bool
		want                  string
	}{
		{"newer revision", "have_older_revision", "newer_revision", false, needUpgrade},
		{"better release", "have_unlisted", "better_release", false, needUpgrade},
		{"better release on an alt without alt", "have_alt", "better_release", false, ""},
		{"better release on an alt with alt", "have_alt", "better_release", true, needUpgrade},
		{"several groups", "have_unlisted", "mixed_group_manual", false, needManual},
		{"untagged", "unverified", "unverifiable", false, needManual},
		{"incomplete", "have_best", "incomplete", false, needMaybe},
		{"theoretical best", "have_unlisted", "theoretical_best", false, needMaybe},
		{"unobtainable", "have_unlisted", "none_unobtainable", false, needMaybe},
		{"unattributed", "unattributed", "none_not_judged", false, needMaybe},
		{"withheld", "withheld", "none_not_judged", false, needWithheld},
		{"at best", "have_best", "none_at_best", false, ""},
		{"filtered", "have_unlisted", "none_filtered", false, ""},
		{"no file", "no_file", "none_not_judged", false, ""},
		{"not on seadex", "not_on_seadex", "none_not_judged", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rows := []Row{{Arr: "sonarr", ALID: 1, Title: "A", Shape: "judged", Verdict: c.verdict, Action: c.action}}
			var got []string
			for _, g := range NeedGroups {
				if len(match(rows, &Query{Need: []string{g}, Alt: c.alt})) == 1 {
					got = append(got, g)
				}
			}
			var want []string
			if c.want != "" {
				want = []string{c.want}
			}
			if !slices.Equal(got, want) {
				t.Errorf("groups = %v, want %v", got, want)
			}
		})
	}
}

func TestTextMatch(t *testing.T) {
	r := Row{
		Arr: "sonarr", ALID: 154587, Title: "Sousou no Frieren", Shape: "judged", Verdict: "have_best", Action: "none_at_best",
		AltTitles: []string{"Frieren: Beyond Journey's End"}, Groups: []string{"SubsPlease"},
	}
	cases := []struct {
		name, q string
		want    bool
	}{
		{"title", "sousou", true},
		{"alternative title", "journey", true},
		{"group", "subsplease", true},
		{"anilist id", "154587", true},
		{"part of the anilist id", "1545", false},
		{"full width and case", "ＦＲＩＥＲＥＮ", true},
		{"surrounding space", "  frieren ", true},
		{"accents", "Frièren", true},
		{"words in another order", "frieren sousou", true},
		{"words in several fields", "sousou journey subsplease", true},
		{"one word that is nowhere", "sousou bebop", false},
		{"a phrase", `"no frieren"`, true},
		{"a phrase in another order", `"frieren sousou"`, false},
		{"signs alone", `""`, true},
		{"no match", "bebop", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := len(match([]Row{r}, &Query{Q: httpwire.Search(c.q)})) == 1; got != c.want {
				t.Errorf("q=%q matches = %v, want %v", c.q, got, c.want)
			}
		})
	}
}

func titlesOf(rows []Row) []string {
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = rows[i].Title
	}
	return out
}

// The Library's orders.
func TestOrders(t *testing.T) {
	judged := func(title, verdict, action string) Row {
		return Row{Arr: "sonarr", ALID: len(title), Title: title, Shape: "judged", Verdict: verdict, Action: action, StateSeq: 1}
	}
	t.Run("default is the verdict order then title", func(t *testing.T) {
		rows := []Row{
			judged("Best", "have_best", "none_at_best"),
			judged("Unlisted B", "have_unlisted", "better_release"),
			judged("Alt", "have_alt", "better_release"),
			judged("Unlisted A", "have_unlisted", "better_release"),
			judged("Gone", "not_on_seadex", "none_not_judged"),
		}
		want := []string{"Unlisted A", "Unlisted B", "Alt", "Best", "Gone"}
		if got := titlesOf(match(rows, &Query{})); !slices.Equal(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
	})
	t.Run("titles sort by number", func(t *testing.T) {
		rows := []Row{judged("Season 10", "have_best", "none_at_best"), judged("season 2", "have_best", "none_at_best")}
		if got := titlesOf(match(rows, &Query{})); !slices.Equal(got, []string{"season 2", "Season 10"}) {
			t.Errorf("order = %v", got)
		}
	})
	t.Run("need is new, then newer revision, then size change", func(t *testing.T) {
		newOne := judged("New", "have_unlisted", "better_release")
		newOne.StateSeq, newOne.LastChange = 9, "found"
		rev := judged("Revision", "have_older_revision", "newer_revision")
		big := judged("Big", "have_unlisted", "better_release")
		big.SizeDelta, big.SizeKnown = 40, true
		small := judged("Small", "have_unlisted", "better_release")
		small.SizeDelta, small.SizeKnown = 2, true
		unknown := judged("Unknown", "have_unlisted", "better_release")
		rows := []Row{unknown, small, big, rev, newOne}
		want := []string{"New", "Revision", "Big", "Small", "Unknown"}
		if got := titlesOf(match(rows, &Query{Need: []string{needUpgrade}, Mark: 5})); !slices.Equal(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
	})
	t.Run("an unknown size change comes last in either direction", func(t *testing.T) {
		big, small, unknown := judged("Big", "have_unlisted", "better_release"), judged("Small", "have_unlisted", "better_release"), judged("Unknown", "have_unlisted", "better_release")
		big.SizeDelta, big.SizeKnown = 40, true
		small.SizeDelta, small.SizeKnown = -2, true
		for desc, want := range map[bool][]string{false: {"Small", "Big", "Unknown"}, true: {"Big", "Small", "Unknown"}} {
			if got := titlesOf(match([]Row{unknown, big, small}, &Query{Sort: Sort{Column: "size", Desc: desc}})); !slices.Equal(got, want) {
				t.Errorf("descending %t = %v, want %v", desc, got, want)
			}
		}
	})
	t.Run("a descending column then title", func(t *testing.T) {
		a, b, c := judged("A", "have_best", "none_at_best"), judged("B", "have_best", "none_at_best"), judged("C", "have_best", "none_at_best")
		a.StateSeq, b.StateSeq, c.StateSeq = 3, 7, 7
		want := []string{"B", "C", "A"}
		if got := titlesOf(match([]Row{a, b, c}, &Query{Sort: Sort{Column: "change", Desc: true}})); !slices.Equal(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
	})
	t.Run("hidden copies list only under hidden", func(t *testing.T) {
		h := Row{Arr: "sonarr", ALID: 1, Title: "H", Shape: shapeHidden}
		j := judged("J", "have_best", "none_at_best")
		if got := titlesOf(match([]Row{h, j}, &Query{})); !slices.Equal(got, []string{"J"}) {
			t.Errorf("default = %v, want [J]", got)
		}
		if got := titlesOf(match([]Row{h, j}, &Query{Hidden: true})); !slices.Equal(got, []string{"H"}) {
			t.Errorf("hidden=1 = %v, want [H]", got)
		}
	})
}

// The state filters, each over the same four copies.
func TestStateFilters(t *testing.T) {
	base := func(alid int) Row {
		return Row{Arr: "radarr", ALID: alid, Title: string(rune('A' + alid)), Shape: "judged", Verdict: "have_unlisted", Action: "better_release", StateSeq: 4}
	}
	special, dismissed, ignored, saved := base(1), base(2), base(3), base(4)
	special.Special = true
	dismissed.Dismissed = true
	ignored.Ignored = true
	saved.StateSeq = 11
	rows := []Row{special, dismissed, ignored, saved}
	cases := []struct {
		name string
		q    Query
		want []int
	}{
		{"no filter lists held copies", Query{}, []int{1, 2, 3, 4}},
		{"special=1", Query{Special: triYes}, []int{1}},
		{"special=0", Query{Special: triNo}, []int{2, 3, 4}},
		{"dismissed=1", Query{Dismissed: true}, []int{2}},
		{"ignored=1", Query{Ignored: true}, []int{3}},
		{"changes", Query{Changes: 11, HasChanges: true}, []int{4}},
		{"changes with no copy", Query{Changes: 5, HasChanges: true}, nil},
		{"need drops held copies", Query{Need: []string{needUpgrade}}, []int{1, 4}},
		{"seen=changed above the mark", Query{Seen: seenChanged, Mark: 4}, []int{4}},
		{"seen group", Query{Seen: SeenGroups, SeenGroups: []string{"added"}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []int
			for _, r := range match(rows, &c.q) {
				got = append(got, r.ALID)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("Match = %v, want %v", got, c.want)
			}
		})
	}
}
