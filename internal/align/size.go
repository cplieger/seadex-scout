package align

import "github.com/cplieger/seadex-scout/internal/library"

// sizeStanding is the standing the sizes of files alone prove, ok false when
// they prove none. A group's name does not say which of its releases a file
// is; its exact size does. A unit whose every file has the size of a file of a
// best release is at best, whatever releases they come from; one whose every
// file has the size of another listed release's holds an alt. A mix of both,
// or a file of another size or of an unknown one, leaves the unit to the groups.
func sizeStanding(item *library.Item, held *Held, listing *Listing) (standing Standing, ok bool) {
	files, known := held.Files(item)
	if !known || len(files) == 0 {
		return StandingNoFile, false
	}
	bests := 0
	for _, file := range files {
		switch size := item.FileBytes[file]; {
		case size <= 0:
			return StandingNoFile, false
		case listing.BestSizes[size]:
			bests++
		case !listing.Sizes[size]:
			return StandingNoFile, false
		}
	}
	if bests == len(files) {
		return StandingBest, true
	}
	// A listed file of no size could be any of these.
	return StandingAlt, bests == 0 && !listing.Sizes[0]
}

// unitBySize is sizeStanding of a single unit.
func unitBySize(item *library.Item, held *Held, listing *Listing) (standing Standing, ok bool) {
	if !held.Movie && !everyFilePlaced(item) {
		return StandingNoFile, false
	}
	return sizeStanding(item, held, listing)
}

// seriesBySize is the standing of a whole series whose every counted season's
// sizes prove one (sizeStanding): an alt when one is. One season they do not
// tell leaves the series to the groups.
func seriesBySize(item *library.Item, seasons []int, listing *Listing) (standing Standing, ok bool) {
	if len(seasons) == 0 || !everyFilePlaced(item) {
		return StandingNoFile, false
	}
	standing = StandingBest
	for _, season := range seasons {
		of, proved := sizeStanding(item, &Held{Seasons: []int{season}}, listing)
		if !proved {
			return StandingNoFile, false
		}
		if of == StandingAlt {
			standing = StandingAlt
		}
	}
	return standing, true
}

// everyFilePlaced reports whether each of a series' files is on an episode. One
// on none may be another file of any season.
func everyFilePlaced(item *library.Item) bool {
	placed := make(map[int]bool, len(item.FileBytes))
	for _, held := range item.SeasonEpisodes {
		for _, on := range held {
			placed[on.File] = true
		}
	}
	for file := range item.FileBytes {
		if !placed[file] {
			return false
		}
	}
	return true
}
