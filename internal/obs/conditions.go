package obs

import (
	"context"
	"slices"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/library"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
)

// byClock are the codes that no condition series has: the clock series carry them, so one
// trouble pages once.
var byClock = []string{status.DeadlinePassed, status.FullCheckStale}

// ids are what a condition can name. A name outside them is dropped at the
// scrape, so no other text, such as a secret's value, reaches the page.
func ids() []string {
	out := slices.Concat([]string{"", library.ArrSonarr, library.ArrRadarr, "key_file:data", "tls:data"}, secretNames(), sectionNames())
	slices.Sort(out)
	return slices.Compact(out)
}

func secretNames() []string {
	names := settings.SecretNames()
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = string(name)
	}
	return out
}

// sectionNames are the sections of the app's settings and of the sign-in's.
func sectionNames() []string {
	return append([]string{
		settings.SectionSonarr, settings.SectionRadarr, settings.SectionIndexer, settings.SectionChecks, settings.SectionFilters,
		settings.SectionDisplay, settings.SectionLog, settings.SectionGeneral, settings.SectionBackups,
	}, signin.SectionNames()...)
}

// Inputs are the facts the condition family is computed from: Store from the store
// itself, the rest from one read of the committed state.
type Inputs struct {
	// PublicURL is the web UI's public address, "" while none is set.
	PublicURL string
	// Arrs are the enabled arrs.
	Arrs []string
	status.Inputs
}

// Conditions is the condition family over in: every known series, with those that hold active.
// A code of the store or of access has one series, but for a setting that is not valid: which
// file or which entry of a list it means is the API's to say.
func Conditions(in *Inputs) []health.Series {
	arrs := knownArrs(in)
	return codesFor(arrs).Series(status.Conditions(&in.Inputs, time.Time{}), map[string][]string{
		status.SubjectArr: arrs, status.SubjectSecret: secretNames(), status.SubjectSection: sectionNames(),
	})
}

// codesFor are the codes of the family. Those that name an arr have a series for each of arrs,
// and one without a name while there is none.
func codesFor(arrs []string) health.Codes {
	all := slices.DeleteFunc(status.Codes(), func(c health.Code) bool { return slices.Contains(byClock, c.Name) })
	for i := range all {
		if c := &all[i]; c.Subject != status.SubjectSecret && c.Subject != status.SubjectSection && (c.Subject != status.SubjectArr || len(arrs) == 0) {
			c.Subject = ""
		}
	}
	return all
}

// knownArrs are the enabled arrs and every arr a stored walk condition
// names.
func knownArrs(in *Inputs) []string {
	arrs := slices.Clone(in.Arrs)
	for i := range in.Components {
		c := &in.Components[i]
		if kind, _, err := healthstate.ParseComponentID(c.ID); err == nil && kind == healthstate.KindArr && !slices.Contains(arrs, c.Arr) {
			arrs = append(arrs, c.Arr)
		}
	}
	return arrs
}

// Tables are the tables the stored half of the condition family and the read
// families read, and KeysOff, the outbound keys a gate has turned off, by
// setting name, which live in the gates' memory; nil names none.
type Tables struct {
	Health   *healthstate.Tables
	Settings *settings.Sections
	KeysOff  func() []healthstate.KeyOff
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
	if in.Components, err = t.Health.Conditions(r, now); err != nil {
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
