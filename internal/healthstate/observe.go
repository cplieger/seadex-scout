package healthstate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// Facts are what was last seen of one component, kept as JSON; judge is its
// kind's rule over them.
type Facts interface {
	judge(now time.Time) judged
}

// judged is a rule's answer over stored facts: its verdict, when that state
// began where the facts tell it, and the arr failure behind it.
type judged struct {
	since   time.Time
	failure *arrwalk.ArrFailure
	Verdict
}

var (
	_ Facts = (*ScoutFacts)(nil)
	_ Facts = (*ArrFacts)(nil)
	_ Facts = (*ArrWatchFacts)(nil)
	_ Facts = (*SeaDexFacts)(nil)
	_ Facts = (*AniListFacts)(nil)
	_ Facts = (*MappingFacts)(nil)
	_ Facts = (*IndexerFacts)(nil)
	_ Facts = (*ProwlarrFacts)(nil)
	_ Facts = (*CredentialsFacts)(nil)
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

func (f *SeaDexFacts) judge(time.Time) judged { return judged{Verdict: SeaDex(f)} }

func (f *AniListFacts) judge(time.Time) judged { return judged{Verdict: AniList(f)} }

func (f *MappingFacts) judge(now time.Time) judged {
	v, since := Mapping(f, now)
	return judged{Verdict: v, since: since}
}

func (f *IndexerFacts) judge(time.Time) judged { return judged{Verdict: Indexer(f)} }

func (f *ProwlarrFacts) judge(time.Time) judged { return judged{Verdict: Prowlarr(f)} }

func (f *CredentialsFacts) judge(time.Time) judged { return judged{Verdict: Credentials(f)} }

// decodeFacts reads component id's facts from text.
func decodeFacts(id, text string) (Facts, error) {
	kind, _, err := ParseComponentID(id)
	if err != nil {
		return nil, err
	}
	var f Facts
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
	case KindStore:
		return nil, fmt.Errorf("healthstate: %q is never stored", id)
	}
	return f, json.Unmarshal([]byte(text), f)
}

// ObserveScout writes the scout component from f at now.
func (*Tables) ObserveScout(tx *store.Tx, f *ScoutFacts, now time.Time) error {
	return observe(tx, ComponentID(KindScout, ""), f, now)
}

// ObserveArr writes arr's walk component from f at now; failure is the
// failed walk's class, nil when the walk did not fail.
func (t *Tables) ObserveArr(tx *store.Tx, arr string, f *ArrFacts, failure *arrwalk.ArrFailure, now time.Time) error {
	kept := *f
	kept.Failure = t.redacted(failure)
	kept.Unread = make([]SeriesFailure, len(f.Unread))
	for i := range f.Unread {
		kept.Unread[i] = SeriesFailure{ArrID: f.Unread[i].ArrID, Failure: *t.redacted(&f.Unread[i].Failure)}
		kept.Unread[i].Failure.Detail = ""
	}
	slices.SortStableFunc(kept.Unread, func(a, b SeriesFailure) int { return cmp.Compare(a.ArrID, b.ArrID) })
	if over := len(kept.Unread) - UnreadKept; over > 0 {
		kept.UnreadMore += over
		kept.Unread = kept.Unread[:UnreadKept]
	}
	return observe(tx, ComponentID(KindArr, arr), &kept, now)
}

func (t *Tables) redacted(f *arrwalk.ArrFailure) *arrwalk.ArrFailure {
	if f == nil {
		return nil
	}
	return new(f.Redacted(t.redact))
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

// OpOutsideSignIn records a sign-in from outside the LAN, the credentials
// component's own write.
var OpOutsideSignIn = store.Op{Name: "credentials.outside_sign_in"}

// ObserveFeedRefusals writes the credentials component at now, refused when
// a feed request presented no known key in the last 24 hours.
func (t *Tables) ObserveFeedRefusals(tx *store.Tx, refused bool, now time.Time) error {
	return t.observeCredentials(tx, now, func(f *CredentialsFacts) { f.FeedRefused = refused })
}

// ObserveSecondFactor judges the credentials component at now against the
// Security part tx holds, in the transaction that saves the part.
func (t *Tables) ObserveSecondFactor(tx *store.Tx, now time.Time) error {
	return t.observeCredentials(tx, now, func(*CredentialsFacts) {})
}

// ObserveOutsideSignIn records at now that username signed in from an
// address neither private nor loopback. While the Security part requires a
// second factor it records nothing.
func (t *Tables) ObserveOutsideSignIn(tx *store.Tx, username string, now time.Time) error {
	return t.observeCredentials(tx, now, func(f *CredentialsFacts) { f.OutsideSignIn = username })
}

// observeCredentials applies change to the stored credentials facts and
// writes them at now with the switch as tx reads it. Each writer changes
// only its own facts, so the feed's watch and a sign-in never undo each
// other. With a second factor required no outside sign-in is kept.
func (t *Tables) observeCredentials(tx *store.Tx, now time.Time, change func(*CredentialsFacts)) error {
	off, err := t.secondFactorOff(tx.Read())
	if err != nil {
		return err
	}
	id := ComponentID(KindCredentials, "")
	f, err := factsOf[CredentialsFacts](tx.Read(), id)
	if err != nil {
		return err
	}
	change(&f)
	if f.SecondFactorOff = off; !off {
		f.OutsideSignIn = ""
	}
	return observe(tx, id, &f, now)
}

// OutsideSignIn reads the account last signed in from outside the LAN while
// the second factor is off, "" for none. An outbound key's verdict is its
// gate's, read when an answer is built (GateReads).
func (*Tables) OutsideSignIn(r *store.ReadTx) (string, error) {
	f, err := factsOf[CredentialsFacts](r, ComponentID(KindCredentials, ""))
	return f.OutsideSignIn, err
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
