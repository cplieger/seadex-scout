package healthstate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/store"
)

// facts are what was last seen of one component, kept as JSON; judge is its
// kind's rule over them.
type facts interface {
	judge(now time.Time) judged
}

// judged is a rule's answer over stored facts: its verdict, when that state
// began where the facts tell it, and the failure behind it: an arr's, or that of the last
// call to another service.
type judged struct {
	since   time.Time
	call    callfail.Failure
	failure *arrwalk.ArrFailure
	Verdict
}

var (
	_ facts = (*ScoutFacts)(nil)
	_ facts = (*ArrFacts)(nil)
	_ facts = (*ArrWatchFacts)(nil)
	_ facts = (*SeaDexFacts)(nil)
	_ facts = (*AniListFacts)(nil)
	_ facts = (*MappingFacts)(nil)
	_ facts = (*IndexerFacts)(nil)
	_ facts = (*ProwlarrFacts)(nil)
	_ facts = (*CredentialsFacts)(nil)
)

func (f *ScoutFacts) judge(now time.Time) judged {
	v, since := Scout(f, now)
	return judged{Verdict: v, since: since}
}

func (f *ArrFacts) judge(time.Time) judged {
	return judged{Verdict: Arr(f), failure: f.Failure}
}

func (f *ArrWatchFacts) judge(time.Time) judged {
	j := judged{Verdict: ArrWatch(f)}
	if f.Failing {
		j.since, j.failure = f.FailingSince, f.Failure
	}
	return j
}

func (f *SeaDexFacts) judge(time.Time) judged { return judged{Verdict: SeaDex(f), call: f.Call} }

func (f *AniListFacts) judge(time.Time) judged { return judged{Verdict: AniList(f), call: f.Call} }

func (f *MappingFacts) judge(now time.Time) judged {
	v, since := Mapping(f, now)
	return judged{Verdict: v, since: since, call: f.Call}
}

func (f *IndexerFacts) judge(time.Time) judged { return judged{Verdict: Indexer(f)} }

func (f *ProwlarrFacts) judge(time.Time) judged { return judged{Verdict: Prowlarr(f), call: f.Call} }

func (f *CredentialsFacts) judge(time.Time) judged { return judged{Verdict: Credentials(f)} }

// decodeFacts reads component id's facts from text.
func decodeFacts(id, text string) (facts, error) {
	kind, _, err := ParseComponentID(id)
	if err != nil {
		return nil, err
	}
	var f facts
	switch kind {
	case KindScout:
		f = &ScoutFacts{}
	case KindArr:
		f = &ArrFacts{}
	case KindArrWatch:
		f = &ArrWatchFacts{}
	case KindSeaDex:
		f = &SeaDexFacts{}
	case KindAniList:
		f = &AniListFacts{}
	case KindMapping:
		f = &MappingFacts{}
	case KindIndexer:
		f = &IndexerFacts{}
	case KindProwlarr:
		f = &ProwlarrFacts{}
	case KindCredentials:
		f = &CredentialsFacts{}
	case KindStore, KindAccess:
		return nil, fmt.Errorf("healthstate: %q is never stored", id)
	}
	return f, json.Unmarshal([]byte(text), f)
}

// ObserveScout writes the scout component from f at now.
func (*Tables) ObserveScout(tx *store.Tx, f *ScoutFacts, now time.Time) error {
	return observe(tx, ComponentID(KindScout, ""), f, now)
}

// ObserveArr writes arr's walk component from f at now; failure is the
// failed walk's class, nil when the walk did not fail. One that says only that nothing was sent
// takes its cause from the watch. The fault of an arr that is Present goes on with the next failed
// walk, unless the watch misses it now.
func (t *Tables) ObserveArr(tx *store.Tx, arr string, f *ArrFacts, failure *arrwalk.ArrFailure, now time.Time) error {
	kept := *f
	if failure != nil {
		watch, _, err := t.ArrWatchFacts(tx.Read(), arr)
		if err != nil {
			return err
		}
		kept.Failure, kept.FailedAt = t.redacted(failure.Because(watch.Failure)), now
		before, err := t.ArrFacts(tx.Read(), arr)
		if err != nil {
			return err
		}
		if kept.FailedRow = 1; before.Heard {
			kept.FailedRow += before.FailedRow
		}
		kept.Present = before.Present && watch.Failure == nil && kept.Failure.Unanswered()
		kept.Heard = kept.Present
	}
	kept.Unread = make([]SeriesFailure, len(f.Unread))
	for i := range f.Unread {
		kept.Unread[i] = SeriesFailure{ArrID: f.Unread[i].ArrID, Failure: *t.redacted(&f.Unread[i].Failure)}
		kept.Unread[i].Failure.Detail = ""
	}
	slices.SortStableFunc(kept.Unread, func(a, b SeriesFailure) int { return cmp.Compare(a.ArrID, b.ArrID) })
	if over := len(kept.Unread) - unreadKept; over > 0 {
		kept.UnreadMore += over
		kept.Unread = kept.Unread[:unreadKept]
	}
	return observe(tx, ComponentID(KindArr, arr), &kept, now)
}

func (t *Tables) redacted(f *arrwalk.ArrFailure) *arrwalk.ArrFailure {
	if f == nil {
		return nil
	}
	return new(f.Redacted(t.redact))
}

// ArrHeard notes that arr has answered its watch in the round that began at the time at, as it
// has at each look since the time since. That ends the fault of a full check that arr did not
// answer, or shows that waiting does not help (ArrFacts.present).
func (t *Tables) ArrHeard(tx *store.Tx, arr string, since, at time.Time) error {
	f, err := t.ArrFacts(tx.Read(), arr)
	if err != nil || !f.unheard(at) {
		return err
	}
	f.Heard, f.Present = true, f.present(since)
	return observe(tx, ComponentID(KindArr, arr), &f, at)
}

// ArrUnheard reports that ArrHeard at the time at would change something.
func (t *Tables) ArrUnheard(r *store.ReadTx, arr string, at time.Time) (bool, error) {
	f, err := t.ArrFacts(r, arr)
	return err == nil && f.unheard(at), err
}

// ObserveArrWatch writes arr's watch component from f at now.
func (t *Tables) ObserveArrWatch(tx *store.Tx, arr string, f ArrWatchFacts, now time.Time) error {
	f.Failure = t.redacted(f.Failure)
	return observe(tx, ComponentID(KindArrWatch, arr), &f, now)
}

// ObserveSeaDex writes SeaDex's component from f at now.
func (*Tables) ObserveSeaDex(tx *store.Tx, f SeaDexFacts, now time.Time) error {
	return observe(tx, ComponentID(KindSeaDex, ""), &f, now)
}

// ObserveAniList writes AniList's component from f at now.
func (*Tables) ObserveAniList(tx *store.Tx, f AniListFacts, now time.Time) error {
	return observe(tx, ComponentID(KindAniList, ""), &f, now)
}

// ObserveMapping writes the mapping component from f, one load's facts, at
// now. The stored facts add what a restarted process no longer knows: when
// the map was last good and when the run of failed loads began.
func (*Tables) ObserveMapping(tx *store.Tx, f MappingFacts, now time.Time) error {
	id := ComponentID(KindMapping, "")
	old, err := factsOf[MappingFacts](tx.Read(), id)
	if err != nil {
		return err
	}
	switch {
	case !f.Refused:
		f.LastGood, f.RunStart = now, time.Time{}
	case old.Refused:
		f.RunStart = old.RunStart
	default:
		f.RunStart = now
	}
	if old.LastGood.After(f.LastGood) {
		f.LastGood = old.LastGood
	}
	return observe(tx, id, &f, now)
}

// ObserveIndexer writes the indexer listener's component from f at now.
func (*Tables) ObserveIndexer(tx *store.Tx, f IndexerFacts, now time.Time) error {
	return observe(tx, ComponentID(KindIndexer, ""), &f, now)
}

// ObserveProwlarr writes Prowlarr scope's component from f at now.
func (*Tables) ObserveProwlarr(tx *store.Tx, scope string, f *ProwlarrFacts, now time.Time) error {
	return observe(tx, ComponentID(KindProwlarr, scope), f, now)
}

// ObserveFeedRefusals writes the credentials component at now, refused when
// a feed request presented no known key in the last 24 hours. An outbound
// key's verdict is its gate's, read when an answer is built (GateReads).
func (*Tables) ObserveFeedRefusals(tx *store.Tx, refused bool, now time.Time) error {
	return observe(tx, ComponentID(KindCredentials, ""), &CredentialsFacts{FeedRefused: refused}, now)
}

// ArrFacts reads arr's stored walk facts, the zero value before its first
// full check.
func (*Tables) ArrFacts(r *store.ReadTx, arr string) (ArrFacts, error) {
	return factsOf[ArrFacts](r, ComponentID(KindArr, arr))
}

// ArrWatchFacts reads arr's stored watch facts; found is false before its
// first tick.
func (*Tables) ArrWatchFacts(r *store.ReadTx, arr string) (f ArrWatchFacts, found bool, err error) {
	return store.One(r, store.Body[ArrWatchFacts], "select facts from health where component = ?", ComponentID(KindArrWatch, arr))
}

// SeaDexFacts reads SeaDex's stored facts.
func (*Tables) SeaDexFacts(r *store.ReadTx) (SeaDexFacts, error) {
	return factsOf[SeaDexFacts](r, ComponentID(KindSeaDex, ""))
}

// AniListFacts reads AniList's stored facts.
func (*Tables) AniListFacts(r *store.ReadTx) (AniListFacts, error) {
	return factsOf[AniListFacts](r, ComponentID(KindAniList, ""))
}

// ProwlarrFacts reads Prowlarr scope's stored facts, the zero value before
// its first observation.
func (*Tables) ProwlarrFacts(r *store.ReadTx, scope string) (ProwlarrFacts, error) {
	return factsOf[ProwlarrFacts](r, ComponentID(KindProwlarr, scope))
}
