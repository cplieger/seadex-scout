package store_test

import (
	"context"
	"slices"
	"testing"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

func codesOf(all []health.Condition) (codes []string) {
	for _, c := range all {
		codes = append(codes, c.Code)
	}
	return codes
}

// TestConditionsStayWhileNobodyCanTell: a file near its limit is told as such, also at a
// moment at which its size cannot be read, and no longer once it has room.
func TestConditionsStayWhileNobodyCanTell(t *testing.T) {
	var db *sqlitestore.DB
	st := storetest.Open(t, storetest.File(&db))
	limit := func(bytes int64) {
		if err := db.Limit(t.Context(), bytes); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, ctx context.Context, codes ...string) {
		t.Helper()
		if got := codesOf(st.Conditions(ctx)); !slices.Equal(got, codes) {
			t.Errorf("%s: %v, want %v", when, got, codes)
		}
	}
	want("a new store", t.Context())
	limit(1)
	want("at its limit", t.Context(), sqlitestore.CondFull)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	want("while its size cannot be read", ended, sqlitestore.CondFull)
	limit(1 << 40)
	want("with room again", t.Context())
	for _, c := range st.Conditions(t.Context()) {
		if err := store.ConditionCodes().Check(c); err != nil {
			t.Error(err)
		}
	}
}

// TestConditionsNameASettingThatIsNotValid: what this version does not take is told with its
// section, also at a moment at which nobody can look, until somebody has saved another value.
func TestConditionsNameASettingThatIsNotValid(t *testing.T) {
	sections := settings.New(nil)
	st := storetest.Open(t, func(o *store.Options) { o.Settings = sections })
	storetest.Save(t, st, sections.Checks, settings.Checks{QuickIntervalMinutes: 15, KeepDays: 90})
	storetest.Write(t, st, func(tx *store.Tx) error {
		_, err := tx.Exec(`update settings_sections set body = replace(body, '"keep_days":90', '"keep_days":-1') where name = 'checks'`)
		return err
	})
	told := func(when string, ctx context.Context) {
		t.Helper()
		got := st.Conditions(ctx)
		if len(got) != 1 || got[0].Code != libsettings.CondInvalid || got[0].ID != settings.SectionChecks {
			t.Errorf("%s: %+v, want one %s of the checks", when, got, libsettings.CondInvalid)
		}
	}
	told("a wrong value", t.Context())
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	told("while nobody can look", ended)
	storetest.Save(t, st, sections.Checks, settings.Checks{QuickIntervalMinutes: 15, KeepDays: 30})
	if got := st.Conditions(t.Context()); len(got) != 0 {
		t.Errorf("after a save: %+v, want nothing", got)
	}
}

// TestConditionsNameSettingsNobodyConfirmed: data from before the settings waits for a yes.
func TestConditionsNameSettingsNobodyConfirmed(t *testing.T) {
	st := storetest.Open(t)
	files, err := store.NewFiles(t.TempDir(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sections := settings.New(nil)
	backups, err := wirespec.Backups(&wirespec.BackupsBehind{
		Files: files, Section: sections.Backups, Who: func(context.Context) string { return "" }, Restart: func() {},
	})
	if err != nil {
		t.Fatal(err)
	}
	set, err := wirespec.SettingsSet(&wirespec.SettingsBehind{Sections: sections, Backups: backups})
	if err != nil {
		t.Fatal(err)
	}
	storetest.Write(t, st, func(tx *store.Tx) error {
		ctx, sq := tx.Read().SQL()
		return set.Begin(ctx, sq, true)
	})
	if got := st.Conditions(t.Context()); !slices.Equal(codesOf(got), settingsapi.ConditionCodes().Names()) {
		t.Errorf("the conditions = %+v, want that the settings wait", got)
	}
}
