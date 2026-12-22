package indexer

import (
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
	"pgregory.net/rapid"
)

// ownershipOf is a cold ownership: a pass with an empty memo.
func ownershipOf(c *titleCheck, entries []seadex.Entry, infoFor EntryInfoFunc) map[string][]ownedRelease {
	return (&ownershipMemo{}).ownership(c, evOf(entries), infoFor)
}

// evOf is a pass's evidence over entries, with no tag filter.
func evOf(entries []seadex.Entry) *passEvidence { return newEvidence(entries, tagfilter.New(nil)) }

// noCalls is a read budget that admits no reader call, a show key's
// included (noReads admits those).
var noCalls = readBudget{}

// atPage is tor at the Nyaa page of id with hash.
func atPage(tor seadex.Torrent, id int, hash string) seadex.Torrent {
	tor.URL, tor.InfoHash = "https://nyaa.si/view/"+strconv.Itoa(id), hash
	return tor
}

// memoCatalogue is three entries whose records each need one read and share
// no identity: a film's twin on the specials season (entry 1, its release's
// season-0 decision's one check, kept in the memo's specials), a swap
// (entry 2), and two swaps (entry 3).
func memoCatalogue() ([]seadex.Entry, EntryInfoFunc) {
	entries := []seadex.Entry{
		{AniListID: 1, Torrents: []seadex.Torrent{twinTorrent()}},
		{AniListID: 2, Torrents: []seadex.Torrent{atPage(deferralTorrent(), 21, "")}},
		{AniListID: 3, Torrents: []seadex.Torrent{atPage(deferralTorrent(), 31, ""), atPage(deferralTorrent(), 32, "")}},
	}
	return entries, func(alID int) EntryInfo {
		if alID == 1 {
			return twinFilmInfo(alID)
		}
		return deferralInfo(alID)
	}
}

// TestOwnershipMemoMatchesAColdPass: over passes whose catalogue changes
// between them (a torrent's page, hash or files, an entry's info, entries and
// torrents dropped or added, holders that veto one another), every memoized
// pass gives the records a cold pass over the same catalogue gives, and the
// memo keeps that pass's listings only, none with a reader.
func TestOwnershipMemoMatchesAColdPass(t *testing.T) {
	torrents := []func(*rapid.T) seadex.Torrent{
		func(rt *rapid.T) seadex.Torrent {
			return atPage(twinTorrent(), rapid.SampledFrom([]int{2133634, 2133635}).Draw(rt, "twin page"),
				rapid.SampledFrom([]string{"", strings.Repeat("a", 40)}).Draw(rt, "twin hash"))
		},
		func(rt *rapid.T) seadex.Torrent {
			tor := atPage(deferralTorrent(), rapid.SampledFrom([]int{11, 12}).Draw(rt, "series page"),
				rapid.SampledFrom([]string{"", strings.Repeat("a", 40), strings.Repeat("b", 40)}).Draw(rt, "series hash"))
			if rapid.Bool().Draw(rt, "second episode") {
				tor.Files = []seadex.File{{Length: 1 << 30, Name: "Show - S01E02 (1080p) [G].mkv"}}
			}
			return tor
		},
		func(*rapid.T) seadex.Torrent {
			return seadex.Torrent{Tracker: "Nyaa", URL: "https://nyaa.si/user/someone"}
		},
	}
	infos := []EntryInfo{twinInfo(0), {Title: "Some OVA", TvdbID: 79525, SeriesTitle: "Code Geass"}, deferralInfo(0), {Title: "Show", Kind: KindMovie}}
	rapid.Check(t, func(rt *rapid.T) {
		var m ownershipMemo
		for pass := range rapid.IntRange(2, 4).Draw(rt, "passes") {
			info := map[int]EntryInfo{}
			var entries []seadex.Entry
			for _, id := range rapid.SliceOfNDistinct(rapid.IntRange(1, 4), 1, 3, rapid.ID[int]).Draw(rt, "entries") {
				info[id] = rapid.SampledFrom(infos).Draw(rt, "info")
				e := seadex.Entry{AniListID: id}
				for range rapid.IntRange(1, 2).Draw(rt, "torrents") {
					e.Torrents = append(e.Torrents, rapid.SampledFrom(torrents).Draw(rt, "kind")(rt))
				}
				entries = append(entries, e)
			}
			infoFor := func(alID int) EntryInfo { return info[alID] }
			got, want := m.ownership(testCheck(t), evOf(entries), infoFor), ownershipOf(testCheck(t), entries, infoFor)
			if !maps.EqualFunc(got, want, slices.Equal) {
				rt.Fatalf("pass %d: memoized records %+v, want the cold pass's %+v", pass+1, got, want)
			}
			digests := map[listingDigest]bool{}
			for i := range entries {
				for j := range entries[i].Torrents {
					tor := &entries[i].Torrents[j]
					if trackerKey(tor.Tracker, tor.URL) != "" || validInfoHash(tor.InfoHash) != "" {
						in := infoFor(entries[i].AniListID)
						digests[digestListing(tor, &in)] = true
					}
				}
			}
			if len(m.listings) != len(digests) {
				rt.Fatalf("pass %d: the memo keeps %d listings, want this pass's %d", pass+1, len(m.listings), len(digests))
			}
			for d, l := range m.listings {
				if !digests[d] || l.twin.cand.reads != nil || l.swap.cand.reads != nil {
					rt.Fatalf("pass %d: memo listing %x (this pass's %v) keeps a reader (twin %v, swap %v)", pass+1, d[:4], digests[d], l.twin.cand.reads != nil, l.swap.cand.reads != nil)
				}
			}
		}
	})
}

// TestOwnershipMemoReadsOnlyWhatChanged: a pass over an unchanged catalogue
// makes no reader call; a changed listing, a changed EntryInfo and a torrent
// the pass no longer keeps (as a tag change leaves its entry) cost exactly
// the reads a cold pass over what changed costs, and every pass gives the
// cold records.
func TestOwnershipMemoReadsOnlyWhatChanged(t *testing.T) {
	entries, info := memoCatalogue()
	var m ownershipMemo
	cold := testCheck(t)
	first := m.ownership(cold, evOf(entries), info)
	if cold.reads != 4 {
		t.Fatalf("a cold pass made %d reads, want 4, one per record", cold.reads)
	}
	warm := newTitleCheck(t.Context(), noCalls)
	if got := m.ownership(warm, evOf(entries), info); !maps.EqualFunc(got, first, slices.Equal) || warm.reads+warm.skipped != 0 || warm.spent != 0 {
		t.Errorf("an unchanged pass gave %+v after %d reads asked, %v spent, want %+v after none", got, warm.reads+warm.skipped, warm.spent, first)
	}

	changed := slices.Clone(entries)
	changed[1].Torrents = []seadex.Torrent{atPage(deferralTorrent(), 22, "")}
	changed[2].Torrents = changed[2].Torrents[1:]
	changedInfo := func(alID int) EntryInfo {
		in := info(alID)
		if alID == 1 {
			in.TwinEpisodes = []int{5}
		}
		return in
	}
	touched := testCheck(t)
	ownershipOf(touched, changed[:2], changedInfo)
	c := testCheck(t)
	got := m.ownership(c, evOf(changed), changedInfo)
	if want := ownershipOf(testCheck(t), changed, changedInfo); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("after the changes the memo gave %+v, want the cold records %+v", got, want)
	}
	if c.reads != touched.reads || c.reads != 2 {
		t.Errorf("the changed pass made %d reads, want %d: the changed page and the changed info, never the kept torrent", c.reads, touched.reads)
	}
	if rs := got[ownerKey(1)]; len(rs) != 1 || rs[0].SonarrTitle != "Code Geass S00E05 1080p [G]" {
		t.Errorf("entry 1 after its info changed: %+v, want the twin of episode 5", rs)
	}
}

// TestOwnershipMemoKeepsNoDeferral: a check that did not finish is not kept,
// so the next pass asks the reader again; once it finishes, the outcome is
// kept and a pass that admits no read serves it.
func TestOwnershipMemoKeepsNoDeferral(t *testing.T) {
	entries, info := memoCatalogue()
	want := ownershipOf(testCheck(t), entries, info)
	var m ownershipMemo
	for pass := 1; pass <= 2; pass++ {
		c := newTitleCheck(t.Context(), noCalls)
		got := m.ownership(c, evOf(entries), info)
		if r := got[ownerKey(1)]; len(r) != 1 || !r[0].TwinUndecided || c.skipped != 4 {
			t.Fatalf("pass %d under no reads: entry 1 %+v, %d skipped, want an undecided twin and all 4 checks asked", pass, r, c.skipped)
		}
	}
	if got := m.ownership(testCheck(t), evOf(entries), info); !maps.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("a pass whose reads finish gave %+v, want %+v", got, want)
	}
	c := newTitleCheck(t.Context(), noCalls)
	if got := m.ownership(c, evOf(entries), info); !maps.EqualFunc(got, want, slices.Equal) || c.skipped != 0 {
		t.Errorf("the pass after gave %+v with %d skipped, want %+v with none", got, c.skipped, want)
	}
}

// TestOwnershipMemoMovesDeferredWorkForward: under one read a pass, each pass
// decides one more check and keeps the earlier ones, so the records reach the
// cold ones after one pass per read.
func TestOwnershipMemoMovesDeferredWorkForward(t *testing.T) {
	entries, info := memoCatalogue()
	want := ownershipOf(testCheck(t), entries, info)
	var m ownershipMemo
	for pass := 1; pass <= 5; pass++ {
		c := newTitleCheck(t.Context(), oneRead)
		got := m.ownership(c, evOf(entries), info)
		done := len(m.specials)
		for _, l := range m.listings {
			for _, k := range []listingCheck{l.twin, l.swap} {
				if k.done {
					done++
				}
			}
		}
		if wantDone := min(pass, 4); done != wantDone || c.reads != min(1, 5-pass) {
			t.Fatalf("pass %d: %d checks decided after %d reads, want %d after %d", pass, done, c.reads, wantDone, min(1, 5-pass))
		}
		if pass >= 4 && !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("pass %d gave %+v, want the cold records %+v", pass, got, want)
		}
	}
}

// TestOwnershipMemoForgetsWhatLeft: a listing the pass no longer holds
// leaves the memo, so when it comes back its checks are made again.
func TestOwnershipMemoForgetsWhatLeft(t *testing.T) {
	entries, info := memoCatalogue()
	var m ownershipMemo
	m.ownership(testCheck(t), evOf(entries), info)
	m.ownership(testCheck(t), evOf(entries[:1]), info)
	if len(m.listings) != 1 {
		t.Fatalf("after entry 1 alone the memo keeps %d listings, want 1", len(m.listings))
	}
	c := newTitleCheck(t.Context(), noCalls)
	got := m.ownership(c, evOf(entries), info)
	if rs := got[ownerKey(2)]; len(rs) != 1 || rs[0].Title != "" || c.skipped != 3 {
		t.Errorf("entry 2 back under no reads: %+v, %d skipped, want no swap title and the 3 returning checks asked", rs, c.skipped)
	}
}

// TestOwnershipMemoChecksWhatAVetoNoLongerSettles: a check its identity's
// veto settled is never made, so the memo keeps it unchecked; once the
// vetoing holder leaves, the next pass decides the release again and makes
// the check.
func TestOwnershipMemoChecksWhatAVetoNoLongerSettles(t *testing.T) {
	shared := twinTorrent()
	entries := []seadex.Entry{{AniListID: 1, Torrents: []seadex.Torrent{shared}}, {AniListID: 2, Torrents: []seadex.Torrent{shared}}}
	info := func(alID int) EntryInfo {
		in := twinFilmInfo(alID)
		if alID == 2 {
			in.TwinEpisodes = nil
		}
		return in
	}
	var m ownershipMemo
	c := testCheck(t)
	if rs := m.ownership(c, evOf(entries), info)[ownerKey(1)]; len(rs) != 1 || rs[0].SonarrTitle != "" || c.reads != 0 {
		t.Fatalf("under the veto entry 1 gave %+v after %d reads, want no twin after none", rs, c.reads)
	}
	c = testCheck(t)
	got := m.ownership(c, evOf(entries[:1]), info)
	want := ownershipOf(testCheck(t), entries[:1], info)
	if !maps.EqualFunc(got, want, slices.Equal) || got[ownerKey(1)][0].SonarrTitle != "Code Geass S00E04 1080p [G]" || c.reads != 1 {
		t.Errorf("with the veto gone entry 1 gave %+v after %d reads, want %+v after one", got, c.reads, want)
	}
}

// TestDigestListingSpellsEveryField: two listings built apart with the same
// values share a digest, and one change to each field of the torrent, a
// file, the EntryInfo or a season range, found by reflection, gives another.
func TestDigestListingSpellsEveryField(t *testing.T) {
	base := func() (seadex.Torrent, EntryInfo) {
		tor := twinTorrent()
		tor.Tags = []string{"tag"}
		in := twinInfo(0)
		in.Seasons = []SeasonRange{{}}
		return tor, in
	}
	tor, in := base()
	tor2, in2 := base()
	d := digestListing(&tor, &in)
	if digestListing(&tor2, &in2) != d {
		t.Fatal("two equal listings built apart have different digests")
	}
	mutate := func(v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			v.SetString(v.String() + "\xff")
		case reflect.Bool:
			v.SetBool(!v.Bool())
		case reflect.Int, reflect.Int64:
			v.SetInt(v.Int() + 1)
		case reflect.Uint8:
			v.SetUint(v.Uint() + 1)
		case reflect.Slice:
			v.Set(reflect.Append(v, reflect.New(v.Type().Elem()).Elem()))
		default:
			t.Fatalf("no mutation for kind %v: add one", v.Kind())
		}
	}
	walk := func(name string, get func(*seadex.Torrent, *EntryInfo) reflect.Value) {
		typ := get(&tor, &in).Type()
		for i := range typ.NumField() {
			tor, in := base()
			mutate(get(&tor, &in).Field(i))
			if digestListing(&tor, &in) == d {
				t.Errorf("a change to %s.%s keeps the digest", name, typ.Field(i).Name)
			}
		}
	}
	walk("Torrent", func(tor *seadex.Torrent, _ *EntryInfo) reflect.Value { return reflect.ValueOf(tor).Elem() })
	walk("File", func(tor *seadex.Torrent, _ *EntryInfo) reflect.Value { return reflect.ValueOf(&tor.Files[0]).Elem() })
	walk("EntryInfo", func(_ *seadex.Torrent, in *EntryInfo) reflect.Value { return reflect.ValueOf(in).Elem() })
	walk("SeasonRange", func(_ *seadex.Torrent, in *EntryInfo) reflect.Value { return reflect.ValueOf(&in.Seasons[0]).Elem() })
}

// TestRebuildKeepsTheOwnershipMemo: a pass leaves the writer's memo holding
// the listings it planned, and a later pass over fewer leaves only those.
func TestRebuildKeepsTheOwnershipMemo(t *testing.T) {
	entries, info := memoCatalogue()
	path := filepath.Join(t.TempDir(), "feed.json")
	seedEmptyFeed(t, path)
	w := newTestWriter(path, "", false)
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rebuildWith(t, w, testReads, now, entries, info, QuickPass)
	if len(w.memo.listings) != 4 {
		t.Fatalf("after a pass over 4 listings the writer's memo keeps %d", len(w.memo.listings))
	}
	rebuildWith(t, w, testReads, now.Add(time.Minute), entries[:1], info, QuickPass)
	if len(w.memo.listings) != 1 {
		t.Errorf("after a pass over 1 listing the writer's memo keeps %d", len(w.memo.listings))
	}
}

// TestOwnershipChecksAListingOncePerPass: two records of one listing (a
// repeated trs row) share its checks, so a check one of them finished is not
// asked again for the other, and the memo keeps it for the next pass.
func TestOwnershipChecksAListingOncePerPass(t *testing.T) {
	const swap = "Show S01E01 1080p [G]"
	tor := atPage(deferralTorrent(), 21, "")
	entries := []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{tor, tor}}}
	var m ownershipMemo
	c := newTitleCheck(t.Context(), oneRead)
	got := m.ownership(c, evOf(entries), deferralInfo)
	if rs := got[ownerKey(2)]; len(rs) != 2 || rs[0].Title != swap || rs[1].Title != swap || c.reads != 1 || c.skipped != 0 {
		t.Fatalf("one listing held twice under one read gave %+v after %d reads, %d skipped, want both records swapped to %q after one read, none skipped", rs, c.reads, c.skipped, swap)
	}
	c = newTitleCheck(t.Context(), noCalls)
	if again := m.ownership(c, evOf(entries), deferralInfo); !maps.EqualFunc(again, got, slices.Equal) || c.reads+c.skipped != 0 {
		t.Errorf("the next pass with no call gave %+v after %d calls asked, want %+v after none", again, c.reads+c.skipped, got)
	}
}

// TestOwnershipMemoReadsAListingWhoseFilesChanged: a torrent whose files
// change under the same page and hash is another listing, so the next pass
// makes its check again and gives the cold record.
func TestOwnershipMemoReadsAListingWhoseFilesChanged(t *testing.T) {
	tor := atPage(deferralTorrent(), 21, "")
	var m ownershipMemo
	m.ownership(testCheck(t), evOf([]seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{tor}}}), deferralInfo)
	tor.Files = []seadex.File{{Length: 1 << 30, Name: "Show - S01E02 (1080p) [G].mkv"}}
	changed := []seadex.Entry{{AniListID: 2, Torrents: []seadex.Torrent{tor}}}
	c := testCheck(t)
	got := m.ownership(c, evOf(changed), deferralInfo)
	want := ownershipOf(testCheck(t), changed, deferralInfo)
	if rs := got[ownerKey(2)]; !maps.EqualFunc(got, want, slices.Equal) || len(rs) != 1 || rs[0].Title != "Show S01E02 1080p [G]" || c.reads != 1 {
		t.Errorf("after the files changed the memo gave %+v after %d reads, want the cold %+v, swapped to episode 2, after one read", got, c.reads, want)
	}
}
