package server

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestFindingRead: a finding reads open, then resolved with its time, and with
// the facts of when it was told although the copy has changed since. A text an
// upstream wrote is made safe, and a link no browser may follow is left out.
func TestFindingRead(t *testing.T) {
	f := newReadsFixture(t)
	seedLibrary(t, f)
	f.gate(t, readsT0, frierenKey)
	path := "/api/findings/" + findingOf(t, f)
	want := wire.Finding{
		AnnouncedAt: readsT0, Finding: wire.FindingID(findingOf(t, f)), ALID: frieren, Arr: wire.ArrSonarr, Season: 1,
		Title: "Frieren ", Action: wire.ActionBetterRelease, RecommendedGroup: "Best", HeldGroups: []string{"SubsPlease"},
		SeaDexURL: "https://seadex.moe/154587/", Tags: []string{}, Links: []wire.FindingLink{},
	}
	read := func(t *testing.T, want *wire.Finding) {
		t.Helper()
		var got wire.Finding
		if w := f.get(t, path, &got); w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
		}
		if got.Wire == 0 {
			t.Error("the answer has no envelope")
		}
		got.Envelope = wire.Envelope{}
		if !reflect.DeepEqual(got, *want) {
			t.Errorf("GET %s =\n%+v\nwant\n%+v", path, got, *want)
		}
	}
	t.Run("open", func(t *testing.T) { read(t, &want) })

	resolved := readsT0.Add(time.Hour)
	f.write(t, func(tx *store.Tx) error {
		c := frierenCopy()
		c.Title, c.Judged.Action, c.Judged.Holds.Groups = "Renamed", string(wire.ActionNoneAtBest), []string{"Best"}
		_, err := f.rd.View.Put(tx, frierenKey, c, view.PutOptions{Now: resolved})
		return err
	})
	f.gate(t, resolved, frierenKey)
	want.ResolvedAt = &resolved
	t.Run("resolved, with the facts it was told with", func(t *testing.T) { read(t, &want) })
}

// TestFindingReadLinks: the links of a finding whose copy has some, and why an
// unverifiable one could not be told.
func TestFindingReadLinks(t *testing.T) {
	f := newReadsFixture(t)
	k := view.Key{Arr: "sonarr", AniListID: frieren}
	f.write(t, func(tx *store.Tx) error {
		c := frierenCopy()
		c.Judged.Action, c.Judged.PlaceCause, c.Judged.OrderName = string(wire.ActionNoneNotJudged), "order_not_in_order", "DVD Order"
		c.Judged.Unplaced = []view.Headline{
			{Release: "r1", Group: "Best", Tracker: "Nyaa", Link: "https://nyaa.si/view/1"},
			{Release: "r1", Group: "Best", Tracker: "AB", Link: "https://animebytes.tv/torrent/2/group"},
		}
		c.Judged.Offers = []view.Offer{
			{Group: "Best", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Best: true},
			{Group: "Best", Tracker: "AB", URL: "https://animebytes.tv/torrent/2/group", Pos: 1, Best: true},
		}
		_, err := f.rd.View.Put(tx, k, c, view.PutOptions{Now: readsT0})
		return err
	})
	f.gate(t, readsT0, k)
	var got wire.Finding
	if w := f.get(t, "/api/findings/"+findingOf(t, f), &got); w.Code != http.StatusOK {
		t.Fatalf("the read = %d %s", w.Code, w.Body)
	}
	links := []wire.FindingLink{{Tracker: "Nyaa", URL: "https://nyaa.si/view/1"}, {Tracker: "AB", URL: "https://animebytes.tv/torrent/2/group"}}
	if !reflect.DeepEqual(got.Links, links) || got.PlaceCause != wire.PlaceOrderNotInOrder || got.OrderName != "DVD Order" {
		t.Errorf("links %+v, cause %q, order %q; want %+v, order_not_in_order and DVD Order", got.Links, got.PlaceCause, got.OrderName, links)
	}
}
