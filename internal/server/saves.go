package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// SettingsWriter commits the settings saves.
type SettingsWriter interface {
	// SaveSettings commits s.Part as its part's next version, refused with
	// a *settings.StaleError unless s.Loaded is the stored version and with
	// a *settings.InvalidError when s.Part does not validate; a Security
	// save is also refused with an *accounts.LastMethodError, an
	// *accounts.RPIDMoveError, account.ErrEnableWithoutSecondFactor,
	// access.ErrRecentAuthRequired or an *account.RulesError on
	// RequireSecondFactor, access's break-glass rule. s.Guard's error
	// refuses it unchanged.
	SaveSettings(ctx context.Context, s *PartSave) (settings.Saved, error)
}

// PartSave is one settings save as a route hands it on.
type PartSave struct {
	Part settings.Part
	// Secrets is what the save does to the part's stored secrets.
	Secrets settings.SecretEdit
	// Guard, when set, runs in the save's transaction on the stored part,
	// on Part validated and on Secrets, before any write.
	Guard func(stored, next settings.Part, secrets *settings.SecretEdit) error
	// By is the principal the save acts for.
	By     access.Principal
	Loaded uint64
	// ConfirmRPIDMove consents to ending the passkeys registered under the
	// relying party the stored public URL gives.
	ConfirmRPIDMove bool
}

// settingsRoutes are the settings saves and the log level.
type settingsRoutes struct {
	rd    *Reads
	saves SettingsWriter
	level *slog.LevelVar
	// person decides a person-only action of the request's row.
	person func(ctx context.Context, action string) error
}

func (sr *settingsRoutes) save(ctx context.Context, c httpwire.Call[wire.SettingsParams, none, wire.SettingsSave, none]) (wire.SettingsSaved, error) {
	name, ok := settings.ParsePart(string(c.Params.Part))
	switch {
	case !ok:
		return wire.SettingsSaved{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "no settings part has this name"}
	case name == settings.PartDisplay:
		return wire.SettingsSaved{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "the Display part saves through PUT /api/v1/me/display"}
	case name == settings.PartSecurity:
		if err := sr.person(ctx, wirespec.PersonSecurityPart); err != nil {
			return wire.SettingsSaved{}, err
		}
	}
	p, edit, e := partOf(name, &c.Body)
	if e != nil {
		return wire.SettingsSaved{}, e
	}
	confirm := c.Body.Security != nil && c.Body.Security.ConfirmRPIDMove
	return sr.commit(ctx, p, edit, c.IfMatch, confirm)
}

func (sr *settingsRoutes) saveDisplay(ctx context.Context, c httpwire.Call[none, none, wire.DisplaySettings, none]) (wire.SettingsSaved, error) {
	d := &settings.Display{Columns: c.Body.Columns, IncludeAltUpgrades: c.Body.IncludeAltUpgrades, ShortcutsOff: c.Body.ShortcutsOff}
	return sr.commit(ctx, d, settings.SecretEdit{}, c.IfMatch, false)
}

// commit saves p with edit over the version the If-Match tag names for the
// request's principal, behind the person-only guard, and answers the saved
// part as a read would, each stored secret with what the save did to it.
func (sr *settingsRoutes) commit(ctx context.Context, p settings.Part, edit settings.SecretEdit, tag string, confirm bool) (wire.SettingsSaved, error) {
	loaded, err := sr.rd.tagged(tag)
	if err != nil {
		return wire.SettingsSaved{}, err
	}
	s := &PartSave{Part: p, Secrets: edit, Loaded: loaded, ConfirmRPIDMove: confirm, By: principalFrom(ctx), Guard: sr.personGuard(ctx)}
	saved, err := sr.saves.SaveSettings(ctx, s)
	if err != nil {
		return wire.SettingsSaved{}, securityRefusal(err)
	}
	out := wire.SettingsSaved{PartSettings: sr.rd.projectPart(saved.Part, saved.Version, saved.SavedAt, savedEntries(saved.Secrets))}
	if saved.Rejudges {
		changed, seq := wire.Count(saved.Rejudged.Changed), wire.FromStore[wire.StoreSeq](saved.Rejudged.Seq)
		out.Changed, out.Seq = &changed, &seq
	}
	return out, nil
}

// personGuard is a save's guard of a change to where a stored secret is
// sent (G-URL) and of any secret it sets or clears (G-SECRET), decided
// against the stored part in the save's transaction, its refusal naming each
// such field. A Security save asks for its person-only action before it
// reads the part (save).
func (sr *settingsRoutes) personGuard(ctx context.Context) func(stored, next settings.Part, secrets *settings.SecretEdit) error {
	return func(stored, next settings.Part, secrets *settings.SecretEdit) error {
		paths := settings.Retargeted(stored, next)
		paths = append(paths, slices.Sorted(maps.Keys(secrets.Set))...)
		// A clear entry is the client's text: one naming no secret of the
		// part changes none and is not echoed here.
		known := settings.SecretPaths(next.PartName())
		for _, p := range secrets.Clear {
			if slices.Contains(known, p) {
				paths = append(paths, p)
			}
		}
		slices.Sort(paths)
		paths = slices.Compact(paths)
		if len(paths) == 0 {
			return nil
		}
		err := sr.person(ctx, wirespec.PersonSecretRetarget)
		e, ok := errors.AsType[*httpwire.Error](err)
		if !ok || e == nil {
			return err
		}
		refusal := *e
		for _, p := range paths {
			refusal.Fields = append(refusal.Fields, errcode.Field{Path: p, Code: refusal.Code})
		}
		return &refusal
	}
}

// securityRefusal is a Security save's refusal in the wire's terms; any
// other error comes back as given.
func securityRefusal(err error) error {
	if errors.Is(err, account.ErrEnableWithoutSecondFactor) {
		return secondFactorRefusal(wire.CodeAuthSecondFactorRequired, accesshttp.ReasonEnableWithoutSecondFactor,
			"Set up your own second factor before requiring one.")
	}
	if re, ok := errors.AsType[*account.RulesError](err); ok && re.Field == "RequireSecondFactor" {
		return secondFactorRefusal(wire.CodeAuthLastMethod, account.ReasonOwnerNeedsBreakGlass,
			"Set up an authenticator app or keep a recovery code first: a passkey does not work at the address you use when the proxy is down.")
	}
	if lm, ok := errors.AsType[*accounts.LastMethodError](err); ok {
		return &httpwire.Error{
			Code: wire.CodeLastMethod, Reason: lm.Field,
			Message: "Changing " + lm.Field + " would leave no working sign-in method.",
		}
	}
	if mv, ok := errors.AsType[*accounts.RPIDMoveError](err); ok {
		msg := fmt.Sprintf("%d passkeys registered for %s stop working at %s.", mv.Passkeys, mv.From, mv.To)
		if mv.To == "" {
			msg = fmt.Sprintf("%d passkeys registered for %s stop working: passkeys turn off (%s).", mv.Passkeys, mv.From, mv.Off)
		}
		return &httpwire.Error{Code: wire.CodeRPIDMoves, Reason: mv.Off, Message: msg}
	}
	return err
}

// fieldRequireSecondFactor is the Security part's switch as the wire names
// it.
const fieldRequireSecondFactor = "require_second_factor"

// secondFactorRefusal refuses a save with code and reason on the switch's
// field.
func secondFactorRefusal(code errcode.Code, reason, msg string) *httpwire.Error {
	return &httpwire.Error{Code: code, Reason: reason, Message: msg, Fields: []errcode.Field{{Path: fieldRequireSecondFactor, Code: code}}}
}

// partOf is the part body carries for name, with what it does to the
// part's stored secrets, refused unless body sets exactly that part's field.
func partOf(name settings.PartName, body *wire.SettingsSave) (settings.Part, settings.SecretEdit, *httpwire.Error) {
	set := map[settings.PartName]bool{
		settings.PartConnections: body.Connections != nil, settings.PartChecks: body.Checks != nil,
		settings.PartFilters: body.Filters != nil, settings.PartIndexer: body.Indexer != nil,
		settings.PartSecurity: body.Security != nil,
	}
	var fields []errcode.Field
	if !set[name] {
		fields = append(fields, errcode.Field{Path: string(name), Code: errcode.FieldRequired})
	}
	for _, other := range settings.Parts() {
		if other != name && set[other] {
			fields = append(fields, errcode.Field{Path: string(other), Code: errcode.FieldUnknown})
		}
	}
	if len(fields) > 0 {
		return nil, settings.SecretEdit{}, &httpwire.Error{Code: wire.CodeSettingsInvalid, Message: "the body carries a part other than the one the path names", Fields: fields}
	}
	switch name {
	case settings.PartConnections:
		c := body.Connections
		return connectionsOf(c), secretEdit(c.Clear, secretIn{c.Sonarr.APIKey, "sonarr.api_key"}, secretIn{c.Radarr.APIKey, "radarr.api_key"}), nil
	case settings.PartChecks:
		return &settings.Checks{QuickIntervalMinutes: int(body.Checks.QuickIntervalMinutes), TriggerOnly: body.Checks.TriggerOnly}, settings.SecretEdit{}, nil
	case settings.PartFilters:
		return filtersOf(body.Filters), settings.SecretEdit{}, nil
	case settings.PartIndexer:
		ix := body.Indexer
		return indexerOf(ix), secretEdit(ix.Clear, secretIn{ix.ProwlarrKey, "prowlarr_key"}, secretIn{ix.ABPasskey, "ab_passkey"}), nil
	case settings.PartSecurity:
		sec := body.Security
		return securityOf(sec), secretEdit(sec.Clear, secretIn{sec.OIDC.ClientSecret, "oidc.client_secret"}), nil
	default:
		return nil, settings.SecretEdit{}, &httpwire.Error{Code: wire.CodeInternal}
	}
}

// secretIn is one write-only secret field of a save body and its path in
// the part; a nil value is a field the body left out.
type secretIn struct {
	value *string
	path  string
}

// secretEdit is a save body's secret edit: cleared, and each field the body
// carries, masked at once, so the plain text lives only in the decoded body.
func secretEdit(cleared []string, fields ...secretIn) settings.SecretEdit {
	e := settings.SecretEdit{Clear: cleared}
	for _, f := range fields {
		if f.value != nil {
			if e.Set == nil {
				e.Set = map[string]masked.Secret{}
			}
			e.Set[f.path] = masked.NewSecret(*f.value)
		}
	}
	return e
}

func connectionsOf(c *wire.ConnectionsSave) *settings.Connections {
	arr := func(a *wire.ArrConnectionSave) settings.Arr {
		return settings.Arr{URL: a.URL, PublicURL: a.PublicURL, Enabled: a.Enabled}
	}
	return &settings.Connections{Sonarr: arr(&c.Sonarr), Radarr: arr(&c.Radarr)}
}

func filtersOf(f *wire.FiltersSettings) *settings.Filters {
	return &settings.Filters{
		ExcludeTags: f.ExcludeTags, ArrTagsInclude: f.ArrTagsInclude, ArrTagsExclude: f.ArrTagsExclude, Ignore: convertAll[int](f.Ignore),
		ExcludeRemux: f.ExcludeRemux, RequireDualAudio: f.RequireDualAudio, ExcludeSpecials: f.ExcludeSpecials,
		AnimeBytes: f.AnimeBytes,
	}
}

func indexerOf(ix *wire.IndexerSave) *settings.Indexer {
	out := &settings.Indexer{NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL}
	for _, c := range ix.ExpectedCallers {
		out.ExpectedCallers = append(out.ExpectedCallers, settings.ExpectedCaller{
			Arr: string(c.Arr), Route: c.Route, KeyID: wire.ToStore(c.KeyID), EnvKey: c.EnvKey,
		})
	}
	return out
}

func securityOf(s *wire.SecuritySave) *settings.Security {
	return &settings.Security{
		PublicURL: s.PublicURL, SessionIdleMinutes: int(s.SessionIdleMinutes), SessionAbsoluteMinutes: int(s.SessionAbsoluteMinutes),
		SecondFactorOff: !s.RequireSecondFactor,
		OIDC: settings.OIDC{
			Issuer: s.OIDC.Issuer, ClientID: s.OIDC.ClientID, Label: s.OIDC.Label, Enabled: s.OIDC.Enabled,
			MultiFactorClaim: s.OIDC.MultiFactorClaim, MultiFactorValues: s.OIDC.MultiFactorValues,
		},
	}
}

var logLevels = map[wire.LogLevel]slog.Level{
	wire.LogDebug: slog.LevelDebug, wire.LogInfo: slog.LevelInfo, wire.LogWarn: slog.LevelWarn, wire.LogError: slog.LevelError,
}

func (sr *settingsRoutes) setLogLevel(_ context.Context, c httpwire.Call[none, none, wire.LogLevelSet, none]) (none, error) {
	level := logLevels[c.Body.Level]
	slog.Info("log level set until restart", "from", sr.level.Level().String(), "to", level.String())
	sr.level.Set(level)
	return none{}, nil
}
