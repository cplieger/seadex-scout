package store_test

import (
	"context"
	"slices"
	"testing"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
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
