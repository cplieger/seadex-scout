package wirespec

import (
	"context"
	"fmt"
	"slices"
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
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// listBackups moves with the backups, their folder and what is wrong with them.
const listBackups = "backups"

// replacing is who may bring a backup back, delete one and have fewer of them stay: the owner
// who has just signed in in full, and no API key.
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
}

// Backups are the calls over the backups.
func Backups(b *BackupsBehind) (*backupapi.Calls, error) {
	counts := map[string]backupapi.Table{}
	for _, table := range []string{"copies", "overrides", "dismissals"} {
		counts[table] = backupapi.Table{File: store.FileName, Table: table}
	}
	return backupapi.New(backupapi.Config{
		Backups: b.Files.Backups, Open: b.Files.Set, Store: b.Files.Config(), Section: b.Section, SettingsFile: store.FileName, Place: b.Place,
		Who: b.Who, Before: b.Before, Restart: b.Restart, Zone: b.Zone, Counts: counts, Changes: listBackups,
		Read: configure, Make: configure, Settings: configure, Restore: replacing, Setup: accesswire.SetupAccess(),
	})
}

// backupCalls are the library's calls. Those after which the app starts again also refuse while
// only its memory has the key of the key file.
func backupCalls(c *backupapi.Calls) *httpwire.Adapter {
	a := c.Adapter()
	for i := range a.Endpoints {
		switch ep := &a.Endpoints[i]; ep.Name {
		case "backups.restore", "backups.setup.restore", "backups.back":
			ep.Codes = slices.Concat(ep.Codes, []errcode.Code{wire.CodeBackupKeyFileGone})
		}
	}
	return a
}

// backupsRow is the section of the backups. Whoever may look at the app sees how they are set, and
// fewer of them take who may bring one back.
func (b *SettingsBehind) backupsRow() (settingsapi.Row, error) {
	row := b.Backups.Row()
	section, is := row.(*settingsapi.Section[backupapi.Settings, settingsapi.NoSecrets])
	if !is {
		return nil, fmt.Errorf("wirespec: the section of the backups is a %T", row)
	}
	section.ReadRight = access.RightView
	section.Saved = func(ctx context.Context, tx *sqlitestore.Tx, st libsettings.Stored[backupapi.Settings]) error {
		return b.Saved(ctx, tx, settings.SectionBackups, st.Changed, &settings.Follows{})
	}
	return section, nil
}
