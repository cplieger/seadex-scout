package settings

import (
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/seadex-scout/internal/store"
)

// OpSave is a settings save, one transaction whether or not it re-judges.
var OpSave = store.Op{Name: "settings.save"}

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
	// Moved are "sonarr" or "radarr", whose address this save replaced.
	Moved []string
	// Trackers are "nyaa" or "ab", whose Prowlarr Torznab URL this save
	// cleared.
	Trackers []string
	// Indexer is set when this save cleared the last Prowlarr Torznab URL.
	Indexer bool
}

func (r *Removed) empty() bool {
	return len(r.Arrs)+len(r.Moved)+len(r.Trackers) == 0 && !r.Indexer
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
	// Unconfigure deletes the health rows of the removed components, which
	// ends their problems, and forgets what was read of a moved arr.
	Unconfigure func(tx *store.Tx, r Removed, now time.Time) error
}

// Saved is a committed save's answer.
type Saved struct {
	Meta
	// Part is the part as stored: validated and normalized.
	Part Part
	// Secrets are the part's stored secrets after the save, each with what
	// the save did to it, in the fixed order.
	Secrets []SecretOutcome
	// Rejudged is set when the save re-judged (Rejudges true).
	Rejudged Rejudged
	Rejudges bool
}

// Meta is a stored part's version, saved-at time and stamp; the two first are
// zero while the part has no row.
type Meta struct {
	SavedAt time.Time
	Stamp   store.Stamp
	Version uint64
}

// Tables is the one writer of the settings and their secrets.
type Tables struct {
	hooks Hooks
	// keys seals and opens the stored secrets (BindKeys).
	keys *sealed.Sealer
}

// stored is one part as the store holds it: its value, its default while it
// was never saved, and its sealed secrets by field path.
type stored struct {
	part   Part
	sealed map[string]string
	Meta
}

// read reads part name with its secrets.
func (*Tables) read(r *store.ReadTx, name PartName) (stored, error) {
	s := stored{part: Default(name), sealed: map[string]string{}, Stamp: store.Stamp{Tag: store.Unsaved}}
	i := partIndex(name)
	if i < 0 {
		return s, nil
	}
	saved, found, err := store.One(r, func(scan store.Scan) (stored, error) {
		var out stored
		var at store.Millis
		out.part, _ = newPart(i)
		err := scan(&out.Version, &at, store.JSON(out.part), &out.Stamp.Tag, &out.Stamp.From.Tag, &out.Stamp.From.Attempt)
		out.SavedAt, out.sealed = at.Time(), s.sealed
		return out, err
	}, "select version, saved_at, body, tag, from_tag, attempt from settings where part = ?", string(name))
	if err != nil {
		return s, err
	}
	if found {
		s = saved
	}
	return s, store.Each(r, func(scan store.Scan) error {
		var field, value string
		err := scan(&field, &value)
		s.sealed[field] = value
		return err
	}, "select field, sealed from settings_secrets where part = ? and sealed is not null", string(name))
}

// write stores s's part and secrets.
func (*Tables) write(tx *store.Tx, s *stored) error {
	name := string(s.part.PartName())
	if _, err := tx.ExecFor([]string{store.TopicSettings}, `insert into settings (part, version, saved_at, body, tag, from_tag, attempt) values (?, ?, ?, ?, ?, ?, ?)
		on conflict (part) do update set version = excluded.version, saved_at = excluded.saved_at, body = excluded.body,
		tag = excluded.tag, from_tag = excluded.from_tag, attempt = excluded.attempt`,
		name, s.Version, store.MillisOf(s.SavedAt), store.JSON(s.part), s.Stamp.Tag, s.Stamp.From.Tag, s.Stamp.From.Attempt); err != nil {
		return err
	}
	if _, err := tx.Exec("delete from settings_secrets where part = ?", name); err != nil {
		return err
	}
	for _, field := range slices.Sorted(maps.Keys(s.sealed)) {
		if s.sealed[field] == "" {
			continue
		}
		if _, err := tx.Exec("insert into settings_secrets (part, field, sealed) values (?, ?, ?)", name, field, s.sealed[field]); err != nil {
			return err
		}
	}
	return nil
}

// BindKeys sets the key file's Sealer the stored secrets seal and open
// under; bind it before the first read or write of a secret. Until then, or
// with a nil Sealer, no secret can be written and every stored one reads
// unreadable.
func (t *Tables) BindKeys(keys *sealed.Sealer) { t.keys = keys }

// Bind sets the hooks every later Apply calls; bind them before the first
// Apply.
func (t *Tables) Bind(h Hooks) { t.hooks = h }

// Save is one settings save: Part over the state Against names, with what it
// does to the part's stored secrets.
type Save struct {
	Part    Part
	Against store.Against
	Secrets SecretEdit
}

// Apply is ApplySave of p over its stored version loaded, 0 for a part never
// saved, with no secret edit.
func (t *Tables) Apply(tx *store.Tx, p Part, loaded uint64, now time.Time) (Saved, error) {
	m, err := t.Meta(tx.Read(), p.PartName())
	if err != nil {
		return Saved{}, err
	}
	s := &Save{Part: p, Against: store.Against{Tag: m.Stamp.Tag}}
	if m.Version != loaded {
		s.Against.Tag = "" // no state's tag, so the save is refused once it validates
	}
	return t.ApplySave(tx, s, now)
}

// ApplySave writes s.Part as its part's next version in tx, refused with
// *InvalidError when the part or the secret edit does not validate, and with
// *StaleError when another save came before it. A save that is on the disk
// already changes nothing and answers what is there now. A kept secret whose
// destination moves is sealed again in the same write, or refuses the move
// when it does not open (sealSecrets); the hooks the change calls run in the
// same tx (afterWrite).
func (t *Tables) ApplySave(tx *store.Tx, s *Save, now time.Time) (Saved, error) {
	name := s.Part.PartName()
	old, err := t.read(tx.Read(), name)
	if err != nil {
		return Saved{}, err
	}
	here, stale := old.Stamp.Judge(s.Against)
	if here {
		return t.savedAlready(&old, &s.Secrets), nil
	}
	prev := old.part
	var errs fieldErrors
	s.Secrets.check(name, &errs)
	next, err := Validate(s.Part)
	if err != nil || len(errs.list) > 0 {
		return Saved{}, withFieldErrors(name, err, errs.list)
	}
	if stale {
		return Saved{}, &StaleError{Part: name, SavedAt: old.SavedAt}
	}
	sealedNext, outcomes, err := t.sealSecrets(old.sealed, prev, next, &s.Secrets)
	if err != nil {
		return Saved{}, err
	}
	stampCadence(next, prev, now)
	row := stored{part: next, sealed: sealedNext, Version: old.Version + 1, SavedAt: store.MillisOf(now).Time(), Stamp: store.Next(s.Against)}
	if werr := t.write(tx, &row); werr != nil {
		return Saved{}, werr
	}
	savedLine(tx, name, row.Version, prev, next, outcomes, t.hooks.Holds)
	saved := Saved{Part: next, Secrets: outcomes, Meta: row.Meta}
	if err := t.afterWrite(tx, prev, next, now, &saved); err != nil {
		return Saved{}, err
	}
	return saved, nil
}

// savedAlready is the answer to a save that is on the disk: the part as it
// is, and what the save did to each secret, which its edit says.
func (t *Tables) savedAlready(s *stored, edit *SecretEdit) Saved {
	out := Saved{Part: s.part, Meta: s.Meta}
	for _, f := range partSecrets(s.part.PartName()) {
		o := SecretOutcome{Name: f.name, Path: f.field, Change: SecretKept, Secret: openSecret(t.keys, &f, s.part, s.sealed[f.field])}
		if _, set := edit.Set[f.field]; set {
			o.Change = SecretReplaced
		} else if slices.Contains(edit.Clear, f.field) {
			o.Change = SecretCleared
		}
		out.Secrets = append(out.Secrets, o)
	}
	return out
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

// removed names what next takes out of the configuration prev had.
func removed(prev, next Part) Removed {
	var r Removed
	switch n := next.(type) {
	case *Connections:
		if p, ok := prev.(*Connections); ok {
			r.Arrs, r.Moved = switchedOff(p, n), moved(p, n)
		}
	case *Indexer:
		if p, ok := prev.(*Indexer); ok {
			r.Trackers = clearedTrackers(p, n)
			r.Indexer = p.Configured() && !n.Configured()
		}
	}
	return r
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

func moved(prev, next *Connections) []string {
	var out []string
	if prev.Radarr.URL != "" && prev.Radarr.URL != next.Radarr.URL {
		out = append(out, "radarr")
	}
	if prev.Sonarr.URL != "" && prev.Sonarr.URL != next.Sonarr.URL {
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

// Meta reads part name's version and saved-at time.
func (t *Tables) Meta(r *store.ReadTx, name PartName) (Meta, error) {
	s, err := t.read(r, name)
	return s.Meta, err
}

// Part reads part name, its default while it was never saved; nil and no
// error for a name that is no part.
func (t *Tables) Part(r *store.ReadTx, name PartName) (Part, error) {
	s, err := t.read(r, name)
	return s.part, err
}

// partOf reads part P, its default while it was never saved.
func partOf[P any, PP interface {
	*P
	Part
}](t *Tables, r *store.ReadTx) (P, error) {
	p, err := t.Part(r, PP(new(P)).PartName())
	if v, ok := p.(PP); ok && err == nil {
		return *v, nil
	}
	var zero P
	return zero, err
}

// Connections reads the Connections part.
func (t *Tables) Connections(r *store.ReadTx) (Connections, error) { return partOf[Connections](t, r) }

// Checks reads the Checks part.
func (t *Tables) Checks(r *store.ReadTx) (Checks, error) { return partOf[Checks](t, r) }

// Filters reads the Filters part.
func (t *Tables) Filters(r *store.ReadTx) (Filters, error) { return partOf[Filters](t, r) }

// Display reads the Display part.
func (t *Tables) Display(r *store.ReadTx) (Display, error) { return partOf[Display](t, r) }

// Indexer reads the Indexer part.
func (t *Tables) Indexer(r *store.ReadTx) (Indexer, error) { return partOf[Indexer](t, r) }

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

// partIndex is name's place in Parts, -1 for no such part.
func partIndex(name PartName) int {
	for i, n := range Parts() {
		if n == name {
			return i
		}
	}
	return -1
}

// newPart is a new zero value of partTypes[i].
func newPart(i int) (Part, bool) {
	return reflect.TypeAssert[Part](reflect.New(partTypes[i]))
}
