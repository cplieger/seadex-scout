package finding

import (
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/compare"
)

func TestIdentity(t *testing.T) {
	h1 := strings.Repeat("a", 40)
	h2 := strings.Repeat("b", 40)
	f := &compare.Finding{
		AniListID:         42,
		Arr:               "sonarr",
		Status:            compare.StatusBetter,
		RecommendedGroups: []string{"b", "a"},
		CurrentGroup:      "x",
		InfoHash:          h1,
	}
	got := Identity(f)
	want := `42:sonarr:better_release:a\:b:x:hash\:` + h1
	if got != want {
		t.Errorf("Identity() = %q, want %q", got, want)
	}

	radarrCopy := *f
	radarrCopy.Arr = "radarr"
	if Identity(&radarrCopy) == got {
		t.Error("a finding on the entry's Radarr copy must not share its Sonarr copy's identity")
	}

	swap := *f
	swap.InfoHash = h2
	if Identity(&swap) == got {
		t.Error("a new infoHash (same-group quality swap) must produce a different identity")
	}

	// The InfoHash is untrusted SeaDex data: anything that is not a valid
	// 40-hex hash (garbage, a truncated value, the AB redaction marker) must
	// not become the identity - the finding keys on its release URL instead,
	// domain-tagged so the two sources can never alias.
	garbage := *f
	garbage.InfoHash = "hash1"
	garbage.ReleaseURL = "https://nyaa.si/view/7"
	if k := Identity(&garbage); !strings.Contains(k, `:url\:https\\\://nyaa.si/view/7`) {
		t.Errorf("invalid-hash Identity() = %q, want the url: fallback identity", k)
	}
	bareHexURL := *f
	bareHexURL.InfoHash = ""
	bareHexURL.ReleaseURL = h1
	if Identity(&bareHexURL) == got {
		t.Error("a release URL spelling a valid hash must not alias the hash identity (domain separation)")
	}

	// SeaDex redacts AB info hashes: two AB-only replacement torrents differing
	// only in their torrent page URL must not share a key, or the later
	// replacement would be suppressed as already alerted.
	abA := *f
	abA.InfoHash = "<redacted>"
	abA.ReleaseURL = "https://animebytes.tv/torrents.php?id=9&torrentid=10"
	abA.Links = []string{abA.ReleaseURL}
	abB := abA
	abB.ReleaseURL = "https://animebytes.tv/torrents.php?id=9&torrentid=11"
	abB.Links = []string{abB.ReleaseURL}
	if Identity(&abA) == Identity(&abB) {
		t.Error("redacted AB-only findings with different ReleaseURLs must produce different identities")
	}

	// Enabling AnimeBytes adds an AB link beside an unchanged public
	// representative: the key must change so the new source re-surfaces.
	publicOnly := *f
	publicOnly.Links = []string{"https://nyaa.si/view/1"}
	withAB := publicOnly
	withAB.Links = []string{
		"https://nyaa.si/view/1",
		"https://animebytes.tv/torrents.php?id=9&torrentid=10",
	}
	if Identity(&publicOnly) == Identity(&withAB) {
		t.Error("adding an AnimeBytes link must change the identity")
	}

	// The FULL obtainable-source set is keyed, not just the headline
	// identity: a NON-headline public candidate's torrent replacement (a new
	// page URL beside an unchanged headline) must re-surface the finding -
	// keying only the headline suppressed such a swap forever.
	twoSources := publicOnly
	twoSources.Links = []string{
		"https://nyaa.si/view/1",
		"https://nyaa.si/view/2",
	}
	secondarySwap := publicOnly
	secondarySwap.Links = []string{
		"https://nyaa.si/view/1",
		"https://nyaa.si/view/3",
	}
	if Identity(&twoSources) == Identity(&secondarySwap) {
		t.Error("a non-headline source replacement must change the identity")
	}

	// The full key shape is pinned once: identity domain tag plus the sorted
	// link-set component. (This encoding deliberately invalidates pre-change
	// persisted keys - a benign one-time re-alert burst, the accepted cost of
	// the validated, domain-separated identity and the full-source coverage.)
	links := `:links:https\\\://nyaa.si/view/1`
	if k := Identity(&publicOnly); k != want+links {
		t.Errorf("public-only Identity() = %q, want %q", k, want+links)
	}
}

// TestIdentityEscapesDelimiters pins the collision-proofing: an untrusted
// component containing the key grammar's ':' separator (or the '\' escape
// itself) cannot make two distinct findings share a key, which would suppress
// the second as already alerted. keyenc owns the encoding; these cases pin
// that THIS key's component layout actually inherits its injectivity - every
// level of the assembly goes through keyenc, so a separator inside a group
// name cannot be read as an outer field boundary.
func TestIdentityEscapesDelimiters(t *testing.T) {
	base := compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "hash1"}

	// One group named "a:b" vs two groups "a" and "b": identical naive join.
	oneGroup := base
	oneGroup.RecommendedGroups = []string{"a:b"}
	twoGroups := base
	twoGroups.RecommendedGroups = []string{"a", "b"}
	if Identity(&oneGroup) == Identity(&twoGroups) {
		t.Error(`group "a:b" and groups "a","b" must not share an identity`)
	}

	// A ':' inside a component must not shift the field boundary: group "x"
	// with identity URL "h:y" naively joins identically to group "x:h" with
	// identity URL "y".
	sepInURL := base
	sepInURL.CurrentGroup = "x"
	sepInURL.ReleaseURL = "h:y"
	sepInGroup := base
	sepInGroup.CurrentGroup = "x:h"
	sepInGroup.ReleaseURL = "y"
	if Identity(&sepInURL) == Identity(&sepInGroup) {
		t.Error(`("x", "h:y") and ("x:h", "y") must not share an identity`)
	}

	// The escape character itself must be escaped or the mapping is not
	// injective: with separator-only escaping, ("x\", "y") and ("x", ":y")
	// both join to x\:y.
	trailingBackslash := base
	trailingBackslash.CurrentGroup = `x\`
	trailingBackslash.ReleaseURL = "y"
	leadingSep := base
	leadingSep.CurrentGroup = "x"
	leadingSep.ReleaseURL = ":y"
	if Identity(&trailingBackslash) == Identity(&leadingSep) {
		t.Error(`("x\", "y") and ("x", ":y") must not share an identity (backslash must be escaped)`)
	}

	// The structured current-group set must survive flattening: distinct
	// two-group states ["a:b","c"] and ["a","b:c"] share the display join
	// "a:b:c", and a two-group ["A","B"] shares it with the one-group literal
	// ["A:B"]; the element-wise escaped encoding keeps their keys distinct.
	splitAB := base
	splitAB.CurrentGroups = []string{"a:b", "c"}
	splitAB.CurrentGroup = "a:b:c"
	splitBC := base
	splitBC.CurrentGroups = []string{"a", "b:c"}
	splitBC.CurrentGroup = "a:b:c"
	if Identity(&splitAB) == Identity(&splitBC) {
		t.Error(`current groups ["a:b","c"] and ["a","b:c"] must not share an identity`)
	}
	oneLiteral := base
	oneLiteral.CurrentGroups = []string{"A:B"}
	oneLiteral.CurrentGroup = "A:B"
	twoGroupsCur := base
	twoGroupsCur.CurrentGroups = []string{"A", "B"}
	twoGroupsCur.CurrentGroup = "A:B"
	if Identity(&oneLiteral) == Identity(&twoGroupsCur) {
		t.Error(`current group literal ["A:B"] and groups ["A","B"] must not share an identity`)
	}
	// The flattened fallback must also stay distinct from the structured set
	// that spells it: both branches of currentGroupKey encode through keyenc
	// precisely so ["A","B"] and the literal "A:B" cannot alias once the
	// outer assembly escapes them.
	flatLiteral := base
	flatLiteral.CurrentGroup = "A:B"
	structured := base
	structured.CurrentGroups = []string{"A", "B"}
	if Identity(&flatLiteral) == Identity(&structured) {
		t.Error(`flattened "A:B" and structured ["A","B"] must not share an identity`)
	}
}

// TestIdentityBoundsOversizedComponents pins the size bound on untrusted key
// components: the SeaDex client admits up to 512 torrents per entry with
// arbitrarily long syntactically valid URLs, so an oversized AB link set must
// reduce to a fixed-size hashed identity - the key stays bounded instead of
// materializing megabytes - while distinct oversized sets still key
// distinctly (injectivity survives the hashing).
func TestIdentityBoundsOversizedComponents(t *testing.T) {
	abLinks := func(tag string) []string {
		links := make([]string, 0, 512)
		for i := range 512 {
			links = append(links, "https://animebytes.tv/torrents.php?id=9&torrentid="+strconv.Itoa(i)+
				"&pad="+tag+strings.Repeat("x", 4096))
		}
		return links
	}
	base := compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "<redacted>"}
	setA := base
	setA.Links = abLinks("a")
	keyA := Identity(&setA)
	if len(keyA) > 1024 {
		t.Errorf("identity over 512 oversized AB links = %d bytes, want bounded (hashed component)", len(keyA))
	}
	setB := base
	setB.Links = abLinks("b")
	if keyB := Identity(&setB); keyB == keyA {
		t.Error("distinct oversized AB link sets must not share an identity")
	}
}

// TestIdentityBoundsAssembledKey pins the AGGREGATE bound. keyenc bounds a
// component SET against its raw size, so several separator-heavy components that
// each pass on their own would assemble into a ~64 KiB key once escaping doubles
// them. Routing the OUTER assembly through keyenc too is what bounds the
// assembled key rather than only its parts. These keys index the in-memory
// finding set re-emitted on every pass, so N hostile findings would otherwise
// hold N x 64 KiB resident and be walked once per emission. Distinct findings
// must still key distinctly across the reduction.
func TestIdentityBoundsAssembledKey(t *testing.T) {
	// Just under the raw bound and all separators, so escaping doubles each
	// component: every one encodes on its own while the assembled set blows
	// past the bound.
	heavy := func(tag string) string {
		return tag + strings.Repeat(string(keyenc.Separator), keyenc.MaxComponentBytes-len(tag)-1)
	}
	build := func(tag string) *compare.Finding {
		return &compare.Finding{
			AniListID:         42,
			Status:            compare.StatusBetter,
			RecommendedGroups: []string{heavy(tag)},
			CurrentGroups:     []string{heavy(tag + "c")},
			ReleaseURL:        heavy(tag + "u"),
			Links:             []string{heavy(tag + "l")},
		}
	}
	// The ceiling keyenc guarantees: an in-bound set escapes to at most twice
	// its raw size, and anything over the bound collapses to the fixed-size
	// identity. Either way the assembled key cannot exceed this.
	const ceiling = 2 * keyenc.MaxComponentBytes
	keyA := Identity(build("a"))
	if len(keyA) > ceiling {
		t.Errorf("assembled identity over several in-bound separator-heavy components = %d bytes, want <= %d", len(keyA), ceiling)
	}
	if !keyenc.IsHashed(keyA) {
		t.Errorf("an oversized assembled component set must reduce to a hashed identity, got %d bytes", len(keyA))
	}
	if keyB := Identity(build("b")); keyB == keyA {
		t.Error("distinct findings must not share an identity after the reduction")
	}
}

func TestIdentityABLinkOrderIndependent(t *testing.T) {
	abA := "https://animebytes.tv/torrents.php?id=9&torrentid=10"
	abB := "https://animebytes.tv/torrents.php?id=9&torrentid=11"
	forward := &compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "hash1", Links: []string{abA, abB}}
	reversed := &compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "hash1", Links: []string{abB, abA}}
	if Identity(forward) != Identity(reversed) {
		t.Errorf("identity must not depend on AB link order: %q vs %q", Identity(forward), Identity(reversed))
	}
}

// TestIdentityLinkDuplicatesIgnored pins that the link key describes the URL
// set, not the occurrence list, so an upstream dedupe cannot re-alert an
// unchanged obtainable source.
func TestIdentityLinkDuplicatesIgnored(t *testing.T) {
	const abURL = "https://animebytes.tv/torrents.php?id=9&torrentid=10"
	single := &compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "hash1", Links: []string{abURL}}
	duplicated := &compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "hash1", Links: []string{abURL, abURL}}
	if Identity(single) != Identity(duplicated) {
		t.Errorf("identity must ignore duplicate URLs: %q vs %q", Identity(single), Identity(duplicated))
	}
}

// TestIdentityLinkSetIgnoresEmptyURL pins obtainableLinkKey's empty-URL
// guard: a link whose URL is empty (or whitespace-only) carries no source
// identity, so it must not perturb the key, and a finding whose every link
// is empty must key identically to a link-less finding (no links component).
func TestIdentityLinkSetIgnoresEmptyURL(t *testing.T) {
	base := compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: "hash1"}
	withEmpty := base
	withEmpty.Links = []string{
		"",
		"  ",
		"https://nyaa.si/view/1",
	}
	withoutEmpty := base
	withoutEmpty.Links = []string{"https://nyaa.si/view/1"}
	if got, want := Identity(&withEmpty), Identity(&withoutEmpty); got != want {
		t.Errorf("Identity with empty-URL links = %q, want %q (an empty URL carries no source identity and must not perturb the key)", got, want)
	}

	allEmpty := base
	allEmpty.Links = []string{"", "  "}
	if got, want := Identity(&allEmpty), Identity(&base); got != want {
		t.Errorf("Identity with only empty-URL links = %q, want the link-less key %q", got, want)
	}
}

// TestIdentityGroupSetsAreOrderIndependent pins the SET semantics of both
// group components: the on-disk and recommended group sets are sets, so their
// key contribution must not depend on producer order (an order-sensitive key
// re-alerts every unchanged finding as new), and deriving a key must not
// reorder the caller's own Finding slices. Every other fixture supplies both
// slices already sorted, so dropping either slices.Sort or slices.Clone leaves
// the rest of the suite green.
func TestIdentityGroupSetsAreOrderIndependent(t *testing.T) {
	base := compare.Finding{AniListID: 42, Status: compare.StatusBetter, InfoHash: strings.Repeat("a", 40)}
	forward := base
	forward.CurrentGroups = []string{"SubsPlease", "Erai-raws"}
	forward.RecommendedGroups = []string{"PMR", "LostYears"}
	reversed := base
	reversed.CurrentGroups = []string{"Erai-raws", "SubsPlease"}
	reversed.RecommendedGroups = []string{"LostYears", "PMR"}

	if got, want := Identity(&forward), Identity(&reversed); got != want {
		t.Errorf("Identity depends on group element order:\n got %q\nwant %q", got, want)
	}
	if got := strings.Join(forward.CurrentGroups, ","); got != "SubsPlease,Erai-raws" {
		t.Errorf("Identity reordered the finding's own CurrentGroups: %q", got)
	}
	if got := strings.Join(forward.RecommendedGroups, ","); got != "PMR,LostYears" {
		t.Errorf("Identity reordered the finding's own RecommendedGroups: %q", got)
	}
}
