package settings

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/masked/maskedtest"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// TestSealedValueOpensOnlyInItsPlace: a sealed value copied to another
// field, or left beside a destination it was not sealed for, does not
// open (access rule 7.4), and the stored row never holds the secret's text.
func TestSealedValueOpensOnlyInItsPlace(t *testing.T) {
	st, tables := storetest.Open(t), &Tables{}
	keys := sealed.NewEphemeral()
	tables.BindKeys(keys)
	tables.Bind(Hooks{
		Rejudge:     func(*store.Tx) (Rejudged, error) { return Rejudged{}, nil },
		Unconfigure: func(*store.Tx, Removed, time.Time) error { return nil },
	})
	const key = "sonarr-key-0123456789abcdef"
	conn := &Connections{Sonarr: Arr{URL: "http://sonarr:8989", Enabled: true}, Radarr: Arr{URL: "http://sonarr:8989", Enabled: true}}
	storetest.Write(t, st, func(tx *store.Tx) error {
		_, err := tables.ApplySave(tx, &Save{Part: conn, Against: store.Against{Tag: store.Unsaved}, Secrets: SecretEdit{Set: map[string]masked.Secret{"sonarr.api_key": masked.NewSecret(key)}}}, time.Now())
		return err
	})
	if n := storetest.Count(t, st, "settings", "instr(body, ?) > 0", key); n != 0 {
		t.Error("the part's body holds the secret")
	}
	var v string
	storetest.Read(t, st, func(r *store.ReadTx) error {
		row, err := tables.read(r, PartConnections)
		v = row.sealed["sonarr.api_key"]
		return err
	})
	if v == "" || strings.Contains(v, key) {
		t.Fatalf("stored value %q, want sealed text", v)
	}
	sonarr, _ := secretFieldOf(SecretSonarrAPIKey)
	radarr, _ := secretFieldOf(SecretRadarrAPIKey)
	if got := openSecret(keys, &sonarr, conn, v); got.State != SecretSet || got.Value.Reveal() != key {
		t.Fatalf("the value in its own place = %v, want set", got.State)
	}
	if got := openSecret(keys, &radarr, conn, v); got.State != SecretUnreadable {
		t.Errorf("the value copied to radarr's field (same URL) = %v, want unreadable", got.State)
	}
	moved := *conn
	moved.Sonarr.URL = "http://elsewhere:8989"
	if got := openSecret(keys, &sonarr, &moved, v); got.State != SecretUnreadable {
		t.Errorf("the value beside another destination = %v, want unreadable", got.State)
	}
}

// TestSecretTypesHoldNoText is maskedtest.Unmasked over the types that hold
// a secret's value: each text field is a reviewed path, state or name, and
// Saved.Part is a part, which holds no secret (TestFieldKinds walks it). A
// Stamp is a random tag and httpwire's mark of a request.
func TestSecretTypesHoldNoText(t *testing.T) {
	allow := maskedtest.Allow{Types: []reflect.Type{reflect.TypeFor[time.Time](), reflect.TypeFor[store.Stamp]()}, Fields: []maskedtest.Field{
		{In: reflect.TypeFor[Saved](), Name: "Part"},
		{In: reflect.TypeFor[Secret](), Name: "State"},
		{In: reflect.TypeFor[SecretEdit](), Name: "Set"},
		{In: reflect.TypeFor[SecretEdit](), Name: "Clear"},
		{In: reflect.TypeFor[SecretOutcome](), Name: "Name"},
		{In: reflect.TypeFor[SecretOutcome](), Name: "Path"},
		{In: reflect.TypeFor[SecretOutcome](), Name: "Change"},
	}}
	if got := maskedtest.Unmasked(allow, reflect.TypeFor[Secret](), reflect.TypeFor[SecretEdit](), reflect.TypeFor[SecretOutcome](), reflect.TypeFor[Saved]()); len(got) > 0 {
		t.Errorf("text fields beside a secret: %v", got)
	}
}
