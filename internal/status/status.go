// Package status says what is wrong with the app now: the list of codes that there are, and
// the one function that works out which of them hold. The status call and the metrics both
// read it, so a page and an alert never disagree.
package status

import (
	"cmp"
	"slices"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The codes of our own beside the lasting conditions of package degradation.
const (
	PassFailed     = "pass_failed"
	DeadlinePassed = "deadline_passed"
	FullCheckStale = "full_check_stale"
	WalkFailed     = "walk_failed"
	NoFeedKey      = "no_feed_key"
	SecretRejected = "secret_rejected"
)

// What the id of a code names.
const (
	SubjectArr    = "arr"
	SubjectSecret = "secret"
)

// ConditionCode is the code of something that can be wrong.
type ConditionCode string

// Values lists the codes.
func (ConditionCode) Values() []string { return Codes().Names() }

// Open says that a later version can have more.
func (ConditionCode) Open() bool { return true }

// Bytes bounds a code.
func (ConditionCode) Bytes() (lo, hi int) { return 1, 64 }

// Codes are all codes, those of the libraries among them.
func Codes() health.Codes {
	of := func(name, subject, meaning string) health.Code {
		return health.Code{Name: name, Subject: subject, Level: health.LevelProblem, Meaning: meaning}
	}
	lasting := func(c degradation.Condition, subject, meaning string) health.Code {
		return of(string(c), subject, meaning)
	}
	return slices.Concat(health.Codes{
		of(PassFailed, "", "The last check failed."),
		of(DeadlinePassed, "", "No check has finished by the time that the schedule sets."),
		of(FullCheckStale, "", "No full check has finished for three days."),
		of(WalkFailed, SubjectArr, "The last full check could not read the library of the app in the id."),
		lasting(degradation.LibraryWalkPartial, SubjectArr, "The app in the id did not return all of its library at two full checks in a row."),
		lasting(degradation.LibraryWalkEmpty, SubjectArr, "The app in the id listed nothing at two full checks in a row."),
		of(NoFeedKey, "", "The Torznab feed is set up and has no key, so it refuses every request."),
		of(SecretRejected, SubjectSecret, "The service refused the key in the id, so it is sent no more. Enter it again, or test the connection."),
		lasting(degradation.SeaDexUnreachable, "", "SeaDex has not answered for about two hours, or at two quick checks in a row where these are rarer."),
		lasting(degradation.SeaDexCatalogueFetchFailing, "", "The list of SeaDex could not be read at two full checks in a row."),
		lasting(degradation.SeaDexWindowOversize, "", "SeaDex has had more changes than a quick check reads for about two hours, or at two quick checks in a row where these are rarer."),
		lasting(degradation.AniListLookupsFailing, "", "AniList did not answer all questions at two full checks in a row."),
		lasting(degradation.MappingStale, "", "The ID map could not be refreshed for the time of eight checks. The one that is there goes on being used."),
	}, store.ConditionCodes(), healthstate.AccessCodes())
}

// Status is GET /api/status's answer: what is wrong now, every component of the current
// configuration with its state, the notices that stand, and the executor's work. TimeZone is
// the name of the zone the app goes by, "" for a clock without a name.
type Status struct {
	httpwire.Conditions[ConditionCode]
	TimeZone   string           `json:"time_zone,omitempty"`
	Components []wire.Component `json:"components"`
	Notices    []wire.Notice    `json:"notices"`
	Work       wire.Work        `json:"work"`
	wire.Envelope
}

// Inputs are the facts that the conditions are worked out from.
type Inputs struct {
	// Components are the stored ones, and KeysOff the keys that are sent no more.
	Components []healthstate.Condition
	KeysOff    []healthstate.KeyOff
	// Access is what is wrong with how people reach the app, and Store with the store.
	Access, Store []health.Condition
}

// Conditions are the conditions that hold over in, the problems first. One that nobody knows
// the beginning of has begun at now. A component that is only Degraded has none: it says so
// itself.
func Conditions(in *Inputs, now time.Time) []health.Condition {
	all := slices.Concat(in.Store, in.Access)
	add := func(code, id string, since time.Time) {
		all = append(all, health.Condition{Code: code, ID: id, Level: health.LevelProblem, Since: cmp.Or(since, now).UTC().Truncate(time.Second)})
	}
	for i := range in.Components {
		if c := &in.Components[i]; c.Verdict.State == healthstate.Failing && tells(c.ID) {
			add(cmp.Or(string(c.Verdict.Condition), c.Verdict.Reason), c.Arr, c.Since)
		}
	}
	for _, k := range in.KeysOff {
		add(SecretRejected, k.Name, k.At)
	}
	slices.SortStableFunc(all, func(a, b health.Condition) int { return cmp.Compare(rank(a.Level), rank(b.Level)) })
	return all
}

func rank(l health.Level) int {
	if l == health.LevelProblem {
		return 0
	}
	return 1
}

// tells says that the stored state of component id is a condition of its own. That of the store
// and of access comes from them, and a key that is sent no more is named by itself, once and not
// again for each place it goes to.
func tells(id string) bool {
	kind, _, err := healthstate.ParseComponentID(id)
	if err != nil {
		return false
	}
	switch kind {
	case healthstate.KindStore, healthstate.KindAccess, healthstate.KindCredentials, healthstate.KindProwlarr:
		return false
	default:
		return true
	}
}
