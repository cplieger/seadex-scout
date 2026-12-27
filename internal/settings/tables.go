package settings

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpSave is a settings save, one transaction whether or not it re-judges.
var OpSave = store.Op{Name: "settings.save", Kind: store.KindAction}

// partRow is one part's row: exactly the field of its own part is set.
type partRow struct {
	// Sealed holds the part's stored secrets by field path: present once the
	// seed, a save or a clear wrote one, "" once cleared, otherwise the value
	// sealed under the key file for its row, field and destination.
	Sealed      map[string]string `json:"sealed,omitempty"`
	Connections Connections       `json:"connections,omitzero"`
	Indexer     Indexer           `json:"indexer,omitzero"`
	Filters     Filters           `json:"filters,omitzero"`
	Display     Display           `json:"display,omitzero"`
	Security    Security          `json:"security,omitzero"`
	Checks      Checks            `json:"checks,omitzero"`
	Version     uint64            `json:"version"`
	SavedAt     store.Millis      `json:"saved_at"`
}

func (r *partRow) Canonicalize() {
	if len(r.Sealed) == 0 {
		r.Sealed = nil
	}
	f := &r.Filters
	if len(f.ExcludeTags) == 0 {
		f.ExcludeTags = nil
	} else {
		tags := make(map[string][]string, len(f.ExcludeTags))
		for tag, surfaces := range f.ExcludeTags {
			tags[tag] = sortedSet(surfaces)
		}
		f.ExcludeTags = tags
	}
	f.ArrTagsInclude, f.ArrTagsExclude = sortedSet(f.ArrTagsInclude), sortedSet(f.ArrTagsExclude)
	f.Ignore = sortedSet(f.Ignore)
	r.Display.Columns = sortedSet(r.Display.Columns)
	r.Security.OIDC.MultiFactorValues = sortedSet(r.Security.OIDC.MultiFactorValues)
	if len(r.Indexer.ExpectedCallers) == 0 {
		r.Indexer.ExpectedCallers = nil
	} else {
		r.Indexer.ExpectedCallers = slices.SortedFunc(slices.Values(r.Indexer.ExpectedCallers), compareCallers)
	}
}

func sortedSet[T cmp.Ordered](xs []T) []T {
	if len(xs) == 0 {
		return nil
	}
	return slices.Compact(slices.Sorted(slices.Values(xs)))
}

// Rejudged is what a save's re-judge changed: how many copies changed state,
// and the transaction's seq those copies carry as their state_seq.
type Rejudged struct {
	Changed int
	Seq     uint64
}

// Removed names the components a save takes out of the configuration.
type Removed struct {
	// Arrs are "sonarr" or "radarr", disabled by this save.
	Arrs []string
	// Trackers are "nyaa" or "ab", whose Prowlarr Torznab URL this save
	// cleared.
	Trackers []string
	// Callers are the expected callers whose arr and key no caller of the
	// saved Indexer part names any more.
	Callers []ExpectedCaller
	// Indexer is set when this save cleared the last Prowlarr Torznab URL.
	Indexer bool
}

func (r *Removed) empty() bool {
	return len(r.Arrs)+len(r.Trackers)+len(r.Callers) == 0 && !r.Indexer
}

// Hooks are what a save uses inside its own transaction; the composition
// root passes them, so this package imports none of their owners.
type Hooks struct {
	// Holds reports a rendering that carries a secret the app holds, which
	// the saved line leaves out; nil holds none.
	Holds func(string) bool
	// Rejudge re-judges every copy from the stored inputs under the
	// settings tx now holds, ends the dismissals it makes stale and
	// rebuilds the feed.
	Rejudge func(tx *store.Tx) (Rejudged, error)
	// Unconfigure deletes the health rows of the removed components and
	// ends their open problem episodes.
	Unconfigure func(tx *store.Tx, r Removed, now time.Time) error
	// PruneTags deletes the census rows of the gone tags named no longer
	// holds.
	PruneTags func(tx *store.Tx, named func(tag string) bool) error
}

// Saved is a committed save's answer.
type Saved struct {
	SavedAt time.Time
	// Part is the part as stored: validated and normalized.
	Part Part
	// Secrets are the part's stored secrets after the save, each with what
	// the save did to it, in the fixed order.
	Secrets []SecretOutcome
	Version uint64
	// Rejudged is set when the save re-judged (Rejudges true).
	Rejudged Rejudged
	Rejudges bool
}

// Meta is a stored part's version and saved-at time; both are zero while
// the part has no row.
type Meta struct {
	SavedAt time.Time
	Version uint64
}

// TableName names the settings table as a corrupt row's error does.
var TableName = store.Settings.Namespace.Name + "." + store.Settings.Name

// Tables is the settings table, defined by Declare.
type Tables struct {
	hooks Hooks
	// keys seals and opens the stored secrets (BindKeys).
	keys  *sealed.Sealer
	parts *bolttable.Table[[]byte, partRow]
}

// BindKeys sets the key file's Sealer the stored secrets seal and open
// under; bind it before the first read or write of a secret. Until then, or
// with a nil Sealer, no secret can be written and every stored one reads
// unreadable.
func (t *Tables) BindKeys(keys *sealed.Sealer) { t.keys = keys }

// Declare defines user.settings on s.
func Declare(s *store.Schema) (*Tables, error) {
	t := &Tables{}
	var err error
	t.parts, err = store.Define[[]byte, partRow](s, store.Settings, bolttable.BytesKey{}, 1)
	return t, err
}

// Bind sets the hooks every later Apply calls; bind them before the first
// Apply.
func (t *Tables) Bind(h Hooks) { t.hooks = h }

// Save is one settings save: Part over its stored version Loaded (0 for a
// part with no row), with what it does to the part's stored secrets.
type Save struct {
	Part    Part
	Secrets SecretEdit
	Loaded  uint64
}

// Apply is ApplySave of p over loaded with no secret edit.
func (t *Tables) Apply(tx *store.Tx, p Part, loaded uint64, now time.Time) (Saved, error) {
	return t.ApplySave(tx, &Save{Part: p, Loaded: loaded}, now)
}

// ApplySave writes s.Part as its part's next version in tx, refused with
// *InvalidError when the part or the secret edit does not validate over the
// stored part, and with *StaleError when s.Loaded is not the stored version.
// A kept secret whose destination moves is sealed again in the same write,
// or refuses the move when it does not open (sealSecrets); the hooks the
// change calls run in the same tx (afterWrite).
func (t *Tables) ApplySave(tx *store.Tx, s *Save, now time.Time) (Saved, error) {
	name := s.Part.PartName()
	key := []byte(name)
	stored, found, err := t.parts.Get(tx.Read(), key)
	if err != nil {
		return Saved{}, err
	}
	prev := stored.part(name)
	if !found {
		prev = Default(name)
	}
	var errs fieldErrors
	s.Secrets.check(name, &errs)
	next, err := ValidateOver(prev, s.Part)
	if err != nil || len(errs.list) > 0 {
		return Saved{}, withFieldErrors(name, err, errs.list)
	}
	if stored.Version != s.Loaded {
		return Saved{}, &StaleError{Part: name, SavedAt: savedAt(stored.SavedAt, found)}
	}
	sealedNext, outcomes, err := t.sealSecrets(stored.Sealed, prev, next, &s.Secrets)
	if err != nil {
		return Saved{}, err
	}
	stampCallers(next, prev, now)
	stampCadence(next, prev, now)
	row := partRowOf(next)
	row.Sealed = sealedNext
	row.Version, row.SavedAt = stored.Version+1, store.MillisOf(now)
	if perr := t.parts.Put(tx.Tx, key, &row); perr != nil {
		return Saved{}, perr
	}
	savedLine(tx, name, row.Version, prev, next, outcomes, t.hooks.Holds)
	if rerr := t.restartEnabled(tx, prev, next, now); rerr != nil {
		return Saved{}, rerr
	}
	saved := Saved{Part: next, Secrets: outcomes, Version: row.Version, SavedAt: row.SavedAt.Time()}
	if err := t.afterWrite(tx, prev, next, now, &saved); err != nil {
		return Saved{}, err
	}
	return saved, nil
}

// afterWrite runs in tx the hooks a save from prev to next calls, recording
// a re-judge in saved.
func (t *Tables) afterWrite(tx *store.Tx, prev, next Part, now time.Time, saved *Saved) error {
	if rejudges(prev, next) {
		n, err := t.hooks.Rejudge(tx)
		if err != nil {
			return err
		}
		saved.Rejudged, saved.Rejudges = n, true
	}
	if f, ok := droppedTag(prev, next); ok {
		if err := t.hooks.PruneTags(tx, f.NamesTag); err != nil {
			return err
		}
	}
	if r := removed(prev, next); !r.empty() {
		return t.hooks.Unconfigure(tx, r, now)
	}
	return nil
}

// rejudges reports whether a save from prev to next changes a judgement: a
// Filters change, or a Connections save that turns an arr on or off and so
// adds or takes out that arr's stored library.
func rejudges(prev, next Part) bool {
	p, okPrev := prev.(*Connections)
	n, okNext := next.(*Connections)
	if okPrev && okNext {
		return len(switchedOn(p, n))+len(switchedOff(p, n)) > 0
	}
	return next.PartName() == PartFilters && !reflect.DeepEqual(prev, next)
}

// droppedTag is next when it is a Filters part that no longer names a tag
// prev named.
func droppedTag(prev, next Part) (*Filters, bool) {
	p, okPrev := prev.(*Filters)
	n, okNext := next.(*Filters)
	if !okPrev || !okNext {
		return nil, false
	}
	for tag := range p.ExcludeTags {
		if !n.NamesTag(tag) {
			return n, true
		}
	}
	return nil, false
}

func savedAt(m store.Millis, found bool) time.Time {
	if !found {
		return time.Time{}
	}
	return m.Time()
}

// stampCallers sets each expected caller's RecordedAt when next is an
// Indexer part: the stored one's while the arr's route and key are
// unchanged, else now, so changing a route starts a new expectation.
func stampCallers(next, prev Part, now time.Time) {
	ix, okNext := next.(*Indexer)
	stored, okPrev := prev.(*Indexer)
	if !okNext || !okPrev {
		return
	}
	for i := range ix.ExpectedCallers {
		c := &ix.ExpectedCallers[i]
		c.RecordedAt = store.MillisOf(now)
		for _, old := range stored.ExpectedCallers {
			if old.Arr == c.Arr && old.Route == c.Route && old.KeyID == c.KeyID && old.EnvKey == c.EnvKey {
				c.RecordedAt = old.RecordedAt
			}
		}
	}
}

// stampCadence sets a Checks part's CadenceChangedAt: now when its cadence
// differs from prev's, else prev's.
func stampCadence(next, prev Part, now time.Time) {
	c, okNext := next.(*Checks)
	stored, okPrev := prev.(*Checks)
	if !okNext || !okPrev {
		return
	}
	c.CadenceChangedAt = stored.CadenceChangedAt
	ni, ns := c.Interval()
	pi, ps := stored.Interval()
	if ni != pi || ns != ps {
		c.CadenceChangedAt = store.MillisOf(now)
	}
}

// RestartCallersOfKey restarts, at now, each expected caller naming the
// stored feed key keyID, raising the Indexer part's version when one names
// it.
func (t *Tables) RestartCallersOfKey(tx *store.Tx, keyID uint64, now time.Time) error {
	return t.restartCallers(tx, func(c *ExpectedCaller) bool { return c.KeyID == keyID }, now)
}

// restartCallers records a new expectation at now for each stored expected
// caller restart names: its RecordedAt moves to now, so no read before now
// counts for it.
func (t *Tables) restartCallers(tx *store.Tx, restart func(*ExpectedCaller) bool, now time.Time) error {
	key := []byte(PartIndexer)
	row, found, err := t.parts.Get(tx.Read(), key)
	if err != nil || !found {
		return err
	}
	prev := row.Indexer
	prev.ExpectedCallers = slices.Clone(prev.ExpectedCallers)
	changed := false
	for i := range row.Indexer.ExpectedCallers {
		if c := &row.Indexer.ExpectedCallers[i]; restart(c) {
			c.RecordedAt, changed = store.MillisOf(now), true
		}
	}
	if !changed {
		return nil
	}
	row.Version, row.SavedAt = row.Version+1, store.MillisOf(now)
	if err := t.parts.Put(tx.Tx, key, &row); err != nil {
		return err
	}
	savedLine(tx, PartIndexer, row.Version, &prev, &row.Indexer, nil, t.hooks.Holds)
	return nil
}

// restartEnabled restarts the expected callers of each arr a Connections
// save turns on.
func (t *Tables) restartEnabled(tx *store.Tx, prev, next Part, now time.Time) error {
	p, okPrev := prev.(*Connections)
	n, okNext := next.(*Connections)
	if !okPrev || !okNext {
		return nil
	}
	arrs := switchedOn(p, n)
	if len(arrs) == 0 {
		return nil
	}
	return t.restartCallers(tx, func(c *ExpectedCaller) bool { return slices.Contains(arrs, c.Arr) }, now)
}

// removed names what next takes out of the configuration prev had.
func removed(prev, next Part) Removed {
	var r Removed
	switch n := next.(type) {
	case *Connections:
		if p, ok := prev.(*Connections); ok {
			r.Arrs = switchedOff(p, n)
		}
	case *Indexer:
		if p, ok := prev.(*Indexer); ok {
			r.Trackers = clearedTrackers(p, n)
			r.Callers = removedCallers(p, n)
			r.Indexer = p.Configured() && !n.Configured()
		}
	}
	return r
}

// removedCallers are prev's callers whose (arr, key) pair no caller of next
// names; a route change keeps the pair.
func removedCallers(prev, next *Indexer) []ExpectedCaller {
	var out []ExpectedCaller
	for _, c := range prev.ExpectedCallers {
		if !slices.ContainsFunc(next.ExpectedCallers, func(n ExpectedCaller) bool {
			return n.Arr == c.Arr && n.KeyID == c.KeyID && n.EnvKey == c.EnvKey
		}) {
			out = append(out, c)
		}
	}
	return out
}

func switchedOff(prev, next *Connections) []string {
	var out []string
	if prev.Radarr.Enabled && !next.Radarr.Enabled {
		out = append(out, "radarr")
	}
	if prev.Sonarr.Enabled && !next.Sonarr.Enabled {
		out = append(out, "sonarr")
	}
	return out
}

func switchedOn(prev, next *Connections) []string {
	return switchedOff(next, prev)
}

func clearedTrackers(prev, next *Indexer) []string {
	kept := next.Trackers()
	var out []string
	for _, tr := range prev.Trackers() {
		if !slices.Contains(kept, tr) {
			out = append(out, tr)
		}
	}
	return out
}

func partRowOf(p Part) partRow {
	var row partRow
	switch v := p.(type) {
	case *Connections:
		row.Connections = *v
	case *Checks:
		row.Checks = *v
	case *Filters:
		row.Filters = *v
	case *Display:
		row.Display = *v
	case *Indexer:
		row.Indexer = *v
	case *Security:
		row.Security = *v
	}
	return row
}

// part is the row's value of part name, a copy.
func (r *partRow) part(name PartName) Part {
	switch name {
	case PartConnections:
		v := r.Connections
		return &v
	case PartChecks:
		v := r.Checks
		return &v
	case PartFilters:
		v := r.Filters
		return &v
	case PartDisplay:
		v := r.Display
		return &v
	case PartIndexer:
		v := r.Indexer
		return &v
	case PartSecurity:
		v := r.Security
		return &v
	}
	return nil
}

// Meta reads part name's version and saved-at time.
func (t *Tables) Meta(r *bolttable.ReadTx, name PartName) (Meta, error) {
	row, found, err := t.parts.Get(r, []byte(name))
	if err != nil || !found {
		return Meta{}, err
	}
	return Meta{Version: row.Version, SavedAt: row.SavedAt.Time()}, nil
}

// Part reads part name, its default while it has no row; nil and no error
// for a name that is no part.
func (t *Tables) Part(r *bolttable.ReadTx, name PartName) (Part, error) {
	if partIndex(name) < 0 {
		return nil, nil
	}
	row, found, err := t.parts.Get(r, []byte(name))
	switch {
	case err != nil:
		return nil, err
	case !found:
		return Default(name), nil
	}
	return row.part(name), nil
}

// readPart reads part name through field, its default while it has no row.
func readPart[P any, PP interface {
	*P
	Part
}](t *Tables, r *bolttable.ReadTx, name PartName, field func(*partRow) P) (P, error) {
	row, found, err := t.parts.Get(r, []byte(name))
	switch {
	case err != nil:
		var zero P
		return zero, err
	case !found:
		return DefaultOf[P, PP](), nil
	}
	return field(&row), nil
}

// Connections reads the Connections part, its default while it has no row.
func (t *Tables) Connections(r *bolttable.ReadTx) (Connections, error) {
	return readPart(t, r, PartConnections, func(row *partRow) Connections { return row.Connections })
}

// Checks reads the Checks part, its default while it has no row.
func (t *Tables) Checks(r *bolttable.ReadTx) (Checks, error) {
	return readPart(t, r, PartChecks, func(row *partRow) Checks { return row.Checks })
}

// Filters reads the Filters part, its default while it has no row.
func (t *Tables) Filters(r *bolttable.ReadTx) (Filters, error) {
	return readPart(t, r, PartFilters, func(row *partRow) Filters { return row.Filters })
}

// Display reads the Display part, its default while it has no row.
func (t *Tables) Display(r *bolttable.ReadTx) (Display, error) {
	return readPart(t, r, PartDisplay, func(row *partRow) Display { return row.Display })
}

// Indexer reads the Indexer part, its default while it has no row.
func (t *Tables) Indexer(r *bolttable.ReadTx) (Indexer, error) {
	return readPart(t, r, PartIndexer, func(row *partRow) Indexer { return row.Indexer })
}

// Security reads the Security part, its default while it has no row.
func (t *Tables) Security(r *bolttable.ReadTx) (Security, error) {
	return readPart(t, r, PartSecurity, func(row *partRow) Security { return row.Security })
}

// DefaultOf is part P's value before its first save.
func DefaultOf[P any, PP interface {
	*P
	Part
}]() P {
	var p P
	var errs fieldErrors
	PP(&p).normalize(&errs)
	return p
}

// Default returns part name's value before its first save, nil for a name
// that is no part.
func Default(name PartName) Part {
	i := partIndex(name)
	if i < 0 {
		return nil
	}
	p, ok := newPart(i)
	if !ok {
		return nil
	}
	p, _ = Validate(p)
	return p
}

// newPart is a new zero value of partTypes[i].
func newPart(i int) (Part, bool) {
	return reflect.TypeAssert[Part](reflect.New(partTypes[i]))
}
