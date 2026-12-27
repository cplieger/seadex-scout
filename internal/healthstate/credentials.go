package healthstate

import (
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpOutsideSignIn records a sign-in from outside the LAN, the credentials
// component's own write.
var OpOutsideSignIn = store.Op{Name: "credentials.outside_sign_in", Kind: store.KindObserve}

// CredentialsDetail is the credentials component's stored facts: the
// refused feed requests, and the account last signed in from outside the
// LAN while the second factor is off. An outbound key's verdict is its
// gate's, read when an answer is built (GateReads).
type CredentialsDetail struct {
	OutsideSignIn   string
	FeedRejected24h int
}

// SecondFactorSwitch reads whether the Security part, as r holds it, has
// the second factor off. The part owns the switch; the credentials
// component reads it at every judgement and stores no copy.
type SecondFactorSwitch func(r *bolttable.ReadTx) (off bool, err error)

type credentialsObs struct {
	OutsideSignIn   string `json:"outside_sign_in,omitempty"`
	FeedRejected24h int    `json:"feed_rejected_24h,omitempty"`
}

func (o *credentialsObs) facts(secondFactorOff bool) CredentialsFacts {
	return CredentialsFacts{FeedRejected24h: o.FeedRejected24h, SecondFactorOff: secondFactorOff, OutsideSignIn: o.OutsideSignIn}
}

// ObserveFeedRejections writes the credentials component at now with n, the
// feed requests of the last 24 hours that presented no known key.
func (t *Tables) ObserveFeedRejections(tx *store.Tx, n int, now time.Time) (Verdict, error) {
	return t.observeCredentials(tx, now, func(o *credentialsObs) { o.FeedRejected24h = n })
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
// only its own facts, so the feed sink and a sign-in never undo each other.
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

// CredentialsDetail reads the credentials component's stored facts, empty
// before its first observation.
func (t *Tables) CredentialsDetail(r *bolttable.ReadTx) (CredentialsDetail, error) {
	row, _, err := t.observations.Get(r, []byte(ComponentID(KindCredentials, "")))
	if err != nil {
		return CredentialsDetail{}, err
	}
	return CredentialsDetail{OutsideSignIn: row.Credentials.OutsideSignIn, FeedRejected24h: row.Credentials.FeedRejected24h}, nil
}
