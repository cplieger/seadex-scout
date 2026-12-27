package healthstate

import (
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/seadex-scout/internal/store"
)

// readObs is the read an observation made of its component's upstream, as
// the row keeps it. An empty State is an observation that read nothing,
// such as the quick check's SeaDex latches, so the stored read stands.
type readObs struct {
	State  measure.ReadState `json:"state,omitempty"`
	Reason string            `json:"reason,omitempty"`
	AsOf   store.Millis      `json:"as_of,omitempty"`
}

var readWhole = readObs{State: measure.ReadComplete}

// arrRead is the read f's walk made, none before the first full check.
func arrRead(f *ArrFacts) readObs {
	switch {
	case !f.Configured:
		return readObs{}
	case f.Walk == WalkComplete:
		return readWhole
	case f.Walk == WalkPartial:
		return readObs{State: measure.ReadPartial, Reason: reasonWalkPartial}
	case f.Walk == WalkFailed:
		return readObs{State: measure.ReadBlind, Reason: reasonWalkFailed}
	case f.Walk == WalkEmpty:
		return readObs{State: measure.ReadBlind, Reason: reasonWalkEmpty}
	default:
		return readObs{}
	}
}

// seadexRead is the read f's catalogue fetch made, none when f fetched no
// catalogue.
func seadexRead(f *SeaDexFacts) readObs {
	switch {
	case !f.Fetched:
		return readObs{}
	case f.LastFailed:
		return readObs{State: measure.ReadBlind, Reason: reasonFetchFailed}
	default:
		return readWhole
	}
}

// next is the read stored after o's observation at now, with old the stored
// one: only a complete read moves AsOf, as measure.Read.Cut keeps it.
func (o readObs) next(old readObs, now store.Millis) readObs {
	switch o.State {
	case "":
		return old
	case measure.ReadComplete:
		return readObs{State: measure.ReadComplete, AsOf: now}
	default:
		return readObs{State: o.State, Reason: o.Reason, AsOf: old.AsOf}
	}
}
