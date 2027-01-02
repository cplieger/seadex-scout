package wirespec

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// SettingsBehind is what stands behind the calls of the settings.
type SettingsBehind struct {
	Sections *settings.Sections
	// People have the settings of the sign-in, which are a set of their own.
	People *signin.Service
	// File is the open file of the settings, or why it is not open.
	File func() (*sqlitestore.DB, error)
	// Who is the name of whoever makes a call, for the history.
	Who func(ctx context.Context) string
	// Saved saves in tx what follows from a save of section.
	Saved func(ctx context.Context, tx *sqlitestore.Tx, section string, changed []string, f *settings.Follows) error
	// KeyGone looks whether the key file is away, before the turn of a save that can bring a
	// secret: its folder can hang, and no other save waits for it. Saved goes by what it found.
	KeyGone func(ctx context.Context) bool
	// Losses counts the finished checks that go once each stays for kept.
	Losses func(ctx context.Context, q sqlitestore.Queryer, kept time.Duration) (settingsapi.Loss, error)
	// Landed puts in force what is stored.
	Landed func(ctx context.Context) error
	// Backups are the calls over the backups, whose settings are a section.
	Backups *backupapi.Calls
}

// lookFirst is KeyGone as the Look of a section with secrets.
func lookFirst[T any](b *SettingsBehind) func(context.Context, T) (any, error) {
	return func(ctx context.Context, _ T) (any, error) {
		if b.KeyGone != nil {
			b.KeyGone(ctx)
		}
		return nil, nil
	}
}

// addressCodes are the codes of an address that is refused.
func addressCodes() []errcode.Code { return slices.Sorted(maps.Keys(settings.AddressCodes())) }

// secretCodes are those of a section with an address and secrets.
func secretCodes() []errcode.Code { return append(addressCodes(), wire.CodeSecretKeyFileGone) }

// SettingsSet is who may do what with the sections, and what follows from it.
func SettingsSet(b *SettingsBehind) (settingsapi.Set, error) {
	s := b.Sections
	const mayConnect = access.RightConnections
	backups, err := b.backupsRow()
	if err != nil {
		return settingsapi.Set{}, err
	}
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
				Section: s.Indexer, Title: "Indexer", ReadRight: mayConnect, SaveRight: mayConnect, Codes: secretCodes(), Look: lookFirst[settings.Indexer](b),
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.Indexer]) error {
					f := st.Value.Follows(st.Changed)
					return b.Saved(ctx, tx, settings.SectionIndexer, st.Changed, &f)
				},
			},
			&settingsapi.Section[settings.Checks, settingsapi.NoSecrets]{
				Section: s.Checks, Title: "Checks", RemoveAction: keepShorter, Removes: shorterHistory,
				Effects: []settingsapi.SectionEffect{{Effect: settingsapi.Deletes, Fields: []string{"keep_days"}}},
				Losses: func(ctx context.Context, q sqlitestore.Queryer, now settings.Checks, _ string) (settingsapi.Loss, error) {
					return b.Losses(ctx, q, now.Kept()-settingsapi.SpareTime)
				},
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
			&settingsapi.Section[settingsapi.GeneralSettings, settingsapi.NoSecrets]{
				Section: s.General, Title: "General",
				Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settingsapi.GeneralSettings]) error {
					return b.Saved(ctx, tx, settings.SectionGeneral, st.Changed, &settings.Follows{})
				},
			},
			backups,
		},
	}, nil
}

// settingsCalls are the library's calls over the sections of the app and those of the sign-in.
func settingsCalls(b *SettingsBehind) (*httpwire.Adapter, error) {
	set, err := SettingsSet(b)
	if err != nil {
		return nil, err
	}
	a, err := b.People.Adapter(set)
	if err != nil {
		return nil, err
	}
	for i := range a.Endpoints {
		ep := &a.Endpoints[i]
		of, call, _ := strings.Cut(ep.Name, ".")
		switch section, isGet := strings.CutSuffix(call, ".get"); {
		case isGet:
			ep.Changes = []string{store.SectionTopic(section)}
		case call != "sections" && call != "changes":
		case of == set.Name:
			ep.Changes = []string{store.TopicSettings}
		default:
			for _, section := range signin.SectionNames() {
				ep.Changes = append(ep.Changes, store.SectionTopic(section))
			}
		}
	}
	return a, nil
}

// arr is the row of Sonarr's or Radarr's section.
func (b *SettingsBehind) arr(s *libsettings.Section[settings.ArrConnection], title string) settingsapi.Row {
	return &settingsapi.Section[settings.ArrConnection, settings.ArrSecrets]{
		Section: s, Title: title, ReadRight: access.RightConnections, SaveRight: access.RightConnections, Codes: secretCodes(), Look: lookFirst[settings.ArrConnection](b),
		Saved: func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[settings.ArrConnection]) error {
			f := st.Value.Follows(s.Name, st.Changed)
			return b.Saved(ctx, tx, s.Name, st.Changed, &f)
		},
	}
}

// keepShorter is what a save is that keeps finished checks for a shorter time: it deletes the
// older ones, so it takes a person who has just signed in.
const keepShorter = "keep_checks_shorter"

func shorterHistory(was, now settings.Checks) []string {
	if now.KeepDays < was.KeepDays {
		return []string{"keep_days"}
	}
	return nil
}
