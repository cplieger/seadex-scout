package wirespec_test

import (
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// credentialName is a JSON field name that could carry a credential.
var credentialName = regexp.MustCompile(`key|token|secret|password|passkey`)

// notCredentials are the text fields whose names match credentialName but
// carry no credential, each with the reason.
var notCredentials = map[string]string{
	"Copy.release_key":          "a release's identity: its tracker and torrent id",
	"CopyRelease.release_key":   "a release's identity: its tracker and torrent id",
	"Dismissal.release_key":     "the identity of the release a dismissal was made against",
	"CopyDismissal.release_key": "the identity of the release a dismissal was made against",
	"DismissalSet.release_key":  "the identity of the release a dismissal is made against",
	"DismissalItem.release_key": "the identity of the release a dismissal is made against",
	"ReleaseItem.key":           "a feed item's identity: its tracker and torrent id",
	"PartSettings.secrets":      "each stored secret's state and change by its path, never its value",
}

// writeOnly are the save body fields a secret enters by, each with the
// reason: a request carries them, and no answer does.
var writeOnly = map[string]string{
	"ArrConnectionSave.api_key": "an arr's API key, sealed into Settings by the save",
	"IndexerSave.prowlarr_key":  "Prowlarr's API key, sealed into Settings by the save",
	"IndexerSave.ab_passkey":    "the AnimeBytes passkey, sealed into Settings by the save",
	"OIDCSave.client_secret":    "the OIDC client secret, sealed into Settings by the save",
}

// shownOnce are the fields that carry a credential the owner sees once, in
// the answer of the ShownOnce row that minted it, each with the reason.
var shownOnce = map[string]string{
	"FeedKeyCreated.key": "a new feed key, shown once to the owner who created it",
}

// holdsText reports that a value of t can carry free text: a string that is
// none of enums, directly or through a pointer, slice, array or map.
func holdsText(t reflect.Type, enums []reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return holdsText(t.Elem(), enums)
	case reflect.Map:
		return holdsText(t.Key(), enums) || holdsText(t.Elem(), enums)
	case reflect.String:
		return !slices.Contains(enums, t)
	default:
		return false
	}
}

// credentialFields lists "Type.json_name" for every field reachable from
// roots that can hold text and whose JSON name matches credentialName,
// unless allowed. A field of a struct type is judged by its own fields.
func credentialFields(roots, enums []reflect.Type, allowed map[string]string) []string {
	seen := map[reflect.Type]bool{}
	var out []string
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
			if t.Kind() == reflect.Map {
				walk(t.Key())
			}
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || seen[t] {
			return
		}
		seen[t] = true
		for f := range t.Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" || !f.IsExported() {
				continue
			}
			if name == "" {
				name = f.Name
			}
			id := t.Name() + "." + name
			if _, ok := allowed[id]; !ok && holdsText(f.Type, enums) && credentialName.MatchString(strings.ToLower(name)) {
				out = append(out, id)
			}
			walk(f.Type)
		}
	}
	for _, r := range roots {
		if r != nil {
			walk(r)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestNoCredentialField pins that no wire type has a field named for a
// credential, so no answer has a place to carry one.
func TestNoCredentialField(t *testing.T) {
	t.Run("the wire contract", func(t *testing.T) {
		allowed := maps.Clone(notCredentials)
		maps.Copy(allowed, shownOnce)
		maps.Copy(allowed, writeOnly)
		if got := credentialFields(wireRoots(t), wirespec.Enums(), allowed); len(got) > 0 {
			t.Errorf("credential-named wire fields %v: rename them, or allow one in notCredentials with its reason", got)
		}
	})
	t.Run("a credential shown once is answered by ShownOnce rows only", func(t *testing.T) {
		enums := wirespec.Enums()
		var reached []string
		for _, ep := range derived(t).Endpoints {
			for _, id := range credentialFields([]reflect.Type{ep.Params, ep.Query, ep.Request}, enums, notCredentials) {
				if _, ok := shownOnce[id]; ok {
					t.Errorf("%s takes %s, a credential shown once, in its request", ep.Name, id)
				}
			}
			for _, id := range credentialFields([]reflect.Type{ep.Response}, enums, notCredentials) {
				if _, ok := shownOnce[id]; !ok {
					continue
				}
				reached = append(reached, id)
				if !ep.ShownOnce {
					t.Errorf("%s answers %s, a credential shown once, but is not ShownOnce", ep.Name, id)
				}
			}
		}
		for id := range shownOnce {
			if !slices.Contains(reached, id) {
				t.Errorf("%s is shown once but no endpoint answers it; delete its entry", id)
			}
		}
	})
	t.Run("a write-only secret field is in requests only", func(t *testing.T) {
		enums := wirespec.Enums()
		taken := map[string]bool{}
		for _, ep := range derived(t).Endpoints {
			for _, id := range credentialFields([]reflect.Type{ep.Response}, enums, notCredentials) {
				if _, ok := writeOnly[id]; ok {
					t.Errorf("%s answers %s, a write-only secret field", ep.Name, id)
				}
			}
			for _, id := range credentialFields([]reflect.Type{ep.Request}, enums, notCredentials) {
				taken[id] = true
			}
		}
		for id := range writeOnly {
			if !taken[id] {
				t.Errorf("%s is write-only but no request takes it; delete its entry", id)
			}
		}
	})
	t.Run("each allowed field is a text field of the wire", func(t *testing.T) {
		all := credentialFields(wireRoots(t), wirespec.Enums(), nil)
		for id := range notCredentials {
			if !slices.Contains(all, id) {
				t.Errorf("%s is allowed but is no credential-named text field of the wire; delete its entry", id)
			}
		}
	})
	t.Run("a credential-named field fails", func(t *testing.T) {
		type state string
		type inner struct {
			Passkey string `json:"ab_passkey"`
			KeyID   uint64 `json:"key_id"`
			Token   state  `json:"token_state"`
		}
		type outer struct {
			Items []inner          `json:"items"`
			Keys  map[string]inner `json:"keys"`
		}
		got := credentialFields([]reflect.Type{reflect.TypeFor[outer]()}, []reflect.Type{reflect.TypeFor[state]()}, nil)
		if want := []string{"inner.ab_passkey", "outer.keys"}; !slices.Equal(got, want) {
			t.Errorf("fields = %v, want %v", got, want)
		}
	})
}
