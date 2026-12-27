package view

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"pgregory.net/rapid"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("view.copies", func(t *testing.T) { storetest.CanonicalProperty[copyRow](t, genCopyRow) })
	t.Run("view.view_meta", func(t *testing.T) { storetest.CanonicalProperty[metaRow](t, nil) })
}

var small = rapid.IntRange(0, 6)

var genEpisodes = rapid.SliceOfN(rapid.Custom(func(t *rapid.T) Episode {
	return Episode{Season: small.Draw(t, "season"), Episode: small.Draw(t, "episode")}
}), 0, 4)

var genJudged = rapid.Custom(func(t *rapid.T) Judged {
	offers := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) Offer {
		return Offer{
			Group: rapid.String().Draw(t, "group"), Tracker: rapid.String().Draw(t, "tracker"),
			URL:   rapid.String().Draw(t, "url"),
			Bytes: rapid.Int64().Draw(t, "bytes"), CurrentBytes: rapid.Int64().Draw(t, "current"),
			Best: rapid.Bool().Draw(t, "best"),
		}
	}), 0, 4).Draw(t, "offers")
	for i := range offers {
		offers[i].Pos = i
	}
	releases := rapid.SliceOfNDistinct(rapid.Custom(func(t *rapid.T) FeedRelease {
		return FeedRelease{
			Release: rapid.String().Draw(t, "release"), Item: rapid.String().Draw(t, "item"), Best: rapid.Bool().Draw(t, "best"),
		}
	}), 0, 4, func(r FeedRelease) string { return r.Release }).Draw(t, "releases")
	return Judged{
		Verdict: rapid.String().Draw(t, "verdict"), Qualifier: rapid.String().Draw(t, "qualifier"),
		Withheld: rapid.String().Draw(t, "withheld"), PlaceCause: rapid.String().Draw(t, "place_cause"),
		OrderType: rapid.String().Draw(t, "order_type"), OrderName: rapid.String().Draw(t, "order_name"),
		Numbering: rapid.String().Draw(t, "numbering"), ReleaseKey: rapid.String().Draw(t, "release_key"),
		Action: rapid.String().Draw(t, "action"), Tier: rapid.String().Draw(t, "tier"),
		ActionReason: rapid.String().Draw(t, "action_reason"), Filter: rapid.String().Draw(t, "filter"),
		Finding: rapid.String().Draw(t, "finding"), MatchedBy: rapid.String().Draw(t, "matched_by"),
		Holds: Holds{
			Revision: rapid.String().Draw(t, "revision"), Groups: rapid.SliceOf(rapid.String()).Draw(t, "groups"),
			Bytes: rapid.Int64().Draw(t, "held_bytes"), Episodes: small.Draw(t, "episodes"), Specials: small.Draw(t, "specials"),
			BytesKnown: rapid.Bool().Draw(t, "bytes_known"), EpisodesKnown: rapid.Bool().Draw(t, "episodes_known"),
			SpecialsKnown: rapid.Bool().Draw(t, "specials_known"),
		},
		Scope: Scope{
			Kind: rapid.String().Draw(t, "kind"), Episodes: genEpisodes.Draw(t, "scope_episodes"),
			Season: small.Draw(t, "season"), Of: small.Draw(t, "of"), Placed: small.Draw(t, "placed"),
		},
		Aired:       genEpisodes.Draw(t, "aired"),
		Offers:      offers,
		Releases:    releases,
		StaleInputs: store.Millis(rapid.Int64().Draw(t, "stale")),
		Monitored:   rapid.Bool().Draw(t, "monitored"),
	}
})

var genCopyRow = rapid.Custom(func(t *rapid.T) copyRow {
	return copyRow{
		Shape:        rapid.SampledFrom([]Shape{ShapeJudged, ShapeHidden, ShapeKept}).Draw(t, "shape"),
		LastChange:   rapid.SampledFrom([]LastChange{ChangeAdded, ChangeFound, ChangeVerdict}).Draw(t, "last"),
		Title:        rapid.String().Draw(t, "title"),
		HiddenReason: rapid.String().Draw(t, "hidden_reason"),
		KeptReason:   rapid.String().Draw(t, "kept_reason"),
		Judged:       genJudged.Draw(t, "judged"),
		StateSince:   store.Millis(rapid.Int64().Draw(t, "since")),
		KeptFrom:     store.Millis(rapid.Int64().Draw(t, "kept_from")),
		StateSeq:     rapid.Uint64().Draw(t, "seq"),
		Version:      rapid.Uint64().Draw(t, "version"),
		Item:         rapid.Uint64().Draw(t, "item"),
		Year:         small.Draw(t, "year"),
		Baseline:     rapid.Bool().Draw(t, "baseline"),
	}
})
