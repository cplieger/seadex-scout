package passes

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/seadex-scout/internal/library"
)

// Missing is something a check could not read, as its row tells the checks after it.
type Missing string

// What a check can miss beside a library (MissingLibrary) and a title (MissingTitle).
const (
	MissingSeaDex  Missing = "seadex"
	MissingMap     Missing = "map"
	MissingAniList Missing = "anilist"
	// missingUnknown is of a check that failed before it could tell.
	missingUnknown Missing = "unknown"

	libraryPrefix = "library:"
	titlePrefix   = "title:"
)

// MissingLibrary is arr's whole library.
func MissingLibrary(arr string) Missing { return Missing(libraryPrefix + arr) }

// MissingTitle is one title of arr, and id 0 an arr that listed none.
func MissingTitle(arr string, id int) Missing {
	return Missing(titlePrefix + arr + ":" + strconv.Itoa(id))
}

// MissingWords says in words what a check that ended with missing could not read, "" for
// nothing it told.
func MissingWords(missing []Missing) string {
	var words []string
	add := func(m Missing, word string) {
		if slices.Contains(missing, m) {
			words = append(words, word)
		}
	}
	add(MissingSeaDex, "SeaDex")
	add(MissingMap, "the ID map")
	add(MissingAniList, "AniList")
	for _, arr := range []string{library.ArrSonarr, library.ArrRadarr} {
		name := strings.ToUpper(arr[:1]) + arr[1:]
		add(MissingLibrary(arr), name)
		none, titles := MissingTitle(arr, 0), 0
		add(none, "any title of "+name)
		for _, m := range missing {
			if m != none && strings.HasPrefix(string(m), titlePrefix+arr+":") {
				titles++
			}
		}
		switch titles {
		case 0:
		case 1:
			words = append(words, "a title of "+name)
		default:
			words = append(words, strconv.Itoa(titles)+" titles of "+name)
		}
	}
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

func (r *Record) missing() []Missing {
	if r.Result == ResultOK || len(r.Missing) > 0 {
		return r.Missing
	}
	return []Missing{missingUnknown}
}

const (
	// maxRepeats is how many full checks an arr that comes and goes gets until it was read:
	// each fetches all of SeaDex, and it would get them all day.
	maxRepeats = 4
	// cutRepeats is how many full checks in a row that the end of the process cut short
	// the next start makes good at once.
	cutRepeats = 2
)

// waitAfter is the wait after the nth full check in a row that failed the same way.
func waitAfter(n int) time.Duration {
	if waits := [...]time.Duration{MinInterval, time.Hour, 4 * time.Hour}; n <= len(waits) {
		return waits[n-1]
	}
	return FullCheckInterval
}

// Facts are what the time of the next full check depends on.
type Facts struct {
	// Heard is since when each arr that answers the arr watch does, and Round when the
	// last whole round of that watch began.
	Heard map[string]time.Time
	Round time.Time
	// SeaDexAnswered is when a quick check last reached SeaDex.
	SeaDexAnswered time.Time
	// Saved is when a save last changed what only a full check reads.
	Saved time.Time
	// Fulls are the full checks that began and ended, the newest first.
	Fulls []Record
}

// Next is when the next full check comes by itself, at once for a time that is past.
type Next struct {
	At time.Time
	// Repeat says that it comes for what the last one could not read.
	Repeat bool
	// Owed says that a save asks for it, so a start and a request make up for it at once.
	Owed bool
}

// NextFull is when the next full check comes by itself:
//
//   - A day after the last one, or MinInterval after one somebody cancelled or a save overtook.
//   - Sooner when the last could not read something, unless repeats is false. An arr or SeaDex
//     is read once it answers, and while it answers and still cannot be read after the waits
//     of waitAfter. An arr that was away again is read at once, MinInterval apart at least
//     and maxRepeats times. What nothing tells of is tried after those waits, a title once.
//   - At once after a save that asks for it, MinInterval after the last one began at least.
//   - At once when the end of the process cut the last one short, from the third in a row on
//     after the waits.
func NextFull(f *Facts, repeats bool) Next {
	ended, cut, hold := f.standing()
	var next Next
	switch {
	case len(cut) > cutRepeats:
		next.At = cut[0].Started.Add(waitAfter(len(cut) - cutRepeats))
	case len(cut) == 0 && len(ended) > 0:
		next = f.afterEnded(ended, repeats)
	}
	next.At = latest(next.At, hold)
	return next
}

// standing are the full checks that ran to their end and, when newer than those, the ones the
// end of the process cut short, both the newest first, and until when a check that was
// cancelled or overtaken since holds the next one off.
func (f *Facts) standing() (ended, cut []Record, hold time.Time) {
	for _, r := range f.Fulls {
		switch r.Result {
		case ResultInterrupted:
			if len(ended) == 0 {
				cut = append(cut, r)
			}
		case ResultCancelled, ResultSkipped:
			if len(ended)+len(cut) == 0 {
				hold = latest(hold, r.At.Add(MinInterval))
			}
		case ResultOK, ResultDegraded, ResultFailed:
			ended = append(ended, r)
		}
	}
	return ended, cut, hold
}

func (f *Facts) afterEnded(ended []Record, repeats bool) Next {
	last := &ended[0]
	next := Next{At: last.At.Add(FullCheckInterval)}
	if repeats {
		for _, m := range last.missing() {
			if at, ok := f.again(m, ended); ok && at.Before(next.At) {
				next.At, next.Repeat = at, true
			}
		}
	}
	if f.Saved.After(last.At) {
		next.Owed = true
		if at := latest(f.Saved, last.Started.Add(MinInterval)); at.Before(next.At) {
			next.At, next.Repeat = at, false
		}
	}
	return next
}

// again is when a full check comes again for m, which the last of ended could not read; ok is
// false where only the daily one does.
func (f *Facts) again(m Missing, ended []Record) (at time.Time, ok bool) {
	last, in, repeats := &ended[0], 1, 0
	for ; in < len(ended) && slices.Contains(ended[in].missing(), m); in++ {
		if ended[in-1].Repeat { // for m too, since the one before it lacked m
			repeats++
		}
	}
	arr, whole := strings.CutPrefix(string(m), libraryPrefix)
	switch {
	case whole:
		since, hears := f.Heard[arr]
		if hears && since.After(last.Started) { // it was away
			if repeats > 0 {
				since = latest(since, last.Started.Add(MinInterval))
			}
			return since, repeats < maxRepeats
		}
		at, ok = f.Round, hears && f.Round.After(last.At)
	case m == MissingSeaDex:
		at, ok = f.SeaDexAnswered, f.SeaDexAnswered.After(last.At)
	case strings.HasPrefix(string(m), titlePrefix):
		return last.At.Add(waitAfter(1)), in == 1
	default:
		return last.At.Add(waitAfter(in)), true
	}
	if repeats > 0 { // it answers and cannot be read, and nothing tells when that ends
		at = latest(at, last.At.Add(waitAfter(repeats)))
	}
	return at, ok
}

// FirstPass is the first pass after a start at now: a full check, unless one ended less than
// MinInterval ago or was cut short and NextFull does not ask for one yet, so that a container
// that restarts in a loop does not fetch all of SeaDex each time. Then it is a quick check,
// or a re-evaluate when anotherBuild judged the copies. With noCatalogue the store holds no
// catalogue, as after a restore.
func FirstPass(f *Facts, now time.Time, noCatalogue, anotherBuild bool) Kind {
	ended, cut, _ := f.standing()
	next := NextFull(f, true)
	switch {
	case next.Owed, !now.Before(next.At):
		return KindFull
	case len(cut) == 0 && (noCatalogue || len(ended) == 0 || now.Sub(ended[0].At) >= MinInterval):
		return KindFull
	case anotherBuild:
		return KindReevaluate
	default:
		return KindQuick
	}
}
