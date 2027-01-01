package obs

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The conditions with a code of their own beside the lasting ones. A scout's
// deadline_passed and full_check_stale are absent: the clock series carry
// them, so one trouble pages once.
const (
	codePassFailed     = "pass_failed"
	codeWalkFailed     = "walk_failed"
	codeNoFeedKey      = "no_feed_key"
	codeSecretRejected = "secret_rejected"
)

// plainCodes are the conditions that name nothing.
func plainCodes() []string {
	return append([]string{
		codePassFailed, codeNoFeedKey,
		string(degradation.SeaDexUnreachable), string(degradation.SeaDexWindowOversize), string(degradation.SeaDexCatalogueFetchFailing),
		string(degradation.AniListLookupsFailing), string(degradation.MappingStale),
	}, slices.Concat(store.ConditionCodes().Names(), healthstate.AccessCodes().Names())...)
}

// arrCodes are the conditions that name an arr.
var arrCodes = []string{codeWalkFailed, string(degradation.LibraryWalkPartial), string(degradation.LibraryWalkEmpty)}

// ids are what a condition can name. A name outside them is dropped at the
// scrape, so no other text, such as a secret's value, reaches the page.
func ids() []string {
	secrets := settings.SecretNames()
	out := append(make([]string, 0, 3+len(secrets)), "", library.ArrSonarr, library.ArrRadarr)
	for _, name := range secrets {
		out = append(out, string(name))
	}
	return out
}

// Inputs are the facts the condition family is computed from: Store from the store
// itself, the rest from one read of the committed state.
type Inputs struct {
	// PublicURL is the web UI's public address, "" while none is set.
	PublicURL  string
	Conditions []healthstate.Condition
	// KeysOff are the outbound keys a gate has turned off, by setting name.
	KeysOff []string
	// Arrs are the enabled arrs.
	Arrs []string
	// Access is what is wrong with how people reach the app, and Store with the store.
	Access, Store []health.Condition
}

// Conditions is the condition family over in: every known series, with those that hold active.
// A Failing component yields its series; a Degraded one yields none, but for the store and for
// access, each of whose codes has its series: which file or which entry of a list it means is
// the API's to say.
func Conditions(in *Inputs) []health.Series {
	active := slices.Concat(in.Store, in.Access)
	for i := range in.Conditions {
		if c, ok := conditionOf(&in.Conditions[i]); ok {
			active = append(active, c)
		}
	}
	for _, name := range in.KeysOff {
		active = append(active, health.Condition{Code: codeSecretRejected, ID: name})
	}
	arrs, names := knownArrs(in), settings.SecretNames()
	secrets := make([]string, 0, len(names))
	for _, name := range names {
		secrets = append(secrets, string(name))
	}
	return codesFor(arrs).Series(active, map[string][]string{subjectArr: arrs, subjectSecret: secrets})
}

// What a code of the family names in its id.
const (
	subjectArr    = "arr"
	subjectSecret = "secret"
)

// codesFor are the codes of the family. Those that name an arr have a series for each of arrs,
// and one without a name while there is none.
func codesFor(arrs []string) (all health.Codes) {
	of := func(subject string, names ...string) {
		for _, name := range names {
			all = append(all, health.Code{Name: name, Subject: subject})
		}
	}
	of("", plainCodes()...)
	if len(arrs) == 0 {
		of("", arrCodes...)
	} else {
		of(subjectArr, arrCodes...)
	}
	of(subjectSecret, codeSecretRejected)
	return all
}

// knownArrs are the enabled arrs and every arr a stored walk condition
// names.
func knownArrs(in *Inputs) []string {
	arrs := slices.Clone(in.Arrs)
	for i := range in.Conditions {
		c := &in.Conditions[i]
		if kind, _, err := healthstate.ParseComponentID(c.ID); err == nil && kind == healthstate.KindArr && !slices.Contains(arrs, c.Arr) {
			arrs = append(arrs, c.Arr)
		}
	}
	return arrs
}

// conditionOf is the series a stored Failing condition sets, false for any
// other state and for the Failing reasons another series carries: the scout's
// clocks, the store, whose condition is in memory, and a key turned off, whose
// series names it, so a Prowlarr key turned off pages once for its secret and
// not again per scope.
func conditionOf(c *healthstate.Condition) (health.Condition, bool) {
	kind, _, err := healthstate.ParseComponentID(c.ID)
	if err != nil || c.Verdict.State != healthstate.Failing {
		return health.Condition{}, false
	}
	out := health.Condition{Code: cmp.Or(string(c.Verdict.Condition), c.Verdict.Reason), ID: c.Arr}
	switch kind {
	case healthstate.KindStore, healthstate.KindAccess, healthstate.KindCredentials, healthstate.KindProwlarr:
		return health.Condition{}, false
	case healthstate.KindScout:
		return out, out.Code == codePassFailed
	default:
		return out, true
	}
}

// Tables are the tables the stored half of the condition family and the read
// families read, and KeysOff, the outbound keys a gate has turned off, by
// setting name, which live in the gates' memory; nil names none.
type Tables struct {
	Health   *healthstate.Tables
	Settings *settings.Sections
	KeysOff  func() []string
	// Access answers what is wrong with how people reach the app, and
	// PublicURL the address they do it at; nil answers none.
	Access    func(ctx context.Context) []health.Condition
	PublicURL func() string
	// Now is the clock a component's state is worked out at; nil is time.Now.
	Now func() time.Time
}

// read is the condition family's inputs but the store's own facts: the
// stored ones as r holds them, and the keys the gates have turned off.
func (t *Tables) read(r *store.ReadTx) (*Inputs, error) {
	in := &Inputs{}
	now := time.Now()
	if t.Now != nil {
		now = t.Now()
	}
	var err error
	if in.Conditions, err = t.Health.Conditions(r, now); err != nil {
		return nil, err
	}
	if t.KeysOff != nil {
		in.KeysOff = t.KeysOff()
	}
	if t.Access != nil {
		ctx, _ := r.SQL()
		in.Access = t.Access(ctx)
	}
	if t.PublicURL != nil {
		in.PublicURL = t.PublicURL()
	}
	in.Arrs, err = t.enabledArrs(r)
	return in, err
}

// enabledArrs are the arrs that are turned on in r.
func (t *Tables) enabledArrs(r *store.ReadTx) ([]string, error) {
	conn, err := t.Settings.Connections(r.SQL())
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range []string{library.ArrSonarr, library.ArrRadarr} {
		if conn.Enabled(a) {
			out = append(out, a)
		}
	}
	return out, nil
}
