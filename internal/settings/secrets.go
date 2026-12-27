package settings

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed"
	"github.com/cplieger/seadex-scout/internal/tracker"
)

// SecretName is one of the fixed secrets, named by the environment variable
// that seeds it, each also read from its _FILE form.
type SecretName string

// The fixed secret names. They are permanent: no setting renames them.
//
//nolint:gosec // G101: environment variable names, not credentials
const (
	SecretSonarrAPIKey     SecretName = "SONARR_API_KEY"
	SecretRadarrAPIKey     SecretName = "RADARR_API_KEY"
	SecretProwlarrKey      SecretName = "SEADEX_SCOUT_PROWLARR_KEY"
	SecretABPasskey        SecretName = "SEADEX_SCOUT_AB_PASSKEY"
	SecretOIDCClientSecret SecretName = "SEADEX_SCOUT_OIDC_CLIENT_SECRET"
	SecretFeedKey          SecretName = "SEADEX_SCOUT_FEED_KEY"
)

type secretField struct {
	name SecretName
	part PartName
	// field is the secret's path inside its part.
	field string
	// fixed is where the code sends the secret when no setting says, and
	// targets are the paths, inside the same part, of the fields holding
	// where it is sent; the seal binds both.
	fixed   string
	targets []string
	// outbound marks the secrets the credentials component judges at their
	// uses, each an API key or passkey whose value takes only keyAlphabet.
	outbound bool
	// stored marks a write-only row of its part; SEADEX_SCOUT_FEED_KEY is
	// read from the environment alone.
	stored bool
}

// secretFields are the fixed secrets, each with its part, its field and
// where it is sent: the one table the save, the seal, the person-only
// guard and the reads take them from.
var secretFields = []secretField{
	{name: SecretSonarrAPIKey, part: PartConnections, field: "sonarr.api_key", targets: []string{"sonarr.url"}, outbound: true, stored: true},
	{name: SecretRadarrAPIKey, part: PartConnections, field: "radarr.api_key", targets: []string{"radarr.url"}, outbound: true, stored: true},
	{
		name: SecretProwlarrKey, part: PartIndexer, field: "prowlarr_key",
		targets: []string{"nyaa_torznab_url", "ab_torznab_url"}, outbound: true, stored: true,
	},
	// The passkey goes only into the AnimeBytes download links the indexer
	// builds on the tracker's own site.
	{name: SecretABPasskey, part: PartIndexer, field: "ab_passkey", fixed: animeBytesSite(), outbound: true, stored: true},
	{name: SecretOIDCClientSecret, part: PartSecurity, field: "oidc.client_secret", targets: []string{"oidc.issuer"}, stored: true},
	{name: SecretFeedKey, part: PartIndexer, field: "feed_key"},
}

// animeBytesSite is the AnimeBytes site the tracker table names.
func animeBytesSite() string {
	t, _ := tracker.Lookup(tracker.NameAnimeBytes)
	return t.BaseURL
}

// OutboundSecrets lists the secrets the credentials component judges, in
// the fixed order.
func OutboundSecrets() []SecretName {
	var out []SecretName
	for _, s := range secretFields {
		if s.outbound {
			out = append(out, s.name)
		}
	}
	return out
}

// SecretNames lists the fixed secret names.
func SecretNames() []SecretName {
	out := make([]SecretName, len(secretFields))
	for i, s := range secretFields {
		out[i] = s.name
	}
	return out
}

// StoredSecrets lists the secrets held as rows of their parts, in the fixed
// order.
func StoredSecrets() []SecretName {
	var out []SecretName
	for _, s := range secretFields {
		if s.stored {
			out = append(out, s.name)
		}
	}
	return out
}

// SecretField is the part and field whose secret state name is; ok is false
// for a name outside the fixed names.
func SecretField(name SecretName) (part PartName, field string, ok bool) {
	f, ok := secretFieldOf(name)
	if !ok {
		return "", "", false
	}
	return f.part, f.field, true
}

func secretFieldOf(name SecretName) (secretField, bool) {
	i := slices.IndexFunc(secretFields, func(s secretField) bool { return s.name == name })
	if i < 0 {
		return secretField{}, false
	}
	return secretFields[i], true
}

// partSecrets are the stored secrets of part, in the fixed order.
func partSecrets(part PartName) []secretField {
	var out []secretField
	for _, s := range secretFields {
		if s.stored && s.part == part {
			out = append(out, s)
		}
	}
	return out
}

// SecretPaths are the paths of part's stored secrets, in the fixed order.
func SecretPaths(part PartName) []string {
	secrets := partSecrets(part)
	out := make([]string, 0, len(secrets))
	for _, s := range secrets {
		out = append(out, s.field)
	}
	return out
}

// ErrUnknownSecret matches a secret named by a variable outside the fixed
// names.
var ErrUnknownSecret = errors.New("settings: not a fixed secret name")

// ParseSecretName resolves name to a fixed secret name, refusing any other
// variable with ErrUnknownSecret.
func ParseSecretName(name string) (SecretName, error) {
	n := SecretName(name)
	if !slices.Contains(SecretNames(), n) {
		return "", ErrUnknownSecret
	}
	return n, nil
}

// SecretWithSource reads name's variable, its _FILE form first, with the
// channel that supplied it: envx.SecretSourceEnv, envx.SecretSourceFile, or
// envx.SecretSourceNone for an unset secret. An unset secret is "" with a
// nil error; an unreadable _FILE is an error that names the variable and
// never the value.
func SecretWithSource(name SecretName) (string, envx.SecretSource, error) {
	if _, err := ParseSecretName(string(name)); err != nil {
		return "", envx.SecretSourceNone, err
	}
	v, src, err := envx.SecretWithSource(envx.Key(name))
	if _, missing := errors.AsType[*envx.MissingError](err); missing {
		return "", envx.SecretSourceNone, nil
	}
	return v, src, err
}

// SecretReadReason is why reading a secret's variable failed, naming no
// path: a _FILE read error quotes the variable's value, which is the secret
// itself when it was set in the _FILE variable by mistake.
func SecretReadReason(err error) string {
	switch {
	case errors.Is(err, envx.ErrBlankSecretFile):
		return "its _FILE variable names a blank file"
	case errors.Is(err, fs.ErrNotExist):
		return "its _FILE variable names no file"
	case errors.Is(err, fs.ErrPermission):
		return "its _FILE variable names a file this process may not read"
	}
	return "it cannot be read"
}

// SecretState is a stored secret's state as a read answers it.
type SecretState string

// The secret states (access standard rule 7.1).
const (
	SecretSet        SecretState = "set"
	SecretNotSet     SecretState = "not_set"
	SecretUnreadable SecretState = "unreadable"
)

// SecretChange is what a save did to one stored secret.
type SecretChange string

// The secret changes a save answers (rule 7.1).
const (
	SecretKept     SecretChange = "kept"
	SecretReplaced SecretChange = "replaced"
	SecretCleared  SecretChange = "cleared"
)

// Secret is one stored secret as the app holds it: its state and, while
// set, its value.
type Secret struct {
	Value masked.Secret
	State SecretState
}

// SecretEdit is what a save does to its part's stored secrets: Set
// replaces each path's secret with its non-empty value, Clear clears each
// path it lists, and a path neither names keeps its secret.
type SecretEdit struct {
	Set   map[string]masked.Secret
	Clear []string
}

// maxSecretBytes bounds a secret's value, far above any API key, passkey or
// client secret.
const maxSecretBytes = 4096

// keyAlphabet is every byte an outbound key may hold: arrapi refuses an arr
// key with any other byte, and the Prowlarr key and the passkey take the
// same rule, though the indexer sends them in a header and a link.
const keyAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-"

// checkSecretValue is the one rule f's value meets, at a save and at the
// seed, so it is sent exactly as entered: 1 to maxSecretBytes bytes of UTF-8
// with no control character and no white space at either end, and only
// keyAlphabet for an outbound key. It answers the field code and message of
// a value that breaks it, "" for one that meets it; neither names the value.
func checkSecretValue(f *secretField, v string) (code, msg string) {
	switch {
	case v == "":
		return CodeRequired, "must not be empty; list the field in clear to clear it"
	case len(v) > maxSecretBytes:
		return CodeTooLong, "is longer than " + strconv.Itoa(maxSecretBytes) + " bytes"
	case !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl):
		return CodeMalformed, "holds a control character, such as a line ending, or bytes that are not UTF-8"
	case strings.TrimSpace(v) != v:
		return CodeMalformed, "starts or ends with white space"
	case f.outbound && strings.ContainsFunc(v, func(r rune) bool { return !strings.ContainsRune(keyAlphabet, r) }):
		return CodeMalformed, "may hold only ASCII letters, digits, '.', '_' and '-'"
	}
	return "", ""
}

// check adds a field error for each path of e that part cannot take: a set
// or cleared path that is not one of part's secrets, a value
// checkSecretValue refuses, and a path both set and cleared (rule 7.2).
func (e *SecretEdit) check(part PartName, errs *fieldErrors) {
	paths := SecretPaths(part)
	for _, path := range slices.Sorted(maps.Keys(e.Set)) {
		var code, msg string
		if i := slices.IndexFunc(secretFields, func(s secretField) bool { return s.stored && s.part == part && s.field == path }); i >= 0 {
			code, msg = checkSecretValue(&secretFields[i], e.Set[path].Reveal())
		}
		switch {
		case !slices.Contains(paths, path):
			errs.add(path, CodeUnknown, "not a secret of this part")
		case code != "":
			errs.add(path, code, msg)
		case slices.Contains(e.Clear, path):
			errs.add(path, CodeDuplicate, "is both set and cleared")
		}
	}
	for i, path := range e.Clear {
		switch {
		case !slices.Contains(paths, path):
			errs.add("clear["+strconv.Itoa(i)+"]", CodeUnknown, "not a secret of this part")
		case slices.Index(e.Clear, path) != i:
			errs.add("clear["+strconv.Itoa(i)+"]", CodeDuplicate, "lists the field twice")
		}
	}
}

// secretPurpose is the seal of f in a part whose fields hold p's values: the
// app, the store's table, the row, the field and every destination value,
// each part length-prefixed so no two lists share an encoding (rule 7.4).
func secretPurpose(f *secretField, p Part) sealed.Purpose {
	parts := make([]string, 0, 5+len(f.targets))
	parts = append(parts, "seadex-scout", TableName, string(f.part), f.field)
	for _, t := range f.targets {
		parts = append(parts, valueAt(p, t))
	}
	parts = append(parts, f.fixed)
	var b strings.Builder
	b.WriteString("seadex-scout/settings/secret/v1")
	for _, s := range parts {
		b.WriteString("/")
		b.WriteString(strconv.Itoa(len(s)))
		b.WriteString(":")
		b.WriteString(s)
	}
	return sealed.Purpose(b.String())
}

// openSecret is the secret sealed in v under f's purpose over p: not set
// for "", unreadable for a value keys cannot open (another key file, no key
// file, a value copied from another row or destination).
func openSecret(keys *sealed.Sealer, f *secretField, p Part, v string) Secret {
	if v == "" {
		return Secret{State: SecretNotSet}
	}
	plain, _, err := keys.OpenAtRest(secretPurpose(f, p), v)
	if err != nil {
		return Secret{State: SecretUnreadable}
	}
	return Secret{Value: masked.NewSecret(string(plain)), State: SecretSet}
}
