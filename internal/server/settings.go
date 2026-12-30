package server

import (
	"context"
	"maps"
	"slices"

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
	if err := mayPart(ctx, name); err != nil {
		return wire.Settings{}, err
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
		out.PartSettings = projectPart(p, &meta, rd.secretEntries(r, name))
		return nil
	})
	return out, err
}

// projectPart is p as m stored it, with its stored secrets' entries, as the
// wire carries it: a read and a save answer it alike.
func projectPart(p settings.Part, m *settings.Meta, secrets map[string]wire.SecretEntry) wire.PartSettings {
	out := wire.PartSettings{
		Part: string(p.PartName()), Version: wire.FromStore[wire.RowVersion](m.Version), Tag: m.Stamp.Tag, SavedAt: timePtr(m.SavedAt),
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
		out.Indexer = projectIndexerPart(v)
	}
	return out
}

// secretEntries are part name's stored secrets by field path, read with the
// version they belong to; nil for a part with none.
func (rd *Reads) secretEntries(r *store.ReadTx, name settings.PartName) map[string]wire.SecretEntry {
	paths := settings.SecretPaths(name)
	if len(paths) == 0 {
		return nil
	}
	// Its error names the parts whose row does not read, each secret of which
	// is unreadable here.
	stored, _ := rd.Settings.Secrets(r)
	out := make(map[string]wire.SecretEntry, len(paths))
	for _, secret := range settings.SecretNames() {
		if part, path, _ := settings.SecretField(secret); part == name {
			out[path] = wire.SecretEntry{State: secretState(stored[secret].State)}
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

func projectIndexerPart(ix *settings.Indexer) *wire.IndexerSettings {
	return &wire.IndexerSettings{NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL}
}

// nonNil is xs cloned, empty rather than nil, so a list crosses as [].
func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return slices.Clone(xs)
}
