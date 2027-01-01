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
// nothing it told, and whether that is more than one thing.
func MissingWords(missing []Missing) (words string, many bool) {
	var parts []string
	add := func(m Missing, word string) {
		if slices.Contains(missing, m) {
			parts = append(parts, word)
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
			parts = append(parts, "1 title of "+name)
		default:
			many = true
			parts = append(parts, strconv.Itoa(titles)+" titles of "+name)
		}
	}
	if len(parts) < 2 {
		return strings.Join(parts, ""), many
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1], true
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
	// maxCutWait: whoever has repaired what ends the process should not wait until tomorrow.
	maxCutWait = 4 * time.Hour
)

// waitAfter is the wait after the nth full check in a row that lacked something.
func waitAfter(n int) time.Duration {
	if waits := [...]time.Duration{MinInterval, time.Hour, 4 * time.Hour}; n <= len(waits) {
		return waits[n-1]
	}
	return FullCheckInterval
}

// Facts are what the time of the next full check depends on.
type Facts struct {
	// Heard is since when each arr that answers the arr watch does, and Round when the last
	// round of each that is over began.
	Heard, Round map[string]time.Time
	// SeaDexAnswered is when a quick check last reached SeaDex.
	SeaDexAnswered time.Time
	// Saved is when a save last changed what only a full check reads.
	Saved time.Time
	// NoCatalogue says that the store holds no catalogue, as after a restore, which keeps
	// the full checks: their data is gone.
	NoCatalogue bool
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
//   - A day after the last one that ran to its end.
//   - Sooner when that one could not read something, unless repeats is false. An arr or
//     SeaDex is read once it answers, and while it answers and still cannot be read after the
//     waits of waitAfter. An arr that was away again is read at once, MinInterval apart at
//     least. What nothing tells of is tried after those waits, a title once. Every repeat in
//     a row counts, whatever each lacked, and maxRepeats is the most for an arr's returns.
//   - At once after a save that asks for it, MinInterval after the last one began at least.
//   - MinInterval after one began that a save overtook.
//   - Not for what a check that somebody cancelled was to make good, and not before
//     MinInterval after that one; then, where the store holds no catalogue.
//   - At once when the end of the process cut the last one short, from the third in a row on
//     after the waits, maxCutWait at most, or after a save as above.
func NextFull(f *Facts, repeats bool) Next {
	ended, cut := f.standing()
	switch {
	case cut > cutRepeats:
		began := f.Fulls[0].Started
		return f.owed(Next{At: began.Add(min(waitAfter(cut-cutRepeats), maxCutWait))}, began)
	case cut > 0 || len(f.Fulls) == 0:
		return Next{}
	}
	last := &f.Fulls[0]
	var next Next
	if len(ended) > 0 {
		next = f.afterEnded(ended, repeats && last.Result != ResultCancelled)
	}
	switch last.Result {
	case ResultSkipped:
		next.At, next.Repeat = last.Started.Add(MinInterval), last.Repeat
	case ResultCancelled:
		if f.NoCatalogue {
			next.At = time.Time{}
		}
		next.At = latest(next.At, last.At.Add(MinInterval))
		next.Owed = f.Saved.After(last.At) // it was cancelled for what was saved before
	case ResultOK, ResultDegraded, ResultFailed, ResultInterrupted:
	}
	return next
}

// standing are the full checks that ran to their end, the newest first, and how many since the
// last that ended in any other way the end of the process cut short.
func (f *Facts) standing() (ended []Record, cut int) {
	for i := range f.Fulls {
		if f.Fulls[i].RanToEnd() {
			ended = append(ended, f.Fulls[i])
		}
	}
	return ended, leading(f.Fulls, func(r *Record) bool { return r.Result == ResultInterrupted })
}

// leading is how many of runs, from the newest on, are as is says.
func leading(runs []Record, is func(*Record) bool) int {
	for i := range runs {
		if !is(&runs[i]) {
			return i
		}
	}
	return len(runs)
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
	return f.owed(next, last.Started)
}

// owed is next, or sooner when a save came after the last full check began, which can have
// read what was in force before.
func (f *Facts) owed(next Next, began time.Time) Next {
	if !f.Saved.After(began) {
		return next
	}
	next.Owed = true
	if at := latest(f.Saved, began.Add(MinInterval)); at.Before(next.At) {
		next.At, next.Repeat = at, false
	}
	return next
}

// again is when a full check comes again for m, which the last of ended could not read; ok is
// false where only the daily one does.
func (f *Facts) again(m Missing, ended []Record) (at time.Time, ok bool) {
	last := &ended[0]
	in := leading(ended, func(r *Record) bool { return slices.Contains(r.missing(), m) })
	row := leading(ended, func(r *Record) bool { return r.Repeat })
	forM := 0 // those before a daily check too
	for i := range in - 1 {
		if ended[i].Repeat {
			forM++
		}
	}
	arr, whole := strings.CutPrefix(string(m), libraryPrefix)
	switch {
	case whole:
		since, hears := f.Heard[arr]
		if hears && since.After(last.Started) { // it was away
			if forM > 0 {
				since = latest(since, last.Started.Add(MinInterval))
			}
			return since, row < maxRepeats
		}
		at, ok = f.Round[arr], hears && f.Round[arr].After(last.At)
	case m == MissingSeaDex:
		at, ok = f.SeaDexAnswered, f.SeaDexAnswered.After(last.At)
	case strings.HasPrefix(string(m), titlePrefix):
		return last.At.Add(waitAfter(1 + row)), in == 1
	default:
		return last.At.Add(waitAfter(max(in, 1+row))), true
	}
	// It answers and cannot be read, and nothing tells when that ends. A repeat for something
	// else does not hold the first one for m.
	if n := max(forM, row-1); n > 0 {
		at = latest(at, last.At.Add(waitAfter(n)))
	}
	return at, ok
}

// FirstPass is the first pass after a start at now: a full check, unless one ended less than
// MinInterval ago or was cut short and NextFull does not ask for one yet, so that a container
// that restarts in a loop does not fetch all of SeaDex each time. Then it is a quick check,
// or a re-evaluate when anotherBuild judged the copies.
func FirstPass(f *Facts, now time.Time, anotherBuild bool) Request {
	ended, cut := f.standing()
	next := NextFull(f, true)
	first := Request{Kind: KindQuick, Source: SourceTimer}
	switch {
	case next.Owed, !now.Before(next.At):
		first.Kind, first.Repeat = KindFull, next.Repeat && !now.Before(next.At)
	case cut == 0 && (f.NoCatalogue || len(ended) == 0 || now.Sub(ended[0].At) >= MinInterval):
		first.Kind = KindFull
	case anotherBuild:
		first.Kind = KindReevaluate
	}
	return first
}
