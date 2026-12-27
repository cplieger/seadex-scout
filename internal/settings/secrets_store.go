package settings

import (
	"errors"
	"log/slog"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/envx"
	"github.com/cplieger/seadex-scout/internal/store"
)

// SecretOutcome is one stored secret after a save: its name, its path in
// its part, what the save did to it, and the secret as it now stands.
type SecretOutcome struct {
	Name   SecretName
	Path   string
	Change SecretChange
	Secret Secret
}

// errUnreadableMove marks a kept secret that does not open while the save
// changes where it is sent.
var errUnreadableMove = errors.New("settings: an unreadable secret's destination changed")

// sealSecrets is the part's sealed secrets after edit, over the stored set
// old and the part moving from prev to next, with each one's outcome. A
// kept secret whose destination changes is sealed again for next; one that
// does not open refuses that change with a field error on its path.
func (t *Tables) sealSecrets(old map[string]string, prev, next Part, edit *SecretEdit) (map[string]string, []SecretOutcome, error) {
	out := maps.Clone(old)
	var outcomes []SecretOutcome
	var errs fieldErrors
	for _, f := range partSecrets(next.PartName()) {
		v, written := old[f.field]
		sealedValue, o, err := t.sealSecret(&f, v, written, prev, next, edit)
		switch {
		case errors.Is(err, errUnreadableMove):
			errs.add(f.field, CodeInvalid, "cannot be opened with this key file; enter it again or clear it before changing where it is sent")
			continue
		case err != nil:
			return nil, nil, err
		}
		if o.Change != SecretKept || sealedValue != v {
			if out == nil {
				out = map[string]string{}
			}
			out[f.field] = sealedValue
		}
		outcomes = append(outcomes, o)
	}
	if len(errs.list) > 0 {
		return nil, nil, &InvalidError{Part: next.PartName(), Fields: errs.list}
	}
	return out, outcomes, nil
}

// sealSecret is f's stored value after edit, over its stored value v
// (written false for none) and the part moving from prev to next, with its
// outcome; errUnreadableMove refuses moving an unreadable secret.
func (t *Tables) sealSecret(f *secretField, v string, written bool, prev, next Part, edit *SecretEdit) (string, SecretOutcome, error) {
	o := SecretOutcome{Name: f.name, Path: f.field, Change: SecretKept}
	if value, ok := edit.Set[f.field]; ok {
		o.Change, o.Secret = SecretReplaced, Secret{Value: value, State: SecretSet}
		sealedValue, err := t.keys.SealAtRest(secretPurpose(f, next), []byte(value.Reveal()))
		return sealedValue, o, err
	}
	if slices.Contains(edit.Clear, f.field) {
		o.Change, o.Secret = SecretCleared, Secret{State: SecretNotSet}
		return "", o, nil
	}
	if !written {
		o.Secret = Secret{State: SecretNotSet}
		return v, o, nil
	}
	o.Secret = openSecret(t.keys, f, prev, v)
	switch {
	case secretPurpose(f, prev) == secretPurpose(f, next), o.Secret.State == SecretNotSet:
		return v, o, nil
	case o.Secret.State == SecretUnreadable:
		return "", o, errUnreadableMove
	}
	sealedValue, err := t.keys.SealAtRest(secretPurpose(f, next), []byte(o.Secret.Value.Reveal()))
	return sealedValue, o, err
}

// withFieldErrors is the refusal of a save of part name whose validation
// answered err and whose secret edit found extra: one *InvalidError holding
// both lists, or err itself when it is another failure.
func withFieldErrors(name PartName, err error, extra []FieldError) error {
	if err == nil {
		return &InvalidError{Part: name, Fields: extra}
	}
	ie, ok := errors.AsType[*InvalidError](err)
	if !ok {
		return err
	}
	return &InvalidError{Part: name, Fields: append(slices.Clone(ie.Fields), extra...)}
}

// Secrets reads every stored secret, each opened with the bound key file:
// not set while its row never held one or it was cleared, unreadable while
// its value does not open.
func (t *Tables) Secrets(r *bolttable.ReadTx) (map[SecretName]Secret, error) {
	out := make(map[SecretName]Secret, len(secretFields))
	for _, name := range secretParts() {
		row, found, err := t.parts.Get(r, []byte(name))
		if err != nil {
			return nil, err
		}
		p := row.part(name)
		if !found {
			p = Default(name)
		}
		for _, f := range partSecrets(name) {
			out[f.name] = openSecret(t.keys, &f, p, row.Sealed[f.field])
		}
	}
	return out, nil
}

// secretParts are the parts holding a stored secret, in Parts order.
func secretParts() []PartName {
	var out []PartName
	for _, p := range Parts() {
		if len(partSecrets(p)) > 0 {
			out = append(out, p)
		}
	}
	return out
}

// HasSealed reports whether any part row holds a sealed secret, which only
// the key file that sealed it opens.
func (t *Tables) HasSealed(r *bolttable.ReadTx) (bool, error) {
	for _, name := range secretParts() {
		row, _, err := t.parts.Get(r, []byte(name))
		if err != nil {
			return false, err
		}
		for _, v := range row.Sealed {
			if v != "" {
				return true, nil
			}
		}
	}
	return false, nil
}

// SecretVars are the stored secrets' seeding variables.
type SecretVars interface {
	// Set reports whether name's variable or its _FILE form is set, reading
	// neither.
	Set(name SecretName) bool
	// Read reads name's variable as SecretWithSource does.
	Read(name SecretName) (string, envx.SecretSource, error)
}

// EnvVars are the seeding variables of the process environment.
type EnvVars struct{}

// Set reports whether name or name_FILE is set to a value.
func (EnvVars) Set(name SecretName) bool {
	return os.Getenv(string(name)) != "" || os.Getenv(string(name)+"_FILE") != ""
}

// Read is SecretWithSource.
func (EnvVars) Read(name SecretName) (string, envx.SecretSource, error) {
	return SecretWithSource(name)
}

// SeedSecrets writes, at a start, each stored secret whose row was never
// written from its variable in vars, sealed for its row and destination,
// raising each written part's version: one INFO line names each secret
// seeded by its part and path, with the variable or _FILE variable that
// supplied it. Each secret already written whose variable is still set gets
// one WARN naming the variable, which is not read. A variable that cannot
// be read, or whose value checkSecretValue refuses, fails only its own
// secret, named by its variable in an ERROR line.
func (t *Tables) SeedSecrets(tx *store.Tx, vars SecretVars, now time.Time) error {
	var seeded []any
	for _, name := range secretParts() {
		s, err := t.seedPart(tx, name, vars, now)
		if err != nil {
			return err
		}
		seeded = append(seeded, s...)
	}
	if len(seeded) > 0 {
		tx.Line(slog.LevelInfo, "secrets seeded into Settings from the environment", slog.Group("seeded", seeded...))
	}
	return nil
}

// seedPart seeds part name's never-written secrets, answering the seed
// line's attribute for each one.
func (t *Tables) seedPart(tx *store.Tx, name PartName, vars SecretVars, now time.Time) ([]any, error) {
	key := []byte(name)
	row, found, err := t.parts.Get(tx.Read(), key)
	if err != nil {
		return nil, err
	}
	p := row.part(name)
	if !found {
		p = Default(name)
		row = partRowOf(p)
	}
	var seeded []any
	for _, f := range partSecrets(name) {
		_, written := row.Sealed[f.field]
		sealedValue, variable, ok := t.seedValue(&f, p, written, vars)
		if !ok {
			continue
		}
		if row.Sealed == nil {
			row.Sealed = map[string]string{}
		}
		row.Sealed[f.field] = sealedValue
		seeded = append(seeded, slog.String(string(name)+"."+f.field, variable))
	}
	if len(seeded) == 0 {
		return nil, nil
	}
	row.Version, row.SavedAt = row.Version+1, store.MillisOf(now)
	return seeded, t.parts.Put(tx.Tx, key, &row)
}

// seedValue is f's variable sealed for p and the variable that supplied
// it, ok false when it seeds nothing: beside a written row (a WARN while the
// variable is set, which is not read), unset, or unreadable, refused or
// unsealable (an ERROR).
func (t *Tables) seedValue(f *secretField, p Part, written bool, vars SecretVars) (sealedValue, variable string, ok bool) {
	if written {
		if vars.Set(f.name) {
			slog.Warn("a secret's variable is set, but Settings holds the secret and the variable is not read; change the secret in Settings",
				"variable", string(f.name), "part", string(f.part))
		}
		return "", "", false
	}
	v, src, err := vars.Read(f.name)
	switch {
	case err != nil:
		slog.Error("a secret's variable could not be read; the secret is not seeded", "variable", string(f.name), "reason", SecretReadReason(err))
		return "", "", false
	case v == "":
		return "", "", false
	}
	if _, msg := checkSecretValue(f, v); msg != "" {
		slog.Error("a secret's variable holds a value Settings refuses; the secret is not seeded", "variable", string(f.name), "reason", msg)
		return "", "", false
	}
	sealedValue, err = t.keys.SealAtRest(secretPurpose(f, p), []byte(v))
	if err != nil {
		slog.Error("a secret's variable could not be sealed into Settings; the secret is not seeded", "variable", string(f.name), "error", err)
		return "", "", false
	}
	variable = string(f.name)
	if src == envx.SecretSourceFile {
		variable += "_FILE"
	}
	return sealedValue, variable, true
}
