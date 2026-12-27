package finding

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/compare"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

// tuple is a finding's identity fields in the form the identity rule reads
// them: group sets sorted, the release named by a valid hash or else its
// trimmed page, the link set trimmed, distinct and sorted.
func tuple(f *compare.Finding) []string {
	rec := slices.Clone(f.RecommendedGroups)
	slices.Sort(rec)
	cur := slices.Clone(f.CurrentGroups)
	slices.Sort(cur)
	release := []string{"url", strings.TrimSpace(f.ReleaseURL)}
	if h := seadex.ValidInfoHash(f.InfoHash); h != "" {
		release = []string{"hash", h}
	}
	var links []string
	for _, l := range f.Links {
		if u := strings.TrimSpace(l); u != "" && !slices.Contains(links, u) {
			links = append(links, u)
		}
	}
	slices.Sort(links)
	parts := []string{strconv.Itoa(f.AniListID), f.Arr, string(f.Status), strconv.Itoa(len(rec))}
	parts = append(parts, rec...)
	parts = append(parts, strconv.Itoa(len(cur)))
	parts = append(parts, cur...)
	parts = append(parts, release...)
	parts = append(parts, strconv.Itoa(len(links)))
	return append(parts, links...)
}

func fuzzFinding(id int, arr, status, groups, current, hash, url, links string) compare.Finding {
	f := compare.Finding{
		AniListID: id, Arr: arr, Status: compare.Status(status),
		RecommendedGroups: strings.Split(groups, ","), CurrentGroups: strings.Split(current, ","),
		InfoHash: hash, ReleaseURL: url,
	}
	for l := range strings.SplitSeq(links, ",") {
		f.Links = append(f.Links, l)
	}
	return f
}

// FuzzIdentity_injective checks that two findings whose identity fields differ
// never share an identity, whatever separators, escapes or hash-shaped text
// the fields carry.
func FuzzIdentity_injective(f *testing.F) {
	h := strings.Repeat("a", 40)
	f.Add(1, "sonarr", "better_release", "a,b", "x", h, "", "https://nyaa.si/view/1",
		1, "sonarr", "better_release", "a:b", "x", h, "", "https://nyaa.si/view/1")
	f.Add(1, "sonarr", "better_release", "a", "x", "", h, "",
		1, "sonarr", "better_release", "a", "x", h, "", "")
	f.Add(2, "radarr", "unverifiable", `a\`, ":b", "", "u", `l\,m`,
		2, "radarr", "unverifiable", "a", `\:b`, "", "u", "l,m")
	f.Fuzz(func(t *testing.T,
		id1 int, arr1, status1, groups1, current1, hash1, url1, links1 string,
		id2 int, arr2, status2, groups2, current2, hash2, url2, links2 string,
	) {
		a := fuzzFinding(id1, arr1, status1, groups1, current1, hash1, url1, links1)
		b := fuzzFinding(id2, arr2, status2, groups2, current2, hash2, url2, links2)
		if slices.Equal(tuple(&a), tuple(&b)) {
			if Identity(&a) != Identity(&b) {
				t.Errorf("equal identity fields, different identities:\n%+v\n%+v", a, b)
			}
			return
		}
		if Identity(&a) == Identity(&b) {
			t.Errorf("distinct identity fields share the identity %q:\n%q\n%q", Identity(&a), tuple(&a), tuple(&b))
		}
	})
}
