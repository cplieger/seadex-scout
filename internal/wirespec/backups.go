package wirespec

import (
	"context"
	"fmt"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// ListBackups moves with the backups, their folder and what is wrong with them.
const ListBackups = "backups"

// replacing is who may bring a backup back, delete one, and say where they lie and how many
// stay: the owner who has just signed in in full, and no API key.
var replacing = httpwire.Access{
	Class: httpwire.Session, Scope: access.RightSettings, PersonOnly: true,
	RecentAuth: httpwire.RecentFullSignIn, Schemes: []string{accesswire.SchemeSession},
}

// BackupsBehind is what stands behind the calls of the backups.
type BackupsBehind struct {
	Files   *store.Files
	Section *libsettings.Section[backupapi.Settings]
	// Place is the folder below which people choose one for the backups.
	Place string
	// Who is the name of whoever makes a call, and Before hears of each act of a person.
	Who    func(ctx context.Context) string
	Before func(ctx context.Context, a backupapi.Act) error
	// Restart begins to end the process, which then starts again.
	Restart func()
	// Zone is where the hour of the nightly backup is.
	Zone func() *time.Location
	// Held leaves out how many of each thing there are today: the file that has them is not open.
	Held bool
}

// Backups are the calls over the backups.
func Backups(b *BackupsBehind) (*backupapi.Calls, error) {
	counts := map[string]backupapi.Table{}
	if !b.Held {
		for _, table := range []string{"copies", "overrides", "dismissals"} {
			counts[table] = backupapi.Table{File: store.FileName, Table: table}
		}
	}
	return backupapi.New(backupapi.Config{
		Backups: b.Files.Backups, Open: b.Files.Set, Store: b.Files.Config(), Section: b.Section, SettingsFile: store.FileName, Place: b.Place,
		Who: b.Who, Before: b.Before, Restart: b.Restart, Zone: b.Zone, Counts: counts, Changes: ListBackups,
		Read: configure, Make: configure, Settings: replacing, Restore: replacing,
	})
}

// backupsRow is the section of the backups, which only who may bring one back changes.
func (b *SettingsBehind) backupsRow() (settingsapi.Row, error) {
	row := b.Backups.Row()
	section, is := row.(*settingsapi.Section[backupapi.Settings, settingsapi.NoSecrets])
	if !is {
		return nil, fmt.Errorf("wirespec: the section of the backups is a %T", row)
	}
	section.ReadRight, section.SaveAccess = replacing.Scope, replacing
	section.Saved = func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[backupapi.Settings]) error {
		return b.Saved(ctx, tx, settings.SectionBackups, st.Changed, &settings.Follows{})
	}
	return section, nil
}
