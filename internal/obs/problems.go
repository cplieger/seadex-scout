package obs

import (
	"slices"
	"time"

	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The problem classes, one shipped rule each.
const (
	classFault    = "fault"
	classUpstream = "upstream"
	classLibrary  = "library"
)

// The Failing reasons that carry a series of their own beside the lasting
// conditions. A scout's deadline_passed and full_check_stale are absent:
// the clock series carry them, so one condition pages once.
const (
	reasonPassFailed     = "pass_failed"
	reasonWalkFailed     = "walk_failed"
	reasonNoFeedKey      = "no_feed_key"
	reasonSecretRejected = "secret_rejected"
	reasonStoreCorrupt   = "store_corrupt"
)

// upstreamConditions are the lasting conditions of the upstream components.
var upstreamConditions = []degradation.Condition{
	degradation.SeaDexUnreachable, degradation.SeaDexWindowOversize, degradation.SeaDexCatalogueFetchFailing,
	degradation.AniListLookupsFailing, degradation.MappingStale,
}

// libraryConditions are an arr walk's lasting conditions.
var libraryConditions = []degradation.Condition{degradation.LibraryWalkPartial, degradation.LibraryWalkEmpty}

// Inputs are the facts problem_active is computed from: Store from the
// store's memory, the rest from one read of the committed state.
type Inputs struct {
	Conditions []healthstate.Condition
	// KeysOff are the outbound keys a gate has turned off, by setting name.
	KeysOff []string
	// Arrs are the enabled arrs.
	Arrs  []string
	Store healthstate.StoreFacts
}

// Problems is the problem_active family over in: every known combination,
// and the active ones, each also in known. A Failing component yields its
// series; a Degraded one yields none, but for the store, whose backups fail
// where nobody looks.
func Problems(in *Inputs) (known, active []Problem) {
	known = fixedProblems(knownArrs(in))
	add := func(p Problem) {
		if !slices.Contains(active, p) {
			active = append(active, p)
		}
		if !slices.Contains(known, p) {
			known = append(known, p)
		}
	}
	for i := range in.Conditions {
		if p, ok := conditionProblem(&in.Conditions[i]); ok {
			add(p)
		}
	}
	for _, name := range in.KeysOff {
		add(Problem{Class: classFault, Condition: reasonSecretRejected, Secret: name})
	}
	if v := healthstate.Store(in.Store); v.State.Problem() {
		add(Problem{Class: classFault, Condition: v.Reason})
	}
	return known, active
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

// fixedProblems are the combinations known whatever the stored state holds,
// with the per-arr ones for arrs.
func fixedProblems(arrs []string) []Problem {
	singles := append([]string{reasonPassFailed, reasonNoFeedKey, reasonStoreCorrupt}, backup.Conditions()...)
	secrets := settings.SecretNames()
	out := make([]Problem, 0, len(singles)+len(secrets)+len(upstreamConditions)+len(arrs)*(1+len(libraryConditions)))
	for _, r := range singles {
		out = append(out, Problem{Class: classFault, Condition: r})
	}
	for _, a := range arrs {
		out = append(out, Problem{Class: classFault, Condition: reasonWalkFailed, Arr: a})
	}
	for _, n := range secrets {
		out = append(out, Problem{Class: classFault, Condition: reasonSecretRejected, Secret: string(n)})
	}
	for _, c := range upstreamConditions {
		out = append(out, Problem{Class: classUpstream, Condition: string(c)})
	}
	for _, a := range arrs {
		for _, c := range libraryConditions {
			out = append(out, Problem{Class: classLibrary, Condition: string(c), Arr: a})
		}
	}
	return out
}

// conditionProblem is the series a stored Failing condition sets, false for
// any other state and for the Failing reasons another series carries: the
// scout's clocks, the store, whose condition is in memory, and a key turned off, whose series names it, so a Prowlarr
// key turned off pages once for its secret and not again per scope. A failed
// listener has none: it also serves /metrics, so SeadexScoutDown is its
// alert.
func conditionProblem(c *healthstate.Condition) (Problem, bool) {
	v := c.Verdict
	kind, _, err := healthstate.ParseComponentID(c.ID)
	if err != nil || v.State != healthstate.Failing {
		return Problem{}, false
	}
	switch {
	case v.Condition != "" && kind == healthstate.KindArr:
		return Problem{Class: classLibrary, Condition: string(v.Condition), Arr: c.Arr}, true
	case v.Condition != "":
		return Problem{Class: classUpstream, Condition: string(v.Condition)}, true
	}
	switch kind {
	case healthstate.KindScout:
		return Problem{Class: classFault, Condition: v.Reason}, v.Reason == reasonPassFailed
	case healthstate.KindIndexer:
		return Problem{Class: classFault, Condition: v.Reason}, v.Reason == reasonNoFeedKey
	case healthstate.KindArr:
		return Problem{Class: classFault, Condition: v.Reason, Arr: c.Arr}, true
	case healthstate.KindStore, healthstate.KindCredentials, healthstate.KindProwlarr:
		return Problem{}, false
	default:
		return Problem{Class: classFault, Condition: v.Reason}, true
	}
}

// Tables are the tables the stored half of problem_active and the read
// families read, and KeysOff, the outbound keys a gate has turned off, by
// setting name, which live in the gates' memory; nil names none.
type Tables struct {
	Health   *healthstate.Tables
	Settings *settings.Tables
	KeysOff  func() []string
	// Now is the clock a component's state is worked out at; nil is time.Now.
	Now func() time.Time
}

// Read is problem_active's inputs but the store's own facts: the
// stored ones as r holds them, and the keys the gates have turned off.
func (t *Tables) Read(r *store.ReadTx) (*Inputs, error) {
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
	in.Arrs, err = t.enabledArrs(r)
	return in, err
}

// enabledArrs are the arrs the Connections part in r turns on.
func (t *Tables) enabledArrs(r *store.ReadTx) ([]string, error) {
	conn, err := t.Settings.Connections(r)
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
