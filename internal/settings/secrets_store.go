package settings

import (
	"errors"
	"maps"
	"slices"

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
// its value does not open or its part's row cannot be read. The error is
// each such row's, beside the secrets of the others.
func (t *Tables) Secrets(r *store.ReadTx) (map[SecretName]Secret, error) {
	out := make(map[SecretName]Secret, len(secretFields))
	errs := make([]error, 0, len(secretFields))
	for _, name := range secretParts() {
		s, err := t.read(r, name)
		errs = append(errs, err)
		for _, f := range partSecrets(name) {
			if err != nil {
				out[f.name] = Secret{State: SecretUnreadable}
				continue
			}
			out[f.name] = openSecret(t.keys, &f, s.part, s.sealed[f.field])
		}
	}
	return out, errors.Join(errs...)
}

// Secret reads the stored secret name as Secrets does, from its part's row
// alone.
func (t *Tables) Secret(r *store.ReadTx, name SecretName) (Secret, error) {
	f := &secretFields[slices.IndexFunc(secretFields, func(f secretField) bool { return f.name == name })]
	s, err := t.read(r, f.part)
	if err != nil {
		return Secret{State: SecretUnreadable}, err
	}
	return openSecret(t.keys, f, s.part, s.sealed[f.field]), nil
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

// HasSealed reports whether a secret is stored, which only the key file that
// sealed it opens.
func (*Tables) HasSealed(r *store.ReadTx) (bool, error) {
	return store.Value[bool](r, "select exists (select 1 from settings_secrets where sealed is not null)")
}
