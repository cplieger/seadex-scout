package animapreport_test

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/animapreport"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const version = "v3.0.0-dev.1"

var (
	numericFields = []string{"anilist_id", "anidb_id", "tvdb_id", "tvdb_season", "episode_first", "episode_last", "tmdb_id"}
	allFields     = append(slices.Clone(numericFields), "template", "title", "kind", "arr", "scout_state", "animap_release", "source")
	tagForm       = regexp.MustCompile(`^v\d{4}\.\d{2}\.\d{2}(\.\d{4})?$`)
	verdictCodes  = []string{
		"have_best", "have_alt", "have_older_revision", "have_unlisted", "unverified",
		"unattributed", "withheld", "no_file", "not_on_seadex",
	}
	withheldCodes = []string{
		"no_stated_run", "run_not_consecutive", "run_out_of_range", "torrent_not_entry_alone",
		"contested_title", "series_not_in_sonarr", "no_mapping", "filtered", "unobtainable",
	}
)

func kindCodes() []string {
	var out []string
	for _, k := range animapreport.Kinds() {
		out = append(out, string(k))
	}
	return out
}

// checkLink reports every way u is not a link to animap's form built from
// fixed parts, integers, fixed codes, a release tag and the source.
func checkLink(u string, aniListID int, k wire.ReportKind) []string {
	var bad []string
	p, err := url.Parse(u)
	if err != nil {
		return []string{"does not parse: " + err.Error()}
	}
	if p.Scheme != "https" || p.Host != "github.com" || p.Path != "/cplieger/animap/issues/new" {
		bad = append(bad, "base is "+p.Scheme+"://"+p.Host+p.Path)
	}
	q := p.Query()
	for key, vs := range q {
		if !slices.Contains(allFields, key) {
			bad = append(bad, "unknown field "+key)
		}
		if len(vs) != 1 {
			bad = append(bad, key+" set "+strconv.Itoa(len(vs))+" times")
		}
	}
	if q.Get("template") != "report.yml" {
		bad = append(bad, "template is "+q.Get("template"))
	}
	if want := "Report: " + animapreport.Label(k) + " · AniList " + strconv.Itoa(aniListID); q.Get("title") != want {
		bad = append(bad, "title is "+q.Get("title"))
	}
	if q.Get("kind") != string(k) {
		bad = append(bad, "kind is "+q.Get("kind"))
	}
	for _, f := range numericFields {
		if v, ok := q[f]; ok {
			if n, err := strconv.Atoi(v[0]); err != nil || n < 0 || strconv.Itoa(n) != v[0] {
				bad = append(bad, f+" is not an integer: "+v[0])
			}
		}
	}
	if v, ok := q["arr"]; ok && v[0] != "sonarr" && v[0] != "radarr" {
		bad = append(bad, "arr is "+v[0])
	}
	if v, ok := q["scout_state"]; ok {
		for part := range strings.SplitSeq(v[0], ",") {
			if !slices.Contains(verdictCodes, part) && !slices.Contains(withheldCodes, part) {
				bad = append(bad, "scout_state holds "+part)
			}
		}
	}
	if v, ok := q["animap_release"]; ok && !tagForm.MatchString(v[0]) {
		bad = append(bad, "animap_release is "+v[0])
	}
	if q.Get("source") != "seadex-scout/"+version {
		bad = append(bad, "source is "+q.Get("source"))
	}
	return bad
}

func query(t *testing.T, l animapreport.Link) url.Values {
	t.Helper()
	p, err := url.Parse(l.URL)
	if err != nil {
		t.Fatalf("link %q does not parse: %v", l.URL, err)
	}
	return p.Query()
}

func seasonRecord(kind mapping.SeasonKind, season int) *mapping.Record {
	return &mapping.Record{AniListID: 21, AniDBID: 69, TvdbID: 81797, SeasonKind: kind, SeasonTvdb: season}
}

// copyStates are one copy per state the preselection reads, and one with none.
var copyStates = []struct {
	name string
	c    animapreport.Copy
	want wire.ReportKind
}{
	{
		name: "unattributed not placed",
		c: animapreport.Copy{
			AniListID: 21, Arr: wire.ArrSonarr, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceNotPlaced,
			MatchedBy: wire.MatchedByMapping, Record: seasonRecord(mapping.SeasonPresent, 1), Release: "v2026.11.02",
			Facts: mapping.Mapping{Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 12}}},
		},
		want: wire.ReportNotPlaced,
	},
	{
		name: "unattributed with no TVDB episode id in animap",
		c: animapreport.Copy{
			AniListID: 21, Arr: wire.ArrSonarr, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceOrderNoMappingID,
			MatchedBy: wire.MatchedByMapping, Record: seasonRecord(mapping.SeasonPresent, 1),
		},
		want: wire.ReportNotPlaced,
	},
	{
		name: "unattributed with Sonarr's ids out of date",
		c: animapreport.Copy{
			AniListID: 21, Arr: wire.ArrSonarr, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceOrderNoSonarrID,
			MatchedBy: wire.MatchedByMapping, Record: seasonRecord(mapping.SeasonPresent, 1),
		},
	},
	{
		name: "unattributed outside the chosen order",
		c: animapreport.Copy{
			AniListID: 21, Arr: wire.ArrSonarr, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceOrderNotInOrder,
			MatchedBy: wire.MatchedByMapping, Record: seasonRecord(mapping.SeasonPresent, 1),
		},
	},
	{
		name: "Sonarr copy matched by title",
		c:    animapreport.Copy{AniListID: 5081, Arr: wire.ArrSonarr, Verdict: wire.VerdictHaveAlt, MatchedBy: wire.MatchedByTitle},
		want: wire.ReportMissingTVDB,
	},
	{
		name: "Radarr copy matched by title",
		c:    animapreport.Copy{AniListID: 5081, Arr: wire.ArrRadarr, Verdict: wire.VerdictHaveBest, MatchedBy: wire.MatchedByTitle},
		want: wire.ReportMissingTMDB,
	},
	{
		name: "title match that is also unattributed",
		c: animapreport.Copy{
			AniListID: 5081, Arr: wire.ArrRadarr, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceNotPlaced,
			MatchedBy: wire.MatchedByTitle,
		},
		want: wire.ReportNotPlaced,
	},
	{
		name: "Sonarr twin with no stated run",
		c: animapreport.Copy{
			AniListID: 1, Arr: wire.ArrSonarr, Verdict: wire.VerdictHaveBest, MatchedBy: wire.MatchedByMapping,
			Withheld: wire.WithheldNoStatedRun,
			Record:   &mapping.Record{AniListID: 1, TvdbID: 76885, TmdbMovies: []int{11299}, SeasonKind: mapping.SeasonPresent},
		},
		want: wire.ReportNotPlaced,
	},
	{
		name: "Sonarr twin with no episode facts",
		c: animapreport.Copy{
			AniListID: 1, Arr: wire.ArrSonarr, Verdict: wire.VerdictNoFile, MatchedBy: wire.MatchedByMapping,
			Withheld: wire.WithheldNoMapping,
			Record:   &mapping.Record{AniListID: 1, TvdbID: 76885, TmdbMovies: []int{11299}, SeasonKind: mapping.SeasonPresent},
		},
		want: wire.ReportNotPlaced,
	},
	{
		name: "Radarr copy withheld for no stated run",
		c: animapreport.Copy{
			AniListID: 1, Arr: wire.ArrRadarr, Verdict: wire.VerdictHaveBest, MatchedBy: wire.MatchedByMapping,
			Withheld: wire.WithheldNoStatedRun,
		},
	},
	{
		name: "copy at best",
		c: animapreport.Copy{
			AniListID: 21, Arr: wire.ArrSonarr, Verdict: wire.VerdictHaveBest, MatchedBy: wire.MatchedByMapping,
			Record: seasonRecord(mapping.SeasonPresent, 1), Release: "v2026.11.02.1200",
		},
	},
	{
		name: "Sonarr copy withheld for another reason",
		c: animapreport.Copy{
			AniListID: 21, Arr: wire.ArrSonarr, Verdict: wire.VerdictHaveAlt, MatchedBy: wire.MatchedByMapping,
			Withheld: wire.WithheldContestedTitle,
		},
	},
}

func TestEveryLinkIsAnimapsFormFromFixedParts(t *testing.T) {
	b := animapreport.New(version)
	for _, tc := range copyStates {
		t.Run(tc.name, func(t *testing.T) {
			r := b.For(&tc.c)
			if len(r.Links) != 6 {
				t.Fatalf("got %d links, want 6", len(r.Links))
			}
			for _, l := range r.Links {
				for _, why := range checkLink(l.URL, tc.c.AniListID, l.Kind) {
					t.Errorf("%s link: %s", l.Kind, why)
				}
				if _, ok := query(t, l)["labels"]; ok {
					t.Errorf("%s link sets labels", l.Kind)
				}
			}
		})
	}
}

func TestSuggestedKindPerCopyState(t *testing.T) {
	b := animapreport.New(version)
	for _, tc := range copyStates {
		t.Run(tc.name, func(t *testing.T) {
			r := b.For(&tc.c)
			if r.Suggested != tc.want {
				t.Errorf("Suggested = %q, want %q", r.Suggested, tc.want)
			}
			if got := animapreport.Suggest(&tc.c); got != tc.want {
				t.Errorf("Suggest = %q, want %q", got, tc.want)
			}
			var got []wire.ReportKind
			for _, l := range r.Links {
				got = append(got, l.Kind)
			}
			want := animapreport.Kinds()
			if tc.want != "" {
				want = append([]wire.ReportKind{tc.want}, slices.DeleteFunc(want, func(k wire.ReportKind) bool { return k == tc.want })...)
			}
			if !slices.Equal(got, want) {
				t.Errorf("link order = %v, want %v", got, want)
			}
		})
	}
}

func TestKindsAreTheSixFormCodes(t *testing.T) {
	want := []string{"wrong_tvdb_placement", "wrong_tmdb_movie", "missing_tvdb", "missing_tmdb", "not_placed", "wrong_parts"}
	if got := kindCodes(); !slices.Equal(got, want) {
		t.Errorf("Kinds = %v, want %v", got, want)
	}
	for _, k := range animapreport.Kinds() {
		if animapreport.Label(k) == "" {
			t.Errorf("%s has no label", k)
		}
	}
}

func TestReleaseTagIsSentOnlyInAnimapsForm(t *testing.T) {
	cases := []struct {
		tag  string
		sent bool
	}{
		{"v2026.11.02", true},
		{"v2026.11.02.1200", true},
		{"", false},
		{"2026.11.02", false},
		{"v2026.11.2", false},
		{"v2026.11.02-rc1", false},
		{"v2026.11.02\nx", false},
		{"v2026.11.02.12", false},
	}
	b := animapreport.New(version)
	for _, tc := range cases {
		t.Run(strconv.Quote(tc.tag), func(t *testing.T) {
			c := animapreport.Copy{AniListID: 21, Arr: wire.ArrSonarr, Release: tc.tag}
			for _, l := range b.For(&c).Links {
				got, ok := query(t, l)["animap_release"]
				if ok != tc.sent || (ok && got[0] != tc.tag) {
					t.Errorf("%s link: animap_release = %v (set %v), want set %v", l.Kind, got, ok, tc.sent)
				}
			}
		})
	}
}

func TestPlacementFields(t *testing.T) {
	type fields map[string]string
	cases := []struct {
		name  string
		rec   *mapping.Record
		facts mapping.Mapping
		want  fields
	}{
		{
			name:  "a season-0 record sends season 0 and its special numbers",
			rec:   seasonRecord(mapping.SeasonPresent, 0),
			facts: mapping.Mapping{Specials: []int{3, 4, 5}, SpecialsEpisodes: 3, SpecialsTvdb: 81797},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797", "tvdb_season": "0", "episode_first": "3", "episode_last": "5"},
		},
		{
			name:  "a season-0 record whose specials are not one run sends the series alone",
			rec:   seasonRecord(mapping.SeasonPresent, 0),
			facts: mapping.Mapping{Specials: []int{3, 7}, SpecialsEpisodes: 2, SpecialsTvdb: 81797},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name:  "a season-0 record naming one special",
			rec:   seasonRecord(mapping.SeasonPresent, 0),
			facts: mapping.Mapping{SpecialEpisode: 7, SpecialsTvdb: 81797},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797", "tvdb_season": "0", "episode_first": "7", "episode_last": "7"},
		},
		{
			name: "a season-0 record with no stated specials",
			rec:  seasonRecord(mapping.SeasonPresent, 0),
			want: fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name:  "one positive season with its run",
			rec:   seasonRecord(mapping.SeasonPresent, 2),
			facts: mapping.Mapping{Seasons: []mapping.SeasonRange{{Season: 2, First: 1, Last: 12}}},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797", "tvdb_season": "2", "episode_first": "1", "episode_last": "12"},
		},
		{
			name: "one positive season whose run starts past its first episode",
			rec:  seasonRecord(mapping.SeasonPresent, 3),
			facts: mapping.Mapping{
				Seasons: []mapping.SeasonRange{{Season: 3, First: 13, Last: 15}}, SeasonsTvdb: 81797,
				Episodes: []int{13, 14, 15}, EpisodesSeason: 3, EpisodesTvdb: 81797,
			},
			want: fields{"anidb_id": "69", "tvdb_id": "81797", "tvdb_season": "3", "episode_first": "13", "episode_last": "15"},
		},
		{
			name:  "a run over two seasons sends the series alone",
			rec:   seasonRecord(mapping.SeasonPresent, 1),
			facts: mapping.Mapping{Seasons: []mapping.SeasonRange{{Season: 1, First: 13, Last: 13}, {Season: 2, First: 1, Last: 11}}},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name:  "a run stated on another season sends the series alone",
			rec:   seasonRecord(mapping.SeasonPresent, 1),
			facts: mapping.Mapping{Seasons: []mapping.SeasonRange{{Season: 2, First: 1, Last: 11}}},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name: "no stated run sends the series alone",
			rec:  seasonRecord(mapping.SeasonPresent, 1),
			want: fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name:  "a record with no season sends the series alone",
			rec:   seasonRecord(mapping.SeasonAbsent, 0),
			facts: mapping.Mapping{Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 12}}},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name:  "an unknown season kind sends the series alone",
			rec:   seasonRecord("", 0),
			facts: mapping.Mapping{Specials: []int{1}, SpecialsEpisodes: 1},
			want:  fields{"anidb_id": "69", "tvdb_id": "81797"},
		},
		{
			name: "a film record sends its one TMDB id",
			rec:  &mapping.Record{AniListID: 21, TmdbMovies: []int{11299}},
			want: fields{"tmdb_id": "11299"},
		},
		{
			name: "a record over several films sends no TMDB id",
			rec:  &mapping.Record{AniListID: 21, TmdbMovies: []int{11299, 11300}},
			want: fields{},
		},
		{
			name: "no animap record sends no record ids",
			want: fields{},
		},
	}
	b := animapreport.New(version)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := animapreport.Copy{AniListID: 21, Arr: wire.ArrSonarr, Record: tc.rec, Facts: tc.facts}
			for _, l := range b.For(&c).Links {
				q := query(t, l)
				for _, f := range numericFields {
					if f == "anilist_id" {
						continue
					}
					got, ok := q[f]
					want, wantOK := tc.want[f]
					if ok != wantOK || (ok && got[0] != want) {
						t.Errorf("%s link: %s = %v (set %v), want %q (set %v)", l.Kind, f, got, ok, want, wantOK)
					}
				}
			}
		})
	}
}

func TestScoutStateCarriesTheVerdictAndTheFeedCode(t *testing.T) {
	b := animapreport.New(version)
	cases := []struct {
		name string
		c    animapreport.Copy
		want string
	}{
		{"verdict alone", animapreport.Copy{AniListID: 1, Verdict: wire.VerdictHaveAlt}, "have_alt"},
		{"verdict and feed code", animapreport.Copy{AniListID: 1, Verdict: wire.VerdictNoFile, Withheld: wire.WithheldNoMapping}, "no_file,no_mapping"},
		{"neither", animapreport.Copy{AniListID: 1}, ""},
		{"a code the wire does not have", animapreport.Copy{AniListID: 1, Verdict: "great", Withheld: "because"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := b.For(&tc.c).Links[0]
			if got := query(t, l).Get("scout_state"); got != tc.want {
				t.Errorf("scout_state = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFeedWithheldIsTheWholeCopysCode(t *testing.T) {
	rel := func(codes ...wire.FeedWithheld) []wire.CopyRelease {
		out := make([]wire.CopyRelease, len(codes))
		for i, c := range codes {
			out[i] = wire.CopyRelease{ReleaseKey: "rk-" + strconv.Itoa(i), Withheld: string(c)}
		}
		return out
	}
	cases := []struct {
		name     string
		releases []wire.CopyRelease
		want     wire.FeedWithheld
	}{
		{"no release rendered", nil, ""},
		{"every release offered", rel("", ""), ""},
		{"one release offered beside a withheld one", rel(wire.WithheldNoStatedRun, ""), ""},
		{"one withheld release", rel(wire.WithheldNoStatedRun), wire.WithheldNoStatedRun},
		{"releases sharing one code", rel(wire.WithheldFiltered, wire.WithheldFiltered), wire.WithheldFiltered},
		{"no mapping beside a per-release gate", rel(wire.WithheldFiltered, wire.WithheldNoMapping), wire.WithheldNoMapping},
		{"no stated run beside a per-release gate", rel(wire.WithheldUnobtainable, wire.WithheldNoStatedRun), wire.WithheldNoStatedRun},
		{"no mapping before no stated run", rel(wire.WithheldNoStatedRun, wire.WithheldNoMapping), wire.WithheldNoMapping},
		{"two per-release gates", rel(wire.WithheldFiltered, wire.WithheldUnobtainable), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := animapreport.FeedWithheld(tc.releases); got != tc.want {
				t.Errorf("FeedWithheld = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAniListIDOutOfRangeBuildsNoReport(t *testing.T) {
	b := animapreport.New(version)
	for _, id := range []int{0, -1, 1 << 31} {
		t.Run(strconv.Itoa(id), func(t *testing.T) {
			c := animapreport.Copy{AniListID: id, Arr: wire.ArrSonarr, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceNotPlaced}
			if r := b.For(&c); r.Suggested != "" || r.Links != nil {
				t.Errorf("For = %+v, want no report", r)
			}
		})
	}
	c := animapreport.Copy{AniListID: 1<<31 - 1}
	if n := len(b.For(&c).Links); n != 6 {
		t.Errorf("AniList id 2^31-1: %d links, want 6", n)
	}
}

func TestSourceNamesTheBuild(t *testing.T) {
	cases := []struct{ version, want string }{
		{"v3.0.0", "seadex-scout/v3.0.0"},
		{"v3.0.0-dev.25", "seadex-scout/v3.0.0-dev.25"},
		{"v3.0.1-0.20261115120000-abcdef123456", "seadex-scout/v3.0.1-0.20261115120000-abcdef123456"},
		{"(devel)", "seadex-scout/(devel)"},
		{"", "seadex-scout/unknown"},
		{"v3.0.0 & title=x", "seadex-scout/unknown"},
	}
	for _, tc := range cases {
		t.Run(strconv.Quote(tc.version), func(t *testing.T) {
			c := animapreport.Copy{AniListID: 1}
			l := animapreport.New(tc.version).For(&c).Links[0]
			if got := query(t, l).Get("source"); got != tc.want {
				t.Errorf("source = %q, want %q", got, tc.want)
			}
		})
	}
}
