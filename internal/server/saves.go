package server

import (
	"context"
	"log/slog"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// SettingsWriter commits the settings saves.
type SettingsWriter interface {
	// SaveSettings commits s as settings.Tables.ApplySave does, and what the
	// save does to the rest of the app with it.
	SaveSettings(ctx context.Context, s *settings.Save) (settings.Saved, error)
}

// settingsRoutes are the settings saves and the log level.
type settingsRoutes struct {
	rd    *Reads
	saves SettingsWriter
	level *slog.LevelVar
}

func (sr *settingsRoutes) save(ctx context.Context, c httpwire.Call[wire.SettingsParams, none, wire.SettingsSave, none]) (wire.SettingsSaved, error) {
	name, ok := settings.ParsePart(string(c.Params.Part))
	switch {
	case !ok:
		return wire.SettingsSaved{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "no settings part has this name"}
	case name == settings.PartDisplay:
		return wire.SettingsSaved{}, &httpwire.Error{Code: wire.CodeNotFound, Message: "the Display part saves through PUT /api/me/display"}
	}
	if err := mayPart(ctx, name); err != nil {
		return wire.SettingsSaved{}, err
	}
	p, edit, e := partOf(name, &c.Body)
	if e != nil {
		return wire.SettingsSaved{}, e
	}
	return sr.commit(ctx, &settings.Save{Part: p, Secrets: edit}, c.IfMatch)
}

func (sr *settingsRoutes) saveDisplay(ctx context.Context, c httpwire.Call[none, none, wire.DisplaySettings, none]) (wire.SettingsSaved, error) {
	d := &settings.Display{Columns: c.Body.Columns, IncludeAltUpgrades: c.Body.IncludeAltUpgrades, ShortcutsOff: c.Body.ShortcutsOff}
	return sr.commit(ctx, &settings.Save{Part: d}, c.IfMatch)
}

// commit makes s over the state tag names, and answers the saved part as a
// read would, each stored secret with what the save did to it.
func (sr *settingsRoutes) commit(ctx context.Context, s *settings.Save, tag string) (wire.SettingsSaved, error) {
	s.Against = store.Against{Tag: tag, Attempt: httpwire.Attempt(ctx)}
	saved, err := sr.saves.SaveSettings(ctx, s)
	if err != nil {
		return wire.SettingsSaved{}, err
	}
	out := wire.SettingsSaved{PartSettings: projectPart(saved.Part, &saved.Meta, savedEntries(saved.Secrets))}
	if saved.Rejudges {
		changed, seq := wire.Count(saved.Rejudged.Changed), wire.FromStore[wire.StoreSeq](saved.Rejudged.Seq)
		out.Changed, out.Seq = &changed, &seq
	}
	return out, nil
}

// partOf is the part body carries for name, with what it does to the
// part's stored secrets, refused unless body sets exactly that part's field.
func partOf(name settings.PartName, body *wire.SettingsSave) (settings.Part, settings.SecretEdit, *httpwire.Error) {
	set := map[settings.PartName]bool{
		settings.PartConnections: body.Connections != nil, settings.PartChecks: body.Checks != nil,
		settings.PartFilters: body.Filters != nil, settings.PartIndexer: body.Indexer != nil,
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
		return nil, settings.SecretEdit{}, &httpwire.Error{Code: wire.CodeInvalidBody, Message: "the body carries a part other than the one the path names", Fields: fields}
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
	default:
		return nil, settings.SecretEdit{}, &httpwire.Error{Code: wire.CodeInternal}
	}
}

// secretIn is one write-only secret field of a save body and its path in
// the part; a nil value is a field the body left out.
type secretIn struct {
	value *httpwire.Secret
	path  string
}

// secretEdit is a save body's secret edit: cleared, and each field the body
// carries.
func secretEdit(cleared []string, fields ...secretIn) settings.SecretEdit {
	e := settings.SecretEdit{Clear: cleared}
	for _, f := range fields {
		if f.value != nil {
			if e.Set == nil {
				e.Set = map[string]masked.Secret{}
			}
			e.Set[f.path] = f.value.Secret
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
	return &settings.Indexer{NyaaTorznabURL: ix.NyaaTorznabURL, ABTorznabURL: ix.ABTorznabURL}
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
