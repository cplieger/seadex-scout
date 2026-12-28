package healthstate

import (
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpOutsideSignIn records a sign-in from outside the LAN, the credentials
// component's own write.
var OpOutsideSignIn = store.Op{Name: "credentials.outside_sign_in", Kind: store.KindObserve}

// SecondFactorSwitch reads whether the Security part, as r holds it, has
// the second factor off. The part owns the switch; the credentials
// component reads it at every judgement and stores no copy.
type SecondFactorSwitch func(r *bolttable.ReadTx) (off bool, err error)

type credentialsObs struct {
	OutsideSignIn string `json:"outside_sign_in,omitempty"`
	FeedRefused   bool   `json:"feed_refused,omitempty"`
}

func (o *credentialsObs) facts(secondFactorOff bool) CredentialsFacts {
	return CredentialsFacts{FeedRefused: o.FeedRefused, SecondFactorOff: secondFactorOff, OutsideSignIn: o.OutsideSignIn}
}

// ObserveFeedRefusals writes the credentials component at now, refused when
// a feed request presented no known key in the last 24 hours.
func (t *Tables) ObserveFeedRefusals(tx *store.Tx, refused bool, now time.Time) (Verdict, error) {
	return t.observeCredentials(tx, now, func(o *credentialsObs) { o.FeedRefused = refused })
}

// ObserveSecondFactor judges the credentials component at now against the
// Security part tx holds, in the transaction that saves the part.
func (t *Tables) ObserveSecondFactor(tx *store.Tx, now time.Time) (Verdict, error) {
	return t.observeCredentials(tx, now, func(*credentialsObs) {})
}

// ObserveOutsideSignIn records at now that username signed in from an
// address neither private nor loopback. While the Security part requires a
// second factor it records nothing.
func (t *Tables) ObserveOutsideSignIn(tx *store.Tx, username string, now time.Time) (Verdict, error) {
	return t.observeCredentials(tx, now, func(o *credentialsObs) { o.OutsideSignIn = username })
}

// observeCredentials applies change to the stored credentials facts and
// judges them at now with the switch as tx reads it, so a reset health
// namespace is judged right at its first observation. Each writer changes
// only its own facts, so the feed's watch and a sign-in never undo each other.
// With a second factor required no outside sign-in is kept.
func (t *Tables) observeCredentials(tx *store.Tx, now time.Time, change func(*credentialsObs)) (Verdict, error) {
	off, err := t.secondFactorOff(tx.Read())
	if err != nil {
		return Verdict{}, err
	}
	id := ComponentID(KindCredentials, "")
	old, _, err := t.observations.Get(tx.Read(), []byte(id))
	if err != nil {
		return Verdict{}, err
	}
	obs := observationRow{Credentials: old.Credentials}
	change(&obs.Credentials)
	if !off {
		obs.Credentials.OutsideSignIn = ""
	}
	obs.Canonicalize()
	v := Credentials(obs.Credentials.facts(off))
	return v, t.observe(tx, id, "", v, nil, &obs, now)
}

// OutsideSignIn reads the account last signed in from outside the LAN while
// the second factor is off, "" for none. An outbound key's verdict is its
// gate's, read when an answer is built (GateReads).
func (t *Tables) OutsideSignIn(r *bolttable.ReadTx) (string, error) {
	row, _, err := t.observations.Get(r, []byte(ComponentID(KindCredentials, "")))
	return row.Credentials.OutsideSignIn, err
}
