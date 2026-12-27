package main

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// alertLedgerFile closes the daemon, lists its file, and composes it again
// over the same file with o, as a restart does. ledger.alerts is left out of
// the change feed, so the file is the one place its writes show.
func (p *passHarness) alertLedgerFile(t *testing.T, o harnessOptions) []byte {
	t.Helper()
	p.close(t)
	dump := dumpFile(t, p.deps.path)
	p.compose(t, o)
	return dump
}

func ledgerLines(dump []byte) string { return bucketLines(dump, bucketOf(store.LedgerAlerts)) }

// rowsOf are a listing's ledger.alerts rows by "arr/al_id".
func rowsOf(t *testing.T, dump []byte) map[string][]alertRow {
	t.Helper()
	out := map[string][]alertRow{}
	for _, r := range alertRows(t, dump) {
		k := fmt.Sprintf("%s/%d", r.Arr, r.AniListID)
		out[k] = append(out[k], r)
	}
	return out
}

func findingKey(k view.Key) string { return fmt.Sprintf("%s/%d", k.Arr, k.AniListID) }

var findingLabel = regexp.MustCompile(`^[0-9a-f]{12}$`)

// TestAlertGating drives each case of the export gating through the
// composed daemon: the publish and the settings and triage routes write
// ledger.alerts, and each case is read back from /metrics and from the
// file's rows.
func TestAlertGating(t *testing.T) {
	o := harnessOptions{}
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, o)
	owner := p.ownerSession(t, time.Now())
	f := skipFixture()
	firstFullCheck(t, p, &f)
	s1, s2 := f.copies[0].key(), f.copies[1].key()
	m1, m2 := f.copies[2].key(), f.copies[3].key()

	check := func(t *testing.T) {
		t.Helper()
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
			t.Fatalf("the full check = %+v, want a clean pass", rep)
		}
	}
	full := func(t *testing.T) {
		t.Helper()
		p.clock.advance(time.Hour)
		check(t)
	}
	hold := func(k view.Key, group string) {
		for i := range f.copies {
			if f.copies[i].key() == k {
				f.copies[i].Group = group
			}
		}
		up.setLibrary(f.copies)
	}
	curate := func(id int, group string, page int) {
		title := fixtureCopy{ID: id}.title()
		up.editEntry(id, p.clock.now(), func(e *seadex.Entry) {
			b := &e.Torrents[0]
			b.ReleaseGroup, b.URL = group, fmt.Sprintf("https://nyaa.si/view/%d", page)
			b.Files[0].Name = fmt.Sprintf("%s - 01 [%s].mkv", title, group)
		})
	}
	series := func(t *testing.T, k view.Key) (metricSample, bool) {
		t.Helper()
		s, ok := p.scrape(t).releaseFindings()[findingKey(k)]
		return s, ok
	}

	t.Run("a baseline exports nothing", func(t *testing.T) {
		if got := p.scrape(t).releaseFindings(); len(got) != 0 {
			t.Errorf("release findings after the first full check = %v, want none", got)
		}
	})

	t.Run("a quiet pass writes nothing", func(t *testing.T) {
		before := ledgerLines(p.alertLedgerFile(t, o))
		full(t)
		p.clock.advance(time.Hour)
		if rep := p.run(t.Context(), passes.KindQuick); rep.Failed {
			t.Fatalf("the quick check = %+v, want a clean pass", rep)
		}
		if after := ledgerLines(p.alertLedgerFile(t, o)); after != before {
			t.Errorf("ledger.alerts after a full and a quick check that judged nothing new:\n%s\nwant it unchanged:\n%s", after, before)
		}
	})

	var labels1 map[string]string
	t.Run("a newly firing finding exports 1 with its labels", func(t *testing.T) {
		curate(1, "Newer", 9001)
		full(t)
		got := p.scrape(t).releaseFindings()
		s, ok := got[findingKey(s1)]
		if !ok || s.value != 1 || len(got) != 1 {
			t.Fatalf("release findings = %v, want series 1's new finding alone at 1", got)
		}
		want := map[string]string{
			"class": "better_release", "al_id": "1", "arr": "sonarr", "title": "Series 1",
			"recommended_group": "Newer", "nyaa_url": "https://nyaa.si/view/9001",
		}
		for name, v := range want {
			if s.labels[name] != v {
				t.Errorf("label %s = %q, want %q", name, s.labels[name], v)
			}
		}
		if !findingLabel.MatchString(s.labels["finding"]) || s.labels["entry_url"] != "" {
			t.Errorf("finding %q, entry_url %q; want 12 hex digits and no entry link with no public URL", s.labels["finding"], s.labels["entry_url"])
		}
		labels1 = s.labels
	})

	t.Run("a title, arr URL or public URL change keeps the labels", func(t *testing.T) {
		up.mu.Lock()
		up.findSeries(1).Title = "Series 1 Renamed"
		up.mu.Unlock()
		p.saveSettings(t, &settings.Security{PublicURL: "https://seadex.example.com"})
		p.saveSettings(t, &settings.Connections{
			Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL, PublicURL: "https://sonarr.example.com"},
			Radarr: settings.Arr{Enabled: true, URL: up.radarr.URL},
		})
		full(t)
		if title := p.copies(t)[s1].Title; title != "Series 1 Renamed" {
			t.Fatalf("the copy's title = %q, want the arr's new title", title)
		}
		if u := p.libraryItems(t, library.ArrSonarr)[1].ArrURL; !strings.HasPrefix(u, "https://sonarr.example.com") {
			t.Fatalf("the stored arr link = %q, want the new public Sonarr URL", u)
		}
		if s, ok := series(t, s1); !ok || s.value != 1 || !maps.Equal(s.labels, labels1) {
			t.Errorf("series 1's finding = %+v (present %t), want it at 1 with its first labels %v", s, ok, labels1)
		}
	})

	t.Run("a resolved finding exports 0 for 12 hours, then nothing", func(t *testing.T) {
		hold(s1, "Newer")
		full(t)
		if a := p.copies(t)[s1].Judged.Action; alerted(a) {
			t.Fatalf("series 1 holding the new best is judged %q, want no finding", a)
		}
		if s, ok := series(t, s1); !ok || s.value != 0 || !maps.Equal(s.labels, labels1) {
			t.Errorf("at the resolve: %+v (present %t), want 0 with its labels", s, ok)
		}
		p.clock.advance(12*time.Hour - time.Minute)
		if s, ok := series(t, s1); !ok || s.value != 0 {
			t.Errorf("a minute before 12 hours: %+v (present %t), want 0", s, ok)
		}
		p.clock.advance(time.Minute)
		if s, ok := series(t, s1); ok {
			t.Errorf("12 hours after the resolve: %+v, want no series", s)
		}
	})

	t.Run("a resolved finding that returns exports nothing", func(t *testing.T) {
		before := ledgerLines(p.alertLedgerFile(t, o))
		hold(s1, bestGroup)
		full(t)
		if a := p.copies(t)[s1].Judged.Action; !alerted(a) {
			t.Fatalf("series 1 back on its old release is judged %q, want its finding again", a)
		}
		if s, ok := series(t, s1); ok {
			t.Errorf("the returned finding exports %+v, want nothing", s)
		}
		if after := ledgerLines(p.alertLedgerFile(t, o)); after != before {
			t.Errorf("ledger.alerts after the finding returned:\n%s\nwant it unchanged:\n%s", after, before)
		}
	})

	t.Run("a forfeited finding that returns exports nothing", func(t *testing.T) {
		before := ledgerLines(p.alertLedgerFile(t, o))
		hold(s2, bestGroup)
		full(t)
		hold(s2, otherGroup)
		full(t)
		if a := p.copies(t)[s2].Judged.Action; !alerted(a) {
			t.Fatalf("series 2 back on its old release is judged %q, want its finding again", a)
		}
		if s, ok := series(t, s2); ok {
			t.Errorf("the returned forfeited finding exports %+v, want nothing", s)
		}
		if after := ledgerLines(p.alertLedgerFile(t, o)); after != before {
			t.Errorf("ledger.alerts after the forfeited finding left and returned:\n%s\nwant it unchanged:\n%s", after, before)
		}
	})

	ignore := fmt.Sprintf("/api/v1/settings/filters/ignore/%d", m1.AniListID)
	var ignoredAt time.Time
	t.Run("an ignore resolves the entry's finding and an unignore exports none", func(t *testing.T) {
		curate(m1.AniListID, "Newer", 9101)
		full(t)
		s, ok := series(t, m1)
		if !ok || s.value != 1 {
			t.Fatalf("movie 1001's new finding = %+v (present %t), want 1", s, ok)
		}
		if want := "https://seadex.example.com/entry/1001#radarr"; s.labels["entry_url"] != want {
			t.Errorf("entry_url = %q, want %q from the saved public URL", s.labels["entry_url"], want)
		}
		decodeAnswer[wire.IgnoreSaved](t, "PUT ignore", p.call(t, owner, http.MethodPut, ignore, nil), http.StatusOK)
		ignoredAt = p.clock.now()
		if s, ok := series(t, m1); !ok || s.value != 0 {
			t.Errorf("after the ignore: %+v (present %t), want 0", s, ok)
		}
		before := ledgerLines(p.alertLedgerFile(t, o))
		decodeAnswer[wire.IgnoreSaved](t, "DELETE ignore", p.call(t, owner, http.MethodDelete, ignore, nil), http.StatusOK)
		if after := ledgerLines(p.alertLedgerFile(t, o)); after != before {
			t.Errorf("ledger.alerts after the unignore:\n%s\nwant it unchanged:\n%s", after, before)
		}
		full(t)
		if a := p.copies(t)[m1].Judged.Action; !alerted(a) {
			t.Fatalf("movie 1001 is judged %q after the unignore, want its finding", a)
		}
		if s, ok := series(t, m1); !ok || s.value != 0 {
			t.Errorf("after the unignore and a full check: %+v (present %t), want 0", s, ok)
		}
	})

	t.Run("a dismissal and a Show again write nothing", func(t *testing.T) {
		curate(s2.AniListID, "Newer", 9002)
		full(t)
		if s, ok := series(t, s2); !ok || s.value != 1 {
			t.Fatalf("series 2's new finding = %+v (present %t), want 1", s, ok)
		}
		dump := p.alertLedgerFile(t, o)
		rows := rowsOf(t, dump)[findingKey(s2)]
		if len(rows) != 1 || rows[0].Forfeited || rows[0].AnnouncedAt != p.clock.now().UnixMilli() {
			t.Errorf("series 2's rows = %+v, want only its new finding, announced now: the full check that found the forfeited release gone pruned its key", rows)
		}
		before := ledgerLines(dump)
		c2 := p.copies(t)[s2]
		decodeAnswer[wire.Dismissal](t, "PUT dismissal", p.dismiss(t, owner, s2, c2.ReleaseKey()), http.StatusOK)
		if w := p.call(t, owner, http.MethodDelete, dismissalPath(s2), nil); w.Code != http.StatusNoContent {
			t.Fatalf("Show again = %d %s, want 204", w.Code, w.Body)
		}
		if after := ledgerLines(p.alertLedgerFile(t, o)); after != before {
			t.Errorf("ledger.alerts after a dismissal and a Show again:\n%s\nwant it unchanged:\n%s", after, before)
		}
		if s, ok := series(t, s2); !ok || s.value != 1 {
			t.Errorf("after the dismissal and Show again: %+v (present %t), want 1", s, ok)
		}
	})

	t.Run("a gone key is pruned 12 hours after its resolve, a forfeited one at once", func(t *testing.T) {
		up.editEntry(m1.AniListID, p.clock.now(), func(e *seadex.Entry) { *e = fixtureEntry(m1.AniListID, gib) })
		full(t)
		goneAt := p.clock.now()
		rows := rowsOf(t, p.alertLedgerFile(t, o))
		if r := rows[findingKey(m1)]; len(r) != 1 || r[0].ResolvedAt != ignoredAt.UnixMilli() || r[0].GoneAt != goneAt.UnixMilli() {
			t.Errorf("movie 1001's rows = %+v, want its key resolved at the ignore (%d) and marked gone now (%d), kept", r, ignoredAt.UnixMilli(), goneAt.UnixMilli())
		}
		p.clock.advance(ignoredAt.Add(12*time.Hour - time.Minute).Sub(p.clock.now()))
		check(t)
		if s, ok := series(t, m1); !ok || s.value != 0 {
			t.Errorf("a full check a minute before 12 hours: %+v (present %t), want its 0 kept", s, ok)
		}
		p.clock.advance(time.Minute)
		check(t)
		p.close(t)
		rows = rowsOf(t, dumpFile(t, p.deps.path))
		if r, ok := rows[findingKey(m1)]; ok {
			t.Errorf("movie 1001's rows = %+v, want none: a full check 12 hours after the resolve found its release gone", r)
		}
		if r := rows[findingKey(s1)]; len(r) != 1 || r[0].ResolvedAt == 0 || r[0].GoneAt != 0 {
			t.Errorf("series 1's rows = %+v, want its resolved key kept: SeaDex still lists its release", r)
		}
		if r := rows[findingKey(m2)]; len(r) != 1 || !r[0].Forfeited {
			t.Errorf("movie 1002's rows = %+v, want its baseline forfeit kept: SeaDex still lists its release", r)
		}
	})
}

// TestAlertGatingKeepsAStoodCopysFinding pins that a full check which skips
// an arr leaves that arr's open findings alone: a stood copy that neither the
// mapping nor the fetch names any more is neither judged nor deleted, so the
// view still shows it alerted and the ledger keeps its key open until a
// check reads it.
func TestAlertGatingKeepsAStoodCopysFinding(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := skipFixture()
	firstFullCheck(t, p, &f)
	s1 := f.copies[0].key()
	full := func(t *testing.T, skipped int) {
		t.Helper()
		p.clock.advance(time.Hour)
		if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != skipped {
			t.Fatalf("the full check = %+v, want a pass that skipped %d arrs", rep, skipped)
		}
	}
	row := func(t *testing.T) alertRow {
		t.Helper()
		rows := rowsOf(t, p.alertLedgerFile(t, harnessOptions{}))[findingKey(s1)]
		if len(rows) != 1 {
			t.Fatalf("series 1's rows = %+v, want its one finding", rows)
		}
		return rows[0]
	}

	up.editEntry(s1.AniListID, p.clock.now(), func(e *seadex.Entry) {
		b := &e.Torrents[0]
		b.ReleaseGroup, b.URL = "Newer", "https://nyaa.si/view/9001"
		b.Files[0].Name = fmt.Sprintf("%s - 01 [Newer].mkv", fixtureCopy{ID: s1.AniListID}.title())
	})
	full(t, 0)
	if s, ok := p.scrape(t).releaseFindings()[findingKey(s1)]; !ok || s.value != 1 {
		t.Fatalf("series 1's new finding = %+v (present %t), want 1", s, ok)
	}

	up.failSonarrList(http.StatusInternalServerError, "database is locked")
	up.setMappingRelease(t, fixtureDocument([]int{2, 1001, 1002}), "v2026.11.02")
	up.mu.Lock()
	up.catalogue = slices.DeleteFunc(up.catalogue, func(r fakeRecord) bool { return r.entry.AniListID == s1.AniListID })
	up.mu.Unlock()
	full(t, 1)
	if a := p.copies(t)[s1].Judged.Action; !alerted(a) {
		t.Fatalf("series 1's stood copy is judged %q, want it still alerted", a)
	}
	if s, ok := p.scrape(t).releaseFindings()[findingKey(s1)]; !ok || s.value != 1 {
		t.Errorf("while Sonarr is skipped: %+v (present %t), want 1, as the view shows", s, ok)
	}
	if r := row(t); r.ResolvedAt != 0 || r.GoneAt == 0 {
		t.Errorf("series 1's row = %+v, want open and marked gone", r)
	}

	up.failSonarrList(0, "")
	full(t, 0)
	if c, ok := p.copies(t)[s1]; ok && alerted(c.Judged.Action) {
		t.Fatalf("series 1's copy is judged %q once Sonarr is read, want no finding", c.Judged.Action)
	}
	if s, ok := p.scrape(t).releaseFindings()[findingKey(s1)]; !ok || s.value != 0 {
		t.Errorf("after the check that read Sonarr: %+v (present %t), want 0", s, ok)
	}
	if r := row(t); r.ResolvedAt != p.clock.now().UnixMilli() {
		t.Errorf("series 1's row = %+v, want resolved by the check that read Sonarr", r)
	}
}

// TestAlertGatingLabelsTheHeadlineRelease pins that recommended_group,
// seadex_tags and the headline's tracker link describe the release the
// finding recommends, the one compare chose: the highest-resolution best the
// filters and the AnimeBytes toggle keep, or for a newer revision the newer
// revision of the group the copy holds.
func TestAlertGatingLabelsTheHeadlineRelease(t *testing.T) {
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{}}
	for _, id := range []int{1, 2, 3, 4, 5, 6, 7, 8, 1001} {
		f.copies = append(f.copies, fixtureCopy{ID: id, Group: bestGroup, Size: gib})
		f.entries[id] = gib
	}
	firstFullCheck(t, p, &f)

	best := func(group, url, name string, dualAudio bool) seadex.Torrent {
		return seadex.Torrent{
			Tracker: "Nyaa", URL: url, IsBest: true, ReleaseGroup: group, DualAudio: dualAudio,
			Files: []seadex.File{{Name: name, Length: gib}},
		}
	}
	onAnimeBytes := func(tr seadex.Torrent) seadex.Torrent {
		tr.Tracker = "AnimeBytes"
		return tr
	}
	const hash = "0123456789abcdef0123456789abcdef01234567"
	crossPost := onAnimeBytes(best("Twin", "https://animebytes.tv/torrents.php?id=8&torrentid=80", "[Twin] Series 8 - 01 (BD Remux 1080p).mkv", false))
	crossPost.InfoHash = hash
	twin := best("Twin", "https://nyaa.si/view/801", "[Twin] Series 8 - 01 (BD Remux 1080p).mkv", true)
	twin.InfoHash = hash
	cases := []struct {
		name, group, tags, nyaa string
		torrents                []seadex.Torrent
		id                      int
	}{
		{
			name: "a group SeaDex lists with a trailing space", id: 1, group: "Trim", tags: "best · remux · 1080p · dual-audio", nyaa: "https://nyaa.si/view/101",
			torrents: []seadex.Torrent{best("Trim ", "https://nyaa.si/view/101", "[Trim] Series 1 - 01 (BD Remux 1080p).mkv", true)},
		},
		{
			name: "a best with no group", id: 2, group: "NOGRP", tags: "unverifiable · remux · 1080p", nyaa: "https://nyaa.si/view/201",
			torrents: []seadex.Torrent{best("", "https://nyaa.si/view/201", "Series 2 - 01 (BD Remux 1080p).mkv", false)},
		},
		{
			name: "a better AnimeBytes best the toggle hides, listed before its group's Nyaa encode", id: 3, group: "Pair", tags: "best · 720p", nyaa: "https://nyaa.si/view/301",
			torrents: []seadex.Torrent{
				onAnimeBytes(best("Pair", "https://animebytes.tv/torrents.php?id=3&torrentid=30", "[Pair] Series 3 - 01 (BD Remux 1080p).mkv", true)),
				best("Pair", "https://nyaa.si/view/301", "[Pair] Series 3 - 01 (WEB 720p).mkv", false),
			},
		},
		{
			name: "a 720p encode listed before its group's v2 remux", id: 4, group: bestGroup, tags: "newer-revision · v2 · remux · 1080p · dual-audio", nyaa: "https://nyaa.si/view/402",
			torrents: []seadex.Torrent{
				best(bestGroup, "https://nyaa.si/view/401", "[Best] Series 4 - 01 (WEB 720p x265).mkv", false),
				best(bestGroup, "https://nyaa.si/view/402", "[Best] Series 4 - 01v2 (BD Remux 1080p).mkv", true),
			},
		},
		{
			name: "a first-listed best of another group at a lower resolution", id: 5, group: "Beta", tags: "best · remux · 1080p", nyaa: "https://nyaa.si/view/502",
			torrents: []seadex.Torrent{
				best("Alpha", "https://nyaa.si/view/501", "[Alpha] Series 5 - 01 (WEB 720p).mkv", false),
				best("Beta", "https://nyaa.si/view/502", "[Beta] Series 5 - 01 (BD Remux 1080p).mkv", false),
			},
		},
		{
			name: "a hashless best SeaDex lists over http", id: 6, group: "Plain", tags: "best · remux · 1080p · dual-audio", nyaa: "https://nyaa.si/view/601",
			torrents: []seadex.Torrent{best("Plain", "http://nyaa.si/view/601", "[Plain] Series 6 - 01 (BD Remux 1080p).mkv", true)},
		},
		{
			name: "a hashless best SeaDex lists as a relative path", id: 7, group: "Rooted", tags: "best · remux · 1080p · dual-audio", nyaa: "https://nyaa.si/view/701",
			torrents: []seadex.Torrent{best("Rooted", "/view/701", "[Rooted] Series 7 - 01 (BD Remux 1080p).mkv", true)},
		},
		{
			name: "an AnimeBytes cross-post of the headline's info hash listed first", id: 8, group: "Twin", tags: "best · remux · 1080p · dual-audio", nyaa: "https://nyaa.si/view/801",
			torrents: []seadex.Torrent{crossPost, twin},
		},
	}
	for i := range cases {
		up.editEntry(cases[i].id, p.clock.now(), func(e *seadex.Entry) { e.Torrents = cases[i].torrents })
	}
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the full check = %+v, want a clean pass", rep)
	}
	exported := p.scrape(t).releaseFindings()
	for i := range cases {
		c := &cases[i]
		t.Run(c.name, func(t *testing.T) {
			s, ok := exported[findingKey(view.Key{Arr: library.ArrSonarr, AniListID: c.id})]
			if !ok || s.value != 1 {
				t.Fatalf("series %d's finding = %+v (present %t), want it exported at 1", c.id, s, ok)
			}
			if s.labels["recommended_group"] != c.group || s.labels["seadex_tags"] != c.tags {
				t.Errorf("recommended_group %q, seadex_tags %q; want %q and %q", s.labels["recommended_group"], s.labels["seadex_tags"], c.group, c.tags)
			}
			if s.labels["nyaa_url"] != c.nyaa || s.labels["ab_url"] != "" {
				t.Errorf("nyaa_url %q, ab_url %q; want %q and none, as AnimeBytes is off", s.labels["nyaa_url"], s.labels["ab_url"], c.nyaa)
			}
		})
	}
}

// TestAlertGatingNewerRevisionBehindAFilter pins that a newer revision of the
// group a copy holds, listed only behind a content filter or the AnimeBytes
// toggle, is none_filtered naming that filter and exports nothing, and that
// once the filter allows it the finding's labels describe that one torrent.
func TestAlertGatingNewerRevisionBehindAFilter(t *testing.T) {
	o := harnessOptions{}
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, o)
	f := libraryFixture{entries: map[int]int64{}}
	for _, id := range []int{1, 2, 1001} {
		f.copies = append(f.copies, fixtureCopy{ID: id, Group: bestGroup, Size: gib})
		f.entries[id] = gib
	}
	firstFullCheck(t, p, &f)

	const abURL = "https://animebytes.tv/torrents.php?id=9&torrentid=90"
	torrent := func(tracker, url, name string) seadex.Torrent {
		return seadex.Torrent{Tracker: tracker, URL: url, IsBest: true, ReleaseGroup: bestGroup, Files: []seadex.File{{Name: name, Length: gib}}}
	}
	onAB := view.Key{Arr: library.ArrSonarr, AniListID: 1}
	remux := view.Key{Arr: library.ArrSonarr, AniListID: 2}
	up.editEntry(1, p.clock.now(), func(e *seadex.Entry) {
		e.Torrents = []seadex.Torrent{
			torrent("AnimeBytes", abURL, "[Best] Series 1 - 01v2 (BD Remux 1080p).mkv"),
			torrent("Nyaa", "https://nyaa.si/view/101", "[Best] Series 1 - 01 (BD 1080p x264).mkv"),
		}
	})
	up.editEntry(2, p.clock.now(), func(e *seadex.Entry) {
		e.Torrents = []seadex.Torrent{
			torrent("Nyaa", "https://nyaa.si/view/202", "[Best] Series 2 - 01v2 (BD Remux 1080p).mkv"),
			torrent("Nyaa", "https://nyaa.si/view/201", "[Best] Series 2 - 01 (BD 1080p x264).mkv"),
		}
	})
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed || len(rep.Skipped) != 0 {
		t.Fatalf("the full check = %+v, want a clean pass", rep)
	}
	judged := func(t *testing.T, k view.Key, action, filter string) {
		t.Helper()
		if j := p.copies(t)[k].Judged; j.Action != action || j.Filter != filter {
			t.Errorf("series %d is judged %q filter %q, want %q filter %q", k.AniListID, j.Action, j.Filter, action, filter)
		}
	}
	labels := func(t *testing.T, k view.Key, tags, slot, url string) {
		t.Helper()
		s, ok := p.scrape(t).releaseFindings()[findingKey(k)]
		if !ok || s.value != 1 {
			t.Fatalf("series %d's finding = %+v (present %t), want it exported at 1", k.AniListID, s, ok)
		}
		if s.labels["recommended_group"] != bestGroup || s.labels["seadex_tags"] != tags || s.labels[slot] != url {
			t.Errorf("recommended_group %q, seadex_tags %q, %s %q; want %q, %q and %q",
				s.labels["recommended_group"], s.labels["seadex_tags"], slot, s.labels[slot], bestGroup, tags, url)
		}
	}

	t.Run("a newer revision only on AnimeBytes with AnimeBytes off", func(t *testing.T) {
		judged(t, onAB, string(wire.ActionNoneFiltered), "animebytes")
		if s, ok := p.scrape(t).releaseFindings()[findingKey(onAB)]; ok {
			t.Errorf("series 1 exports %+v, want nothing", s)
		}
		if rows := rowsOf(t, p.alertLedgerFile(t, o))[findingKey(onAB)]; len(rows) != 0 {
			t.Errorf("series 1's ledger.alerts rows = %+v, want none", rows)
		}
	})
	t.Run("a newer revision that is a remux with remux kept", func(t *testing.T) {
		judged(t, remux, string(wire.ActionNewerRevision), "")
		labels(t, remux, "newer-revision · v2 · remux · 1080p", "nyaa_url", "https://nyaa.si/view/202")
	})
	t.Run("a newer revision that is a remux with remux excluded", func(t *testing.T) {
		p.saveSettings(t, &settings.Filters{ExcludeRemux: true})
		judged(t, remux, string(wire.ActionNoneFiltered), "remux")
	})
	t.Run("a newer revision only on AnimeBytes with AnimeBytes on", func(t *testing.T) {
		p.saveSettings(t, &settings.Filters{AnimeBytes: true})
		judged(t, onAB, string(wire.ActionNewerRevision), "")
		labels(t, onAB, "newer-revision · v2 · remux · 1080p", "ab_url", abURL)
	})
}
