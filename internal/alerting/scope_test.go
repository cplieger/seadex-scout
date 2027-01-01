package alerting

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/finding"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/seadex"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var sonarr21 = view.Key{Arr: "sonarr", AniListID: 21}

// storedCopy is a judged copy of AniList id 21 in sonarr: item 7, season 2,
// a Nyaa best by Group and an AnimeBytes best, an alt, and releases r1 and
// r2 (best) and r3 (alt).
func storedCopy(action wire.Action) view.Copy {
	return view.Copy{
		Shape: view.ShapeJudged, Title: "One Piece", Item: 7,
		Judged: view.Judged{
			Verdict: "alt", Action: string(action), Finding: "f1", ReleaseKey: "rk1",
			Scope: view.Scope{Kind: "season", Season: 2},
			Offers: []view.Offer{
				{Release: "r3", Group: "Alt", Tracker: "Nyaa", URL: "https://nyaa.si/view/3", Pos: 0},
				{Release: "r1", Group: "Group", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Pos: 1, Best: true},
				{Release: "r2", Group: "Group", Tracker: "AB", URL: "https://animebytes.tv/torrent/2/group", Pos: 2, Best: true},
			},
			Releases: []view.FeedRelease{{Release: "r1", Best: true}, {Release: "r2", Best: true}, {Release: "r3"}},
		},
	}
}

func (f *ledgerFixture) putCopy(t *testing.T, k view.Key, c *view.Copy, baseline bool) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		_, err := f.src.View.Put(tx, k, c, view.PutOptions{Now: t0, Baseline: baseline})
		return err
	})
}

func (f *ledgerFixture) deleteCopy(t *testing.T, k view.Key) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error {
		_, err := f.src.View.Delete(tx, k)
		return err
	})
}

func (f *ledgerFixture) gateKeys(t *testing.T, at time.Time, keys ...view.Key) {
	t.Helper()
	f.gateScope(t, Scope{Now: at, Copies: keys})
}

func (f *ledgerFixture) gateScope(t *testing.T, s Scope) {
	t.Helper()
	f.write(t, func(tx *store.Tx) error { return f.t.Gate(tx, s) })
}

func TestGateReadsTheStoredCopy(t *testing.T) {
	t.Run("a firing copy's labels come from its row, its arr item and the public URL", func(t *testing.T) {
		f := newLedger(t)
		f.write(t, func(tx *store.Tx) error {
			err := f.src.Inputs.PutLibraryItem(tx, &library.Item{Arr: "sonarr", ArrID: 7, Title: "One Piece", ArrURL: "http://sonarr:8989/series/one-piece"})
			return err
		})
		f.publicURL = "https://scout.example"
		c := storedCopy(wire.ActionBetterRelease)
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		k, r := one(t, f)
		want := Release{
			Class: betterRelease, AniListID: 21, Arr: "sonarr", Season: 2, Title: "One Piece",
			RecommendedGroup: "Group", NyaaURL: "https://nyaa.si/view/1",
			ABTracker: "AB", ABURL: "https://animebytes.tv/torrent/2/group",
			SeadexURL: "https://seadex.moe/21/", ArrURL: "http://sonarr:8989/series/one-piece",
			EntryURL: "https://scout.example/entry/21#sonarr", Action: "better_release",
			ReleaseKey: finding.ReleaseKey([]string{"", "r1", "r2"}),
		}
		if r.Labels != want.labels(want.Finding()) {
			t.Errorf("labels\n%+v\nwant\n%+v", r.Labels, want.labels(want.Finding()))
		}
		if k != want.Finding() {
			t.Errorf("key %v, want the finding identity's %v", k, want.Finding())
		}
		if len(r.Releases) != 2 || r.Releases[0] != "r1" || r.Releases[1] != "r2" {
			t.Errorf("releases %v, want the best releases [r1 r2]", r.Releases)
		}
	})

	t.Run("the line says how the copy was matched and judged", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionNewerRevision)
		c.Judged.MatchedBy, c.Judged.Tier, c.Judged.Approx = "anilist", "alt", true
		c.Judged.Scope = view.Scope{Kind: "episodes", Episodes: []view.Episode{{Season: 1, Episode: 11}, {Season: 1, Episode: 12}, {Season: 2, Episode: 1}}}
		c.Judged.Holds.Revision = "v1"
		c.Judged.Headline = view.Headline{
			Release: "r1", URL: "https://nyaa.si/view/1", Link: "https://nyaa.si/view/1", Tracker: "Nyaa", Group: "Group", Revision: "v2",
			Kind: "remux", Resolution: "1080p", Bytes: 30, CurrentBytes: 10,
		}
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		_, r := one(t, f)
		want := Match{
			Scope: "episodes", Episodes: "S01E11-E12, S02E01", EpisodesCount: 3, MatchedBy: "anilist", Tier: "alt", Approx: true, Revision: "v1", RecommendedRevision: "v2",
			Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Resolution: "1080p", Kind: "remux", Groups: []string{"Group"}, AltGroups: []string{"Alt"},
			URLs: []string{"https://nyaa.si/view/1", "https://animebytes.tv/torrent/2/group"}, Bytes: 30, CurrentBytes: 10,
		}
		if !reflect.DeepEqual(r.Facts.Match, want) {
			t.Errorf("the match\n%+v\nwant\n%+v", r.Facts.Match, want)
		}
		if args := want.lineArgs("newer_revision"); !slices.Contains(args, any("size_change_bytes")) || !slices.Contains(args, any(int64(20))) {
			t.Errorf("the line has %v, want a change of size of 20 bytes", args)
		}
	})

	t.Run("a list of episodes has an end, and the line says how many there are", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionBetterRelease)
		c.Judged.Scope = view.Scope{Kind: "episodes"}
		for i := range 600 { // every other one, so no two are a range
			c.Judged.Scope.Episodes = append(c.Judged.Scope.Episodes, view.Episode{Season: 1, Episode: 2 * i})
		}
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		_, r := one(t, f)
		if m := r.Facts.Match; len(m.Episodes) > logattr.MaxTextBytes+len(logattr.TruncMarker) || !strings.HasSuffix(m.Episodes, logattr.TruncMarker) || !slices.Contains(m.lineArgs("better_release"), any(600)) {
			t.Errorf("%d bytes of episodes, %d of them: %.60s", len(m.Episodes), m.EpisodesCount, m.Episodes)
		}
	})

	t.Run("another address of the same release is no news", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionBetterRelease)
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		k, first := one(t, f)
		c.Judged.Offers[2].URL = "https://animebytes.tv/torrents.php?id=1&torrentid=2"
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0.Add(time.Hour), sonarr21)
		if again, r := one(t, f); again != k || r.AnnouncedAt != first.AnnouncedAt {
			t.Errorf("the row %+v under %v, want the one of before: %+v under %v", r, again, first, k)
		}
	})

	t.Run("another file that is no better is no news", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionBetterRelease)
		c.Judged.Holds.Groups = []string{"First"}
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		k, first := one(t, f)
		c.Judged.Finding, c.Judged.Holds.Groups = "f2", []string{"Second"}
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0.Add(time.Hour), sonarr21)
		if again, r := one(t, f); again != k || r.AnnouncedAt != first.AnnouncedAt || r.ResolvedAt != 0 || r.Labels != first.Labels {
			t.Errorf("the row %+v under %v, want the one of before with its labels: %+v under %v", r, again, first, k)
		} else if !slices.Equal(r.Facts.HeldGroups, []string{"Second"}) {
			t.Errorf("its line would name the held groups %q, want those of today", r.Facts.HeldGroups)
		}
	})

	t.Run("recommended_group and seadex_tags describe the headline release", func(t *testing.T) {
		const hash = "0123456789abcdef0123456789abcdef01234567"
		headline := seadex.Torrent{
			ReleaseGroup: "Group", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", InfoHash: hash,
			IsBest: true, DualAudio: true, Files: []seadex.File{{Name: "[Group] One Piece - 01v2 (BD Remux 1080p FLAC).mkv", Length: 1}},
		}
		crossPost := seadex.Torrent{
			ReleaseGroup: "Group", Tracker: "AB", URL: "https://animebytes.tv/torrents.php?id=1&torrentid=10", InfoHash: hash,
			IsBest: true, Files: headline.Files,
		}
		sameGroup := seadex.Torrent{ReleaseGroup: "Group", Tracker: "Nyaa", URL: "https://nyaa.si/view/5", IsBest: true, Files: []seadex.File{{Name: "[Group] One Piece - 01 (WEB 720p HEVC).mkv", Length: 1}}}
		other := seadex.Torrent{ReleaseGroup: "Other", Tracker: "Nyaa", URL: "https://nyaa.si/view/4", IsBest: true, Files: []seadex.File{{Name: "[Other] One Piece - 01 (WEB 720p HEVC).mkv", Length: 1}}}
		catalogued := []seadex.Torrent{other, crossPost, sameGroup, headline}
		id := func(tr seadex.Torrent) string { return finding.ReleaseIdentity(tr.InfoHash, tr.URL) }
		recorded := view.Headline{
			Release: id(headline), URL: headline.URL, Link: headline.URL, Tracker: "Nyaa", Group: "Group", Revision: "v2",
		}
		for name, tc := range map[string]struct {
			action    wire.Action
			catalogue []seadex.Torrent
			headline  view.Headline
			group     string
			want      string
		}{
			"a better release":                       {wire.ActionBetterRelease, catalogued, recorded, "Group", "best · remux · 1080p · dual-audio"},
			"a newer revision":                       {wire.ActionNewerRevision, catalogued, recorded, "Group", "newer-revision · v2 · remux · 1080p · dual-audio"},
			"a headline gone from the catalogue":     {wire.ActionBetterRelease, []seadex.Torrent{other, sameGroup}, recorded, "Group", "best"},
			"a headline gone beside its hash's twin": {wire.ActionBetterRelease, []seadex.Torrent{other, crossPost, sameGroup}, recorded, "Group", "best"},
			"no headline":                            {wire.ActionBetterRelease, catalogued, view.Headline{}, "Other", "best"},
		} {
			t.Run(name, func(t *testing.T) {
				f := newLedger(t)
				f.write(t, func(tx *store.Tx) error {
					_, err := f.src.Inputs.PutEntries(tx, []seadex.Entry{{AniListID: 21, Torrents: tc.catalogue}})
					return err
				})
				c := storedCopy(tc.action)
				c.Judged.Headline = tc.headline
				c.Judged.Offers = []view.Offer{
					{Group: "Other", Tracker: "Nyaa", URL: other.URL, Pos: 0, Best: true},
					{Group: "Group", Tracker: "AB", URL: crossPost.URL, Pos: 1, Best: true},
					{Group: "Group", Tracker: "Nyaa", URL: sameGroup.URL, Pos: 2, Best: true},
					{Group: "Group", Tracker: "Nyaa", URL: headline.URL, Pos: 3, Best: true},
				}
				c.Judged.Releases = []view.FeedRelease{{Release: id(other), Best: true}, {Release: id(headline), Best: true}, {Release: id(sameGroup), Best: true}}
				f.putCopy(t, sonarr21, &c, false)
				f.gateKeys(t, t0, sonarr21)
				_, r := one(t, f)
				if r.Labels.RecommendedGroup != tc.group || r.Labels.SeadexTags != tc.want {
					t.Errorf("recommended_group %q, seadex_tags %q; want %q and %q", r.Labels.RecommendedGroup, r.Labels.SeadexTags, tc.group, tc.want)
				}
				wantHash := ""
				if strings.Contains(tc.want, "remux") { // the headline is in the catalogue
					wantHash = hash
				}
				if err := f.st.View(t.Context(), func(r *store.ReadTx) error {
					got, err := store.Value[string](r, "select coalesce(facts ->> 'info_hash', '') from alerts")
					if got != wantHash {
						t.Errorf("the finding's info hash is %q, want %q", got, wantHash)
					}
					return err
				}); err != nil {
					t.Error(err)
				}
			})
		}
	})

	unplaced := func() view.Copy {
		c := storedCopy(wire.ActionNoneNotJudged)
		c.Judged.Verdict, c.Judged.Finding = "unattributed", ""
		c.Judged.PlaceCause, c.Judged.OrderName = "order_not_in_order", "2009 Order"
		c.Judged.Unplaced = []view.Headline{{Release: "r1", Group: "Group", Tracker: "Nyaa", Link: "https://nyaa.si/view/1"}}
		return c
	}
	t.Run("a copy in an order SeaDex does not map to is told once for each recommendation", func(t *testing.T) {
		f := newLedger(t)
		c := unplaced()
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		k, r := one(t, f)
		want := Release{Class: Unverifiable, AniListID: 21, Arr: "sonarr", ReleaseKey: finding.ReleaseKey([]string{"r1"})}
		if k != want.Finding() {
			t.Errorf("key %v, want that of what SeaDex recommends, %v", k, want.Finding())
		}
		if r.Labels.Cause != "order_not_in_order" || r.Labels.Order != "2009 Order" || r.Labels.RecommendedGroup != "Group" || !strings.HasPrefix(r.Labels.SeadexTags, "unverifiable") {
			t.Errorf("labels %+v, want the cause, the order, the group and the word unverifiable", r.Labels)
		}

		c.Judged.PlaceCause, c.Judged.OrderName, c.Judged.OrderType = "order_no_sonarr_id", "", "alternate"
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0.Add(time.Hour), sonarr21)
		if _, again := one(t, f); again.ResolvedAt != 0 || again.Labels != r.Labels {
			t.Errorf("after another cause the row is %+v, want it as it was", again)
		}

		c.Judged.Releases = append(c.Judged.Releases, view.FeedRelease{Release: "r9", Best: true})
		c.Judged.Unplaced = append(c.Judged.Unplaced, view.Headline{Release: "r9", Group: "New", Tracker: "Nyaa", Link: "https://nyaa.si/view/9"})
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0.Add(2*time.Hour), sonarr21)
		rows := f.rows(t)
		next := rows[(&Release{Class: Unverifiable, AniListID: 21, Arr: "sonarr", ReleaseKey: finding.ReleaseKey([]string{"r1", "r9"})}).Finding()]
		if len(rows) != 2 || rows[k].ResolvedAt == 0 || next.Labels.RecommendedGroup != "New" || next.Labels.NyaaURL != "https://nyaa.si/view/9" {
			t.Errorf("after a new recommendation the ledger holds %+v, want the old one resolved and one that names New", rows)
		}
	})

	t.Run("an unplaced copy links the release it names alone, on each tracker that has it", func(t *testing.T) {
		f := newLedger(t)
		c := unplaced()
		c.Judged.Unplaced = []view.Headline{
			{Release: "r1", Group: "Group", Tracker: "Nyaa", Link: "https://nyaa.si/view/1"},
			{Release: "r1", Group: "Group", Tracker: "AB", Link: "https://animebytes.tv/torrent/9/group"},
			{Release: "r2", Group: "Second", Tracker: "AB", Link: "https://animebytes.tv/torrent/2/group"},
		}
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		if _, r := one(t, f); r.Labels.NyaaURL != "https://nyaa.si/view/1" || r.Labels.ABURL != "https://animebytes.tv/torrent/9/group" {
			t.Errorf("links %q and %q, want both of r1", r.Labels.NyaaURL, r.Labels.ABURL)
		}
	})

	t.Run("an order Sonarr gives no name is told by its type", func(t *testing.T) {
		f := newLedger(t)
		c := unplaced()
		c.Judged.OrderName, c.Judged.OrderType = "", "dvd"
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		if _, r := one(t, f); r.Labels.Order != "dvd" {
			t.Errorf("order %q, want dvd", r.Labels.Order)
		}
	})

	t.Run("a series that gets an order SeaDex does not map to tells nothing old", func(t *testing.T) {
		f := newLedger(t)
		before := storedCopy(wire.ActionNoneAtBest)
		f.putCopy(t, sonarr21, &before, false)
		f.gateKeys(t, t0, sonarr21)
		c := unplaced()
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0.Add(time.Hour), sonarr21)
		if _, r := one(t, f); !r.Forfeited {
			t.Errorf("row %+v, want it forfeited", r)
		}
	})

	t.Run("what else is not compared is not told", func(t *testing.T) {
		for name, change := range map[string]func(*view.Judged){
			"no episode in any order":  func(j *view.Judged) { j.PlaceCause = "not_placed" },
			"the aired order":          func(j *view.Judged) { j.PlaceCause, j.OrderName = "", "" },
			"nothing the filters keep": func(j *view.Judged) { j.Unplaced = nil },
			"a group nobody names":     func(j *view.Judged) { j.Action = string(wire.ActionUnverifiable) },
		} {
			f := newLedger(t)
			c := unplaced()
			change(&c.Judged)
			f.putCopy(t, sonarr21, &c, false)
			f.gateKeys(t, t0, sonarr21)
			if rows := f.rows(t); len(rows) != 0 {
				t.Errorf("%s: the ledger holds %+v, want nothing", name, rows)
			}
		}
	})

	t.Run("a baseline copy is forfeited", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionBetterRelease)
		f.putCopy(t, sonarr21, &c, true)
		f.gateKeys(t, t0, sonarr21)
		if _, r := one(t, f); !r.Forfeited {
			t.Errorf("row %+v, want forfeited", r)
		}
	})

	t.Run("a copy of an entry the scope ignores fires nothing", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionBetterRelease)
		f.putCopy(t, sonarr21, &c, false)
		f.gateScope(t, Scope{Now: t0, Copies: []view.Key{sonarr21}, Ignore: map[int]struct{}{21: {}}})
		if rows := f.rows(t); len(rows) != 0 {
			t.Errorf("ledger holds %+v, want nothing for an ignored entry", rows)
		}
	})

	t.Run("a kept copy keeps its finding open", func(t *testing.T) {
		f := newLedger(t)
		c := storedCopy(wire.ActionBetterRelease)
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0, sonarr21)
		c.Shape, c.KeptReason, c.KeptFrom = view.ShapeKept, "arr_unreadable", t0
		f.putCopy(t, sonarr21, &c, false)
		f.gateKeys(t, t0.Add(time.Hour), sonarr21)
		if _, r := one(t, f); r.ResolvedAt != 0 {
			t.Errorf("row %+v, want the kept copy's finding still open", r)
		}
	})

	for name, leave := range map[string]func(*ledgerFixture){
		"deleted": func(f *ledgerFixture) { f.deleteCopy(t, sonarr21) },
		"hidden": func(f *ledgerFixture) {
			f.putCopy(t, sonarr21, &view.Copy{Shape: view.ShapeHidden, HiddenReason: "filtered", Title: "One Piece"}, false)
		},
		"quiet": func(f *ledgerFixture) {
			c := storedCopy(wire.ActionNoneAtBest)
			f.putCopy(t, sonarr21, &c, false)
		},
	} {
		t.Run("a "+name+" copy resolves its open finding", func(t *testing.T) {
			f := newLedger(t)
			c := storedCopy(wire.ActionBetterRelease)
			f.putCopy(t, sonarr21, &c, false)
			f.gateKeys(t, t0, sonarr21)
			leave(f)
			at := t0.Add(time.Hour)
			f.gateKeys(t, at, sonarr21)
			if _, r := one(t, f); r.ResolvedAt != store.MillisOf(at) {
				t.Errorf("row %+v, want resolved at %v", r, at)
			}
		})
	}
}

// labelledCopy is storedCopy with its best offers led by group Alpha on every
// tracker, and a recorded headline by group Head on headlineTracker that no
// first-best rule picks.
func labelledCopy(headlineTracker, headlineLink string) view.Copy {
	c := storedCopy(wire.ActionBetterRelease)
	c.Judged.Offers = []view.Offer{
		{Group: "Alpha", Tracker: "AnimeTosho", URL: "https://animetosho.xyz/view/alpha.1", Pos: 0, Best: true},
		{Group: "Alpha", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Pos: 1, Best: true},
		{Group: "Alpha", Tracker: "AB", URL: "https://animebytes.tv/torrent/2/group", Pos: 2, Best: true},
		{Group: "Head", Tracker: headlineTracker, URL: headlineLink, Pos: 3, Best: true},
	}
	c.Judged.Headline = view.Headline{
		Release: finding.ReleaseIdentity("", headlineLink), URL: headlineLink, Link: headlineLink,
		Tracker: headlineTracker, Group: "Head",
	}
	return c
}

func TestFrozenLabelSources(t *testing.T) {
	f := newLedger(t)
	f.write(t, func(tx *store.Tx) error {
		if err := f.src.Inputs.PutLibraryItem(tx, &library.Item{Arr: "sonarr", ArrID: 7, Title: "One Piece", ArrURL: "http://sonarr:8989/series/one-piece"}); err != nil {
			return err
		}
		_, err := f.src.Inputs.PutEntries(tx, []seadex.Entry{{AniListID: 21, Torrents: []seadex.Torrent{
			{ReleaseGroup: "Alpha", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", IsBest: true, Files: []seadex.File{{Name: "[Alpha] One Piece - 01 (WEB 720p HEVC).mkv", Length: 1}}},
			{ReleaseGroup: "Head", Tracker: "Nyaa", URL: "https://nyaa.si/view/9", IsBest: true, DualAudio: true, Files: []seadex.File{{Name: "[Head] One Piece - 01 (BD Remux 1080p FLAC).mkv", Length: 1}}},
		}}})
		return err
	})
	f.publicURL = "https://scout.example"
	c := labelledCopy("Nyaa", "https://nyaa.si/view/9")
	f.putCopy(t, sonarr21, &c, false)
	f.gateKeys(t, t0, sonarr21)
	_, r := one(t, f)

	sources := []struct{ label, source, want string }{
		{"class", "the copy's action", "better_release"},
		{"al_id", "the copy's key", "21"},
		{"arr", "the copy's key", "sonarr"},
		{"season", "the copy's scope", "2"},
		{"finding_id", "the copy and what its finding recommends", keyOf(21, "sonarr", recommended(&c.Judged))},
		{"title", "the copy", "One Piece"},
		{"recommended_group", "the headline row", "Head"},
		{"public_tracker", "the headline row, which holds the public slot", ""},
		{"ab_tracker", "the first AnimeBytes best offer, the headline being elsewhere", "AB"},
		{"seadex_url", "the entry", "https://seadex.moe/21/"},
		{"arr_url", "the copy's library item", "http://sonarr:8989/series/one-piece"},
		{"nyaa_url", "the headline row", "https://nyaa.si/view/9"},
		{"public_url", "the headline row, which holds the public slot", ""},
		{"ab_url", "the first AnimeBytes best offer, the headline being elsewhere", "https://animebytes.tv/torrent/2/group"},
		{"entry_url", "the public URL setting", "https://scout.example/entry/21#sonarr"},
		{"seadex_tags", "the headline row's catalogue torrent", "best · remux · 1080p · dual-audio"},
		{"cause", "the copy, unverifiable only", ""},
		{"order", "the copy, unverifiable only", ""},
	}
	names, got := labelNames(), r.Labels.values()
	if len(sources) != len(names) {
		t.Fatalf("the table lists %d labels, the family has %d: give every label its source", len(sources), len(names))
	}
	for i, s := range sources {
		if names[i] != s.label {
			t.Fatalf("row %d is %q, want the family's label %q", i, s.label, names[i])
		}
		if got[i] != s.want {
			t.Errorf("%s = %q, want %q from %s", s.label, got[i], s.want, s.source)
		}
	}
}

func TestHeadlineLinkTakesItsTrackersSlot(t *testing.T) {
	type links struct{ nyaa, public, publicTracker, ab, abTracker string }
	for name, tc := range map[string]struct {
		tracker, link string
		want          links
	}{
		"on Nyaa":       {"Nyaa", "https://nyaa.si/view/9", links{nyaa: "https://nyaa.si/view/9", ab: "https://animebytes.tv/torrent/2/group", abTracker: "AB"}},
		"on AnimeBytes": {"AB", "https://animebytes.tv/torrent/9/group", links{nyaa: "https://nyaa.si/view/1", ab: "https://animebytes.tv/torrent/9/group", abTracker: "AB"}},
		"on AnimeTosho": {"AnimeTosho", "https://animetosho.xyz/view/head.9", links{public: "https://animetosho.xyz/view/head.9", publicTracker: "AnimeTosho", ab: "https://animebytes.tv/torrent/2/group", abTracker: "AB"}},
		"with no link":  {"Nyaa", "", links{nyaa: "https://nyaa.si/view/1", ab: "https://animebytes.tv/torrent/2/group", abTracker: "AB"}},
		"on an unknown": {"Elsewhere", "https://elsewhere.example/9", links{nyaa: "https://nyaa.si/view/1", ab: "https://animebytes.tv/torrent/2/group", abTracker: "AB"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLedger(t)
			c := labelledCopy(tc.tracker, tc.link)
			f.putCopy(t, sonarr21, &c, false)
			f.gateKeys(t, t0, sonarr21)
			_, r := one(t, f)
			l := r.Labels
			if got := (links{l.NyaaURL, l.PublicURL, l.PublicTracker, l.ABURL, l.ABTracker}); got != tc.want {
				t.Errorf("links %+v, want %+v", got, tc.want)
			}
		})
	}
}
