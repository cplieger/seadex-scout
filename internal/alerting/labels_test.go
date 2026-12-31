package alerting

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func values(r *Release) []string {
	l := r.labels(r.Finding())
	return l.values()
}

func fullRelease() Release {
	return Release{
		Class:            betterRelease,
		AniListID:        21,
		Arr:              "sonarr",
		Season:           2,
		Title:            "One Piece",
		RecommendedGroup: "Group",
		PublicTracker:    "AnimeTosho",
		ABTracker:        "AB",
		SeadexURL:        "https://releases.moe/21/",
		ArrURL:           "http://sonarr.example/series/one-piece",
		NyaaURL:          "https://nyaa.si/view/1",
		PublicURL:        "https://animetosho.org/view/1",
		ABURL:            "https://animebytes.tv/torrents.php?id=1",
		EntryURL:         "https://scout.example/entries/21",
		Action:           "better_release",
		Tags:             []string{"remux", "1080p"},
		FindingIdentity:  "21|sonarr|better",
		ReleaseKey:       "0123456789abcdef0123456789abcdef",
	}
}

func TestLabelNames(t *testing.T) {
	want := []string{
		"class", "al_id", "arr", "season", "finding", "title", "recommended_group",
		"public_tracker", "ab_tracker", "seadex_url", "arr_url", "nyaa_url", "public_url",
		"ab_url", "entry_url", "seadex_tags", "cause", "order",
	}
	if got := labelNames(); !slices.Equal(got, want) {
		t.Errorf("LabelNames = %v, want the 18 of the release family %v", got, want)
	}
}

func TestReleaseLabels(t *testing.T) {
	t.Run("every label of a full better_release finding", func(t *testing.T) {
		r := fullRelease()
		l := r.labels(r.Finding())
		want := []string{
			"better_release", "21", "sonarr", "2", r.Finding(), "One Piece", "Group",
			"AnimeTosho", "AB", "https://releases.moe/21/", "http://sonarr.example/series/one-piece",
			"https://nyaa.si/view/1", "https://animetosho.org/view/1",
			"https://animebytes.tv/torrents.php?id=1", "https://scout.example/entries/21",
			"best · remux · 1080p", "", "",
		}
		if got := l.values(); !slices.Equal(got, want) {
			t.Errorf("values\n got %q\nwant %q", got, want)
		}
	})

	t.Run("an absent value is the empty string", func(t *testing.T) {
		r := fullRelease()
		r.Season, r.NyaaURL, r.ABURL, r.ABTracker, r.EntryURL = 0, "", "", "", ""
		l := r.labels(r.Finding())
		got := map[string]string{}
		for i, n := range labelNames() {
			got[n] = l.values()[i]
		}
		for _, n := range []string{"season", "nyaa_url", "ab_url", "ab_tracker", "entry_url"} {
			if got[n] != "" {
				t.Errorf("%s = %q, want \"\"", n, got[n])
			}
		}
		if len(l.values()) != 18 {
			t.Errorf("%d values, want 18 whatever is absent", len(l.values()))
		}
	})

	t.Run("cause and order belong to unverifiable only", func(t *testing.T) {
		r := fullRelease()
		r.Cause, r.Order = "order_not_in_order", "dvd"
		vals := values(&r)
		if vals[16] != "" || vals[17] != "" {
			t.Errorf("better_release carries cause %q, order %q; want both empty", vals[16], vals[17])
		}
		r.Class = Unverifiable
		vals = values(&r)
		if vals[16] != "order_not_in_order" || vals[17] != "dvd" {
			t.Errorf("unverifiable carries cause %q, order %q; want order_not_in_order, dvd", vals[16], vals[17])
		}
	})
}

// TestFinding holds what a finding's id is made of: its class, its copy and its
// identity, so the id opens that one finding.
func TestFinding(t *testing.T) {
	unverifiable := func(r *Release) { r.Class = Unverifiable }
	for name, tc := range map[string]struct {
		base, change func(*Release)
		same         bool
	}{
		"a better release's identity":            {change: func(r *Release) { r.FindingIdentity = "other" }},
		"its AniList entry":                      {change: func(r *Release) { r.AniListID = 22 }},
		"its arr":                                {change: func(r *Release) { r.Arr = "radarr" }},
		"its class":                              {change: func(r *Release) { r.Class = mixedGroup }},
		"its release key":                        {change: func(r *Release) { r.ReleaseKey = "other" }, same: true},
		"its title":                              {change: func(r *Release) { r.Title = "other" }, same: true},
		"an unverifiable one's release key":      {base: unverifiable, change: func(r *Release) { r.ReleaseKey = "other" }},
		"an unverifiable one's AniList entry":    {base: unverifiable, change: func(r *Release) { r.AniListID = 22 }},
		"an unverifiable one's finding identity": {base: unverifiable, change: func(r *Release) { r.FindingIdentity = "other" }, same: true},
		"an unverifiable one's cause":            {base: unverifiable, change: func(r *Release) { r.Cause = "not_placed" }, same: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := fullRelease()
			if tc.base != nil {
				tc.base(&r)
			}
			before := r.Finding()
			tc.change(&r)
			if after := r.Finding(); (after == before) != tc.same {
				t.Errorf("id %s after the change of %s, was %s; want the same: %t", after, name, before, tc.same)
			}
			if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(before) {
				t.Errorf("id %q, want 12 hex digits", before)
			}
		})
	}
}

func TestLabelTextEscaping(t *testing.T) {
	title := func(r *Release) string { return values(r)[5] }
	cases := []struct {
		name, title, want string
	}{
		{"markdown", "Re:Zero *Kara* [BD](x) _a_ `b` ~c~ |d| \\", `Re:Zero \*Kara\* \[BD\]\(x\) \_a\_ \` + "`" + `b\` + "`" + ` \~c\~ \|d\| \\`},
		{"newline is one line", "a\nb\rc", "a b c"},
		{"bidi control becomes a space", "ab\u202ecd\u2066e", "ab cd e"},
		{"honest text unchanged", "Shingeki no Kyojin: The Final Season", "Shingeki no Kyojin: The Final Season"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := fullRelease()
			r.Title = tc.title
			if got := title(&r); got != tc.want {
				t.Errorf("title = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("community text in every text label", func(t *testing.T) {
		r := fullRelease()
		r.RecommendedGroup, r.PublicTracker, r.ABTracker = "*g*", "[p]", "_a_"
		vals := values(&r)
		if vals[6] != `\*g\*` || vals[7] != `\[p\]` || vals[8] != `\_a\_` {
			t.Errorf("recommended_group %q, public_tracker %q, ab_tracker %q: want each escaped", vals[6], vals[7], vals[8])
		}
	})

	t.Run("long text is capped and marked", func(t *testing.T) {
		r := fullRelease()
		r.Title = strings.Repeat("*", 2000)
		got := title(&r)
		if len(got) > 512 || !strings.HasSuffix(got, "...") {
			t.Errorf("len %d, suffix %q: want at most 512 bytes ending in the marker", len(got), got[max(0, len(got)-4):])
		}
		body := strings.TrimSuffix(got, "...")
		run := len(body) - len(strings.TrimRight(body, `\`))
		if run%2 == 1 {
			t.Errorf("cut leaves an orphaned escape: %q", body[len(body)-4:])
		}
	})

	t.Run("URLs are link-destination safe", func(t *testing.T) {
		r := fullRelease()
		r.ArrURL, r.EntryURL, r.SeadexURL = "http://sonarr.example/a b)(<x>", "https://s.example/e (1)", "https://releases.moe/a b"
		vals := values(&r)
		if vals[10] != "http://sonarr.example/a%20b%29%28%3Cx%3E" {
			t.Errorf("arr_url = %q", vals[10])
		}
		if vals[14] != "https://s.example/e%20%281%29" {
			t.Errorf("entry_url = %q", vals[14])
		}
		if vals[9] != "https://releases.moe/a%20b" {
			t.Errorf("seadex_url = %q", vals[9])
		}
	})
}
