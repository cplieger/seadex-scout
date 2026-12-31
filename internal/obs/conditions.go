package obs

import (
	"cmp"
	"slices"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore/backup"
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
	codeStoreDamaged   = "store_damaged"
)

// plainCodes are the conditions that name nothing.
func plainCodes() []string {
	return append([]string{
		codePassFailed, codeNoFeedKey, codeStoreDamaged,
		string(degradation.SeaDexUnreachable), string(degradation.SeaDexWindowOversize), string(degradation.SeaDexCatalogueFetchFailing),
		string(degradation.AniListLookupsFailing), string(degradation.MappingStale),
	}, slices.Concat(namesOf(backup.ConditionCodes()), namesOf(healthstate.AccessCodes()))...)
}

func namesOf(codes health.Codes) []string {
	out := make([]string, len(codes))
	for i := range codes {
		out[i] = codes[i].Name
	}
	return out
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

// Inputs are the facts the condition family is computed from: Store from the
// store's memory, the rest from one read of the committed state.
type Inputs struct {
	// PublicURL is the web UI's public address, "" while none is set.
	PublicURL  string
	Conditions []healthstate.Condition
	// KeysOff are the outbound keys a gate has turned off, by setting name.
	KeysOff []string
	// Arrs are the enabled arrs.
	Arrs []string
	// Access is what is wrong with how people reach the app.
	Access []health.Condition
	Store  healthstate.StoreFacts
}

// Conditions is the condition family over in: every known series, and the
// active ones, each also in known. A Failing component yields its series; a
// Degraded one yields none, but for the store, whose backups fail where nobody
// looks, and for access, each of whose codes has its series: which entry of a
// list it means is the API's to say.
func Conditions(in *Inputs) (known, active []Condition) {
	known = seeds(knownArrs(in))
	add := func(c Condition) {
		if !slices.Contains(active, c) {
			active = append(active, c)
		}
		if !slices.Contains(known, c) {
			known = append(known, c)
		}
	}
	for i := range in.Conditions {
		if c, ok := conditionOf(&in.Conditions[i]); ok {
			add(c)
		}
	}
	for _, name := range in.KeysOff {
		add(Condition{Code: codeSecretRejected, ID: name})
	}
	if v := healthstate.Store(in.Store); v.State.Problem() {
		add(Condition{Code: v.Reason})
	}
	for i := range in.Access {
		add(Condition{Code: in.Access[i].Code})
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

// seeds are the series known whatever the stored state holds, with the
// arrs' own for arrs, or for no arr by name while there is none.
func seeds(arrs []string) []Condition {
	if len(arrs) == 0 {
		arrs = []string{""}
	}
	plain, secrets := plainCodes(), settings.SecretNames()
	out := make([]Condition, 0, len(plain)+len(arrs)*len(arrCodes)+len(secrets))
	for _, code := range plain {
		out = append(out, Condition{Code: code})
	}
	for _, arr := range arrs {
		for _, code := range arrCodes {
			out = append(out, Condition{Code: code, ID: arr})
		}
	}
	for _, name := range secrets {
		out = append(out, Condition{Code: codeSecretRejected, ID: string(name)})
	}
	return out
}

// conditionOf is the series a stored Failing condition sets, false for any
// other state and for the Failing reasons another series carries: the scout's
// clocks, the store, whose condition is in memory, and a key turned off, whose
// series names it, so a Prowlarr key turned off pages once for its secret and
// not again per scope.
func conditionOf(c *healthstate.Condition) (Condition, bool) {
	kind, _, err := healthstate.ParseComponentID(c.ID)
	if err != nil || c.Verdict.State != healthstate.Failing {
		return Condition{}, false
	}
	out := Condition{Code: cmp.Or(string(c.Verdict.Condition), c.Verdict.Reason), ID: c.Arr}
	switch kind {
	case healthstate.KindStore, healthstate.KindAccess, healthstate.KindCredentials, healthstate.KindProwlarr:
		return Condition{}, false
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
	Access    func() []health.Condition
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
		in.Access = t.Access()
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
