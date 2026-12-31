package wirespec

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// SettingsBehind is what stands behind the calls of the settings.
type SettingsBehind struct {
	Sections *settings.Sections
	// File is the open file of the settings, or why it is not open.
	File func() (*sqlitestore.DB, error)
	// Who is the name of whoever makes a call, for the history.
	Who func(ctx context.Context) string
	// Saved saves in tx what follows from a save of section.
	Saved func(ctx context.Context, tx *sqlitestore.Tx, section string, changed []string, f *settings.Follows) error
	// Landed puts in force what is stored.
	Landed func(ctx context.Context) error
}

// addressCodes are the codes of an address that is refused.
func addressCodes() []errcode.Code { return slices.Sorted(maps.Keys(settings.AddressCodes())) }

// SettingsSet is who may do what with the sections, and what follows from it.
func SettingsSet(b *SettingsBehind) settingsapi.Set {
	s := b.Sections
	const mayConnect = access.RightConnections
	return settingsapi.Set{
		Name: "settings", Settings: s.All, File: b.File, Read: configure, Save: configure, Who: b.Who, Landed: b.Landed,
		May: func(ctx context.Context, right string) bool {
			p, ok := accesswire.Principal(ctx)
			return ok && p.May(right)
		},
		Needs: [][]string{{settings.SectionSonarr, settings.SectionRadarr}},
		Rows: []settingsapi.Row{
			b.arr(s.Sonarr, "Sonarr"),
			b.arr(s.Radarr, "Radarr"),
			&settingsapi.Section[settings.Indexer, settings.IndexerSecrets]{
				Section: s.Indexer, Title: "Indexer", ReadRight: mayConnect, SaveRight: mayConnect, Codes: addressCodes(),
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.Indexer]) error {
					f := st.Value.Follows(st.Changed)
					return b.Saved(ctx, tx, settings.SectionIndexer, st.Changed, &f)
				},
			},
			&settingsapi.Section[settings.Checks, settingsapi.NoSecrets]{
				Section: s.Checks, Title: "Checks", Rule: keepsHistory(s.Checks.Default()), Codes: []errcode.Code{wire.CodeKeepDaysPerson},
				Effects: []settingsapi.SectionEffect{{Effect: settingsapi.Deletes, Fields: []string{"keep_days"}}},
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.Checks]) error {
					f := st.Value.Follows(st.Changed)
					return b.Saved(ctx, tx, settings.SectionChecks, st.Changed, &f)
				},
			},
			&settingsapi.Section[settings.Filters, settingsapi.NoSecrets]{
				Section: s.Filters, Title: "Filters",
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.Filters]) error {
					f := st.Value.Follows(st.Changed)
					return b.Saved(ctx, tx, settings.SectionFilters, st.Changed, &f)
				},
			},
			&settingsapi.Section[settings.Display, settingsapi.NoSecrets]{
				Section: s.Display, Title: "Display",
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.Display]) error {
					return b.Saved(ctx, tx, settings.SectionDisplay, st.Changed, &settings.Follows{})
				},
			},
			&settingsapi.Section[settings.Log, settingsapi.NoSecrets]{
				Section: s.Log, Title: "Log",
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.Log]) error {
					return b.Saved(ctx, tx, settings.SectionLog, st.Changed, &settings.Follows{})
				},
			},
		},
	}
}

// settingsCalls are the library's calls over the sections.
func settingsCalls(b *SettingsBehind) (*httpwire.Adapter, error) {
	a, err := settingsapi.Adapter(SettingsSet(b))
	if err != nil {
		return nil, err
	}
	for i := range a.Endpoints {
		ep := &a.Endpoints[i]
		switch section, isGet := strings.CutSuffix(strings.TrimPrefix(ep.Name, "settings."), ".get"); {
		case isGet:
			ep.Changes = []string{store.SectionTopic(section)}
		case section == "sections", section == "changes":
			ep.Changes = []string{store.TopicSettings}
		}
	}
	return a, nil
}

// arr is the row of Sonarr's or Radarr's section.
func (b *SettingsBehind) arr(s *libsettings.Section[settings.ArrConnection], title string) settingsapi.Row {
	return &settingsapi.Section[settings.ArrConnection, settings.ArrSecrets]{
		Section: s, Title: title, ReadRight: access.RightConnections, SaveRight: access.RightConnections, Codes: addressCodes(),
		Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.ArrConnection]) error {
			f := st.Value.Follows(s.Name, st.Changed)
			return b.Saved(ctx, tx, s.Name, st.Changed, &f)
		},
	}
}

// keepsHistory refuses an API key that shortens how long finished checks stay, since that
// deletes the older ones. unsaved is what holds before the first save.
func keepsHistory(unsaved settings.Checks) func(context.Context, sqlitestore.Queryer, *settingsapi.Findings, *settings.Checks, settings.Checks) error {
	return func(ctx context.Context, _ sqlitestore.Queryer, f *settingsapi.Findings, was *settings.Checks, now settings.Checks) error {
		if was == nil {
			was = &unsaved
		}
		if now.KeepDays < was.KeepDays && httpwire.PrincipalOf(ctx).Kind() == httpwire.ShapeKey {
			f.Refuse("keep_days", wire.CodeKeepDaysPerson)
		}
		return nil
	}
}
