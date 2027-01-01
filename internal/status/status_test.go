package status_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/degradation"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/status"
)

var (
	at  = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	now = at.Add(time.Hour)
)

func TestCodesAreAValidList(t *testing.T) {
	if err := status.Codes().Validate(); err != nil {
		t.Error(err)
	}
}

// TestConditions: each thing that is wrong is there once, with its code, what it names and
// since when, the problems before the warnings, and each fits the list of codes.
func TestConditions(t *testing.T) {
	stored := func(kind healthstate.Kind, arr string, v healthstate.Verdict) healthstate.Condition {
		return healthstate.Condition{ID: healthstate.ComponentID(kind, arr), Arr: arr, Verdict: v, Since: at}
	}
	failing := func(reason string) healthstate.Verdict {
		return healthstate.Verdict{State: healthstate.Failing, Reason: reason}
	}
	lasting := func(reason string, c degradation.Condition) healthstate.Verdict {
		return healthstate.Verdict{State: healthstate.Failing, Reason: reason, Condition: c}
	}
	warning := health.Condition{Code: "backup_old_stay", Level: health.LevelWarning, Since: at}
	in := &status.Inputs{
		Store:  []health.Condition{warning, {Code: "backup_late", Level: health.LevelProblem, Since: at}},
		Access: []health.Condition{{Code: "accounts_unavailable", Level: health.LevelProblem, Since: at}},
		Components: []healthstate.Condition{
			stored(healthstate.KindScout, "", failing("full_check_stale")),
			stored(healthstate.KindArr, "sonarr", failing("walk_failed")),
			stored(healthstate.KindArr, "radarr", lasting("walk_empty", degradation.LibraryWalkEmpty)),
			stored(healthstate.KindMapping, "", lasting("mapping_stale", degradation.MappingStale)),
			stored(healthstate.KindSeaDex, "", healthstate.Verdict{State: healthstate.Degraded, Reason: "fetch_failed"}),
			stored(healthstate.KindAniList, "", healthstate.Verdict{State: healthstate.OK}),
			stored(healthstate.KindCredentials, "", failing("credential_disabled")),
			stored(healthstate.KindProwlarr, "nyaa", failing("credential_disabled")),
			stored(healthstate.KindStore, "", failing("backup_late")),
		},
		KeysOff: []healthstate.KeyOff{{Name: "prowlarr_key", At: at}, {Name: "sonarr_api_key"}},
	}
	type seen struct {
		code, id string
		since    time.Time
	}
	var got []seen
	all := status.Conditions(in, now)
	for _, c := range all {
		if err := status.Codes().Check(c); err != nil {
			t.Error(err)
		}
		got = append(got, seen{c.Code, c.ID, c.Since})
	}
	want := []seen{
		{"backup_late", "", at},
		{"accounts_unavailable", "", at},
		{"full_check_stale", "", at},
		{"walk_failed", "sonarr", at},
		{"library_walk_empty", "radarr", at},
		{"mapping_stale", "", at},
		{"secret_rejected", "prowlarr_key", at},
		{"secret_rejected", "sonarr_api_key", now},
		{"backup_old_stay", "", at},
	}
	if !slices.Equal(got, want) {
		t.Errorf("conditions =\n%v\nwant\n%v", got, want)
	}
	if none := status.Conditions(&status.Inputs{}, now); len(none) != 0 {
		t.Errorf("with nothing wrong = %v, want none", none)
	}
}
