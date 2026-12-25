package align

import "github.com/cplieger/seadex-scout/internal/library"

// Withholding names why Decide withholds e's comparison on item, WithheldNone
// when it makes it: Sonarr's AniList ids excluding the entry withhold a
// season or whole-series one, a translated season included. The ids are
// series metadata a failed placeholder keeps, so they hold there too, except
// that an entry placed on episodes of its season is not withheld on a
// placeholder: the listing it lacks could place it on part of the season,
// which is exempt. A copy its series' order does not place is judged by where
// the aired order puts it.
func Withholding(item *library.Item, e *Entry) WithholdReason {
	return withholding(item, e, Translate(item, e))
}
