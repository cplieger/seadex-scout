package server

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func (rd *Reads) settings(ctx context.Context, c httpwire.Call[wire.SettingsParams, none, none, none]) (wire.Settings, error) {
	name, ok := settings.ParsePart(string(c.Params.Part))
	if !ok {
		return wire.Settings{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "no settings part has this name"}
	}
	var out wire.Settings
	err := rd.read(ctx, &out.Envelope, func(r *store.ReadTx) error {
		meta, err := rd.Settings.Meta(r, name)
		if err != nil {
			return err
		}
		p, err := rd.Settings.Part(r, name)
		if err != nil {
			return err
		}
		out.PartSettings = rd.projectPart(p, meta.Version, meta.SavedAt, rd.heldEntries(name))
		return nil
	})
	return out, err
}

// projectPart is p at version, saved at savedAt, with its stored secrets'
// entries, as the wire carries it: a read and a save answer it alike.
func (rd *Reads) projectPart(p settings.Part, version uint64, savedAt time.Time, secrets map[string]wire.SecretEntry) wire.PartSettings {
	out := wire.PartSettings{
		Part: string(p.PartName()), Version: wire.FromStore[wire.RowVersion](version), Tag: rowTag(rd.Store.Epoch(), version), SavedAt: timePtr(savedAt),
		Secrets: secrets,
	}
	switch v := p.(type) {
	case *settings.Connections:
		out.Connections = &wire.ConnectionsSettings{Sonarr: arrConnection(&v.Sonarr), Radarr: arrConnection(&v.Radarr)}
	case *settings.Checks:
		out.Checks = &wire.ChecksSettings{QuickIntervalMinutes: wire.SafeInt(v.QuickIntervalMinutes), TriggerOnly: v.TriggerOnly}
	case *settings.Filters:
		out.Filters = projectFilters(v)
	case *settings.Display:
		out.Display = &wire.DisplaySettings{
			Columns: nonNil(v.Columns), IncludeAltUpgrades: v.IncludeAltUpgrades, ShortcutsOff: v.ShortcutsOff,
		}
	case *settings.Indexer:
		out.Indexer = rd.projectIndexerPart(v)
	case *settings.Security:
		out.Security = &wire.SecuritySettings{
			PublicURL: v.PublicURL, SessionIdleMinutes: wire.SafeInt(v.SessionIdleMinutes), SessionAbsoluteMinutes: wire.SafeInt(v.SessionAbsoluteMinutes),
			RequireSecondFactor: !v.SecondFactorOff, OIDCError: rd.oidcError(), OIDCHeld: oidcHeld(v),
			OIDC: wire.OIDCSettings{
				Issuer: v.OIDC.Issuer, ClientID: v.OIDC.ClientID, Label: v.OIDC.Label, Enabled: v.OIDC.Enabled,
				MultiFactorClaim: v.OIDC.MultiFactorClaim, MultiFactorValues: nonNil(v.OIDC.MultiFactorValues),
			},
		}
	}
	return out
}

// heldEntries are part name's stored secrets as the app holds them now, by
// field path; nil for a part with none.
func (rd *Reads) heldEntries(name settings.PartName) map[string]wire.SecretEntry {
	paths := settings.SecretPaths(name)
	if len(paths) == 0 {
		return nil
	}
	held := rd.held().Secrets
	out := make(map[string]wire.SecretEntry, len(paths))
	for _, secret := range settings.StoredSecrets() {
		if part, path, _ := settings.SecretField(secret); part == name {
			out[path] = wire.SecretEntry{State: secretState(held[secret].State)}
		}
	}
	return out
}

// savedEntries are a save's stored secrets by field path, each with its
// state and what the save did to it; nil for a part with none.
func savedEntries(outcomes []settings.SecretOutcome) map[string]wire.SecretEntry {
	if len(outcomes) == 0 {
		return nil
	}
	out := make(map[string]wire.SecretEntry, len(outcomes))
	for _, o := range outcomes {
		out[o.Path] = wire.SecretEntry{State: secretState(o.Secret.State), Change: wire.SecretChange(o.Change)}
	}
	return out
}

// secretState is s as the wire names it; a secret the app holds no record
// of reads not set.
func secretState(s settings.SecretState) wire.SecretState {
	if s == "" {
		return wire.SecretNotSet
	}
	return wire.SecretState(s)
}

// oidcHeld is why access holds sec's single sign-on off: a second factor
// required with no multi-factor claim named (access
// account.ErrOIDCMultiFactorUnset), "" while sec's single sign-on is off or
// access admits it.
func oidcHeld(sec *settings.Security) wire.OIDCHeld {
	if sec.OIDC.Enabled && !sec.SecondFactorOff && sec.OIDC.MultiFactorClaim == "" {
		return wire.OIDCHeldMultiFactorUnset
	}
	return ""
}

func (rd *Reads) oidcError() string {
	if rd.OIDCError == nil {
		return ""
	}
	return rd.OIDCError()
}

// keyRead is name's verdict at its gate in g, false for a key no gate binds.
func keyRead(g *healthstate.GateReads, name settings.SecretName) (healthstate.KeyRead, bool) {
	if g == nil {
		return healthstate.KeyRead{}, false
	}
	k, ok := g.Keys[string(name)]
	return k, ok
}

func arrConnection(a *settings.Arr) wire.ArrConnection {
	return wire.ArrConnection{URL: a.URL, PublicURL: a.PublicURL, Enabled: a.Enabled}
}

func projectFilters(f *settings.Filters) *wire.FiltersSettings {
	out := &wire.FiltersSettings{
		ExcludeTags: map[string][]string{}, ArrTagsInclude: nonNil(f.ArrTagsInclude), ArrTagsExclude: nonNil(f.ArrTagsExclude),
		Ignore: convertAll[wire.SafeInt](f.Ignore), ExcludeRemux: f.ExcludeRemux, RequireDualAudio: f.RequireDualAudio,
		ExcludeSpecials: f.ExcludeSpecials, AnimeBytes: f.AnimeBytes,
	}
	for _, tag := range slices.Sorted(maps.Keys(f.ExcludeTags)) {
		out.ExcludeTags[tag] = nonNil(f.ExcludeTags[tag])
	}
	return out
}

func (rd *Reads) projectIndexerPart(ix *settings.Indexer) *wire.IndexerSettings {
	out := &wire.IndexerSettings{
		NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL, ExpectedCallers: []wire.ExpectedCaller{},
		FeedKey: rd.feedKey(),
	}
	for i := range ix.ExpectedCallers {
		c := &ix.ExpectedCallers[i]
		out.ExpectedCallers = append(out.ExpectedCallers, wire.ExpectedCaller{
			Arr: wire.Arr(c.Arr), Route: c.Route, KeyID: wire.FromStore[wire.FeedKeyRef](c.KeyID), EnvKey: c.EnvKey,
		})
	}
	return out
}

// feedKey is SEADEX_SCOUT_FEED_KEY's state: set from the channel this
// process read it from at start.
func (rd *Reads) feedKey() wire.EnvSecret {
	if rd.FeedKey == "" {
		return wire.EnvSecret{Env: string(settings.SecretFeedKey), State: wire.SecretNotSet}
	}
	return wire.EnvSecret{Env: string(settings.SecretFeedKey), State: wire.SecretSet, Source: rd.FeedKey}
}

// nonNil is xs cloned, empty rather than nil, so a list crosses as [].
func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return slices.Clone(xs)
}
