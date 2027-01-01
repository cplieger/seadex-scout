// Package status says what is wrong with the app now: the list of codes that there are, and
// the one function that works out which of them hold. The status call and the metrics both
// read it, so a page and an alert never disagree.
package status

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// The codes of our own beside the lasting conditions of package degradation.
const (
	passFailed     = "pass_failed"
	DeadlinePassed = "deadline_passed"
	FullCheckStale = "full_check_stale"
	WalkFailed     = "walk_failed"
	arrUnavailable = "arr_unavailable"
	noFeedKey      = "no_feed_key"
	secretRejected = "secret_rejected"
)

// What the id of a code names.
const (
	SubjectArr     = "arr"
	SubjectSecret  = "secret"
	SubjectSection = "settings_section" // as the library of the settings names it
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
	return slices.Concat(OfComponents(), health.Codes{
		of(secretRejected, SubjectSecret, "The service refused the key in the id, so it is sent no more. Enter it again, or test the connection."),
	}, store.ConditionCodes(), healthstate.AccessCodes())
}

func of(name, subject, meaning string) health.Code {
	return health.Code{Name: name, Subject: subject, Level: health.LevelProblem, Meaning: meaning}
}

// The facts of a library that could not be read.
const (
	factFailure = "failure"
	factStatus  = "http_status"
)

// ofWalk is a code of a library that could not be read, with why.
func ofWalk(name, meaning string) health.Code {
	c := of(name, SubjectArr, meaning)
	c.Facts = []health.FactSpec{
		{Name: factFailure, Kind: health.FactText, Values: wire.ArrFailureCode("").Values(), Optional: true, Meaning: "How the read of the library failed."},
		{Name: factStatus, Kind: health.FactText, Optional: true, Meaning: "The HTTP status that the app or its proxy answered."},
	}
	return c
}

// OfComponents are the codes that the stored state of a component tells.
func OfComponents() health.Codes {
	lasting := func(c degradation.Condition, subject, meaning string) health.Code {
		return of(string(c), subject, meaning)
	}
	return health.Codes{
		of(passFailed, "", "The last check failed."),
		of(DeadlinePassed, "", "No check has finished by the time that the schedule sets."),
		of(FullCheckStale, "", "No full check has finished for three days."),
		ofWalk(WalkFailed, "The last full check could not read the library of the app in the id, and waiting does not help, such as with a key that it refuses, or with a list that takes too long while the app answers all else."),
		ofWalk(arrUnavailable, "The app in the id did not answer, or only as one that starts or was just updated, when the last full check wanted its library. It is asked again each minute, and this ends when it answers. One that was there all the time has walk_failed then."),
		lasting(degradation.LibraryWalkPartial, SubjectArr, "The app in the id did not return all of its library at two full checks in a row."),
		lasting(degradation.LibraryWalkEmpty, SubjectArr, "The app in the id listed nothing at two full checks in a row."),
		of(healthstate.ProwlarrKeyMissing, "", "Prowlarr wants an API key, and none is stored that can be sent, so every search fails. Enter it in the settings of the indexer."),
		of(noFeedKey, "", "The Torznab feed is set up and has no key, so it refuses every request."),
		lasting(degradation.SeaDexUnreachable, "", "SeaDex has not answered for about two hours, or at two quick checks in a row where these are rarer."),
		lasting(degradation.SeaDexCatalogueFetchFailing, "", "The list of SeaDex could not be read at two full checks in a row."),
		lasting(degradation.SeaDexWindowOversize, "", "SeaDex has had more changes than a quick check reads for about two hours, or at two quick checks in a row where these are rarer."),
		lasting(degradation.AniListLookupsFailing, "", "AniList did not answer all questions at two full checks in a row."),
		lasting(degradation.MappingStale, "", "No release of the ID map could be read for the time of eight checks. One that is there goes on being used."),
	}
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
// itself. A key that an arr refuses is told once: by the check that needed it, or by the key that
// is sent no more, whichever began first.
func Conditions(in *Inputs, now time.Time) []health.Condition {
	all := slices.Concat(in.Store, in.Access)
	add := func(code, id string, since time.Time) {
		all = append(all, health.Condition{Code: code, ID: id, Level: health.LevelProblem, Since: cmp.Or(since, now).UTC().Truncate(time.Second)})
	}
	off := slices.Clone(in.KeysOff)
	for i := range in.Components {
		c := &in.Components[i]
		kind, key, err := healthstate.ParseComponentID(c.ID)
		if err != nil || c.Verdict.State != healthstate.Failing || named(kind, &c.Verdict) {
			continue
		}
		if k := slices.IndexFunc(off, func(k healthstate.KeyOff) bool { return kind == healthstate.KindArr && k.Name == arrKeys[key] }); k >= 0 && c.Failure.OfKey() {
			if at := off[k].At; !at.IsZero() && at.Before(c.Since) {
				continue
			}
			off = slices.Delete(off, k, k+1)
		}
		add(cmp.Or(string(c.Verdict.Condition), c.Verdict.Reason), key, c.Since)
		sayWhy(&all[len(all)-1], &c.Failure)
	}
	for _, k := range off {
		add(secretRejected, k.Name, k.At)
	}
	slices.SortStableFunc(all, func(a, b health.Condition) int { return cmp.Compare(rank(a.Level), rank(b.Level)) })
	return all
}

// sayWhy puts into c, one of ofWalk, how the read of the library failed.
func sayWhy(c *health.Condition, f *arrwalk.ArrFailure) {
	if f.Code == "" || c.Code != WalkFailed && c.Code != arrUnavailable {
		return
	}
	c.Facts.SetText(factFailure, health.Text(f.Code))
	if f.Status != 0 {
		c.Facts.SetText(factStatus, health.Text(strconv.Itoa(f.Status)))
	}
}

func rank(l health.Level) int {
	if l == health.LevelProblem {
		return 0
	}
	return 1
}

// arrKeys are the settings with the API key of each arr.
var arrKeys = map[string]string{
	library.ArrSonarr: string(settings.SecretSonarrAPIKey), library.ArrRadarr: string(settings.SecretRadarrAPIKey),
}

// named says that another condition tells why a component of kind is failing with v: the store
// and access have their own, and a key that is sent no more is named once and not again for each
// place it goes to.
func named(kind healthstate.Kind, v *healthstate.Verdict) bool {
	return kind == healthstate.KindStore || kind == healthstate.KindAccess || v.Reason == string(callgate.StateCredentialDisabled)
}
