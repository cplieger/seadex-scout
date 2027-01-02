package wirespec_test

import (
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// wantEnums holds every StringEnum's codes as the wire's specification lists
// them, keyed by the enum's Go type name.
var wantEnums = map[string][]string{
	"Verdict": {
		"have_best", "have_alt", "have_older_revision", "have_unlisted", "unverified",
		"unattributed", "withheld", "no_file", "not_on_seadex",
	},
	"Action": {
		"better_release", "newer_revision", "mixed_group_manual", "unverifiable", "incomplete",
		"theoretical_best", "none_at_best", "none_filtered", "none_unobtainable", "none_not_judged",
	},
	"Scope":      {"season", "episodes", "series", "movie", "offered"},
	"CopyShape":  {"judged", "hidden", "kept"},
	"Arr":        {"sonarr", "radarr"},
	"Numbering":  {"same", "differs"},
	"MatchedBy":  {"mapping", "title"},
	"LastChange": {"added", "found", "resolved", "cleared", "verdict", "hidden", "kept"},
	"HiddenReason": {
		"specials_off", "not_placed_in_series", "other_copy_judged",
	},
	"PlaceCause": {
		"not_placed", "order_no_mapping_id", "order_no_sonarr_id", "order_not_in_order",
	},
	"ReleaseNote": {"broken", "incomplete", "url_error", "unknown_tracker", "unobtainable", "filtered"},
	"FeedWithheld": {
		"no_stated_run", "series_not_in_sonarr", "no_mapping", "filtered", "unobtainable",
	},
	"HealthState": {"ok", "degraded", "failing", "unknown", "not_configured"},
	"ComponentKind": {
		"scout", "arr", "arr_watch", "seadex", "anilist", "mapping", "indexer", "prowlarr",
		"store", "credentials", "access",
	},
	"PassKind":         {"reconcile", "tick", "reevaluate", "entry"},
	"StartKind":        {"tick", "reconcile", "reevaluate"},
	"CancelState":      {"dropped", "stopping"},
	"DismissalOutcome": {"dismissed", "restored", "changed", "nothing_to_dismiss", "not_found"},
	"RunOutcome":       {"ok", "degraded", "failed", "cancelled", "skipped", "interrupted"},
	"GrabSource":       {"feed", "arr"},
	"GrabState": {
		"grabbed", "downloading", "downloaded", "import_blocked",
		"download_failed", "not_in_queue", "imported", "failed", "ignored",
	},
	"OpenCheck":    {"same", "updated", "gone", "error"},
	"ActivityKind": {"pass", "grab"},
	"PassPhase": {
		"queued", "started", "probing", "walking_sonarr", "walking_radarr", "checking_mapping",
		"fetching_catalogue", "fetching_window", "fetching_entries", "reading_items", "building_feed",
		"advancing_feed", "matching", "publishing",
	},
	"TagState":    {"in_use", "not_in_seadex"},
	"NoticeKind":  {"store_restored"},
	"LogOrder":    {"seq", "-seq"}, // of the security log, the newest first
	"SecretState": {"not_set", "usable", "again"},
	"LogLevel":    {"debug", "info", "warn", "error"},
	"LogFormat":   {"json", "text"},
	"ConditionCode": slices.Concat([]string{
		"pass_failed", "deadline_passed", "full_check_stale", "walk_failed", "arr_unavailable", "library_walk_partial", "library_walk_empty", "no_feed_key", "prowlarr_key_missing", "secret_rejected",
		"seadex_unreachable", "seadex_catalogue_fetch_failing", "seadex_window_oversize", "anilist_lookups_failing", "mapping_stale",
	}, store.ConditionCodes().Names(), healthstate.AccessCodes().Names()),
	"Surface":       {"findings", "report", "feed"},
	"Column":        {"action", "arr", "group", "monitored", "scope", "since", "size", "title", "verdict"},
	"ProwlarrClass": {"credentials", "rate_limited", "malformed", "rejected", "unavailable"},
	"HarvestLatch":  {"malformed", "rejected", "no_progress"},
	"ArrFailureCode": {
		"arr_changed", "arr_unsupported", "arr_unauthorized", "arr_status", "arr_bad_answer",
		"arr_timeout", "arr_unreachable", "arr_episodes_failed", "arr_not_sent",
	},
	"UnreachableCause": {"dns", "refused", "reset", "tls", "redirect", "unknown"},
	"CallCause":        {"dns", "refused", "reset", "timeout", "tls", "too_large"},
	"ArrFailureReason": {
		"v5_unreachable", "unsupported_version", "unknown_generation", "wrong_app", "not_api",
		"no_version_header", "unknown", "upstream_held", "upstream_cooling", "upstream_credential_wait",
		"upstream_credential_disabled", "destination_refused", "key_missing",
	},
	"GateHealth":  {"ok", "degraded", "disabled"},
	"GateCode":    {"held", "slowed", "unreachable", "credential_wait", "credential_disabled", "paced"},
	"KeyVerdict":  {"accepted", "credential_wait", "credential_disabled"},
	"GateDisable": {"repeated"},
	"SinceMark":   {"mark"},
	"Effect":      {"deletes", "trusts", "shares", "starts"},
	// Those of the backups.
	"Why":       {"nightly", "by_hand", "by_key", "unknown"},
	"Refused":   {"backup_newer", "backup_older", "backup_damaged", "backup_other_app", "backup_no_access"},
	"Condition": {"backup_folder_gone", "backup_failed", "backup_late", "backup_old_stay"},
	"Trouble":   {"running", "store_lost", "not_kept", "folder_gone", "no_room", "damaged", "refused", "unknown", "failed"},
	"Replacer":  {"update", "restore", "back", "reset"},
	"Outcome": {
		"too_late", "cut_short", "unknown", "newer", "older", "damaged", "foreign", "today_unreadable", "no_room", "folder_gone",
		"withdrawn", "failed",
	},
	"ActivityFilter": {"pass", "grab"},
	"ReleaseStatus": {
		"not_grabbed", "grabbed", "downloading", "downloaded", "import_blocked",
		"download_failed", "not_in_queue", "imported", "failed", "ignored", "unknown",
	},
	"TrackerFilter": {"nyaa", "ab"},
	"LibraryFilter": {"in", "out", "unmonitored"},
	"SeaDexFilter":  {"best", "alt"},
	"NeedFilter":    {"any", "upgrade", "manual", "maybe", "withheld"},
	"SeenFilter":    {"new", "changed", "resolved", "verdict", "cleared", "added", "hidden", "kept"},
	"Flag":          {"1", "0"},
	"Only":          {"1"},
	"LibrarySort": {
		"title", "-title", "arr", "-arr", "verdict", "-verdict", "action", "-action", "size", "-size",
		"change", "-change", "special", "-special",
	},
	"ExportFormat":      {"md", "csv", "json"},
	"ConnectionOutcome": {"connected", "failed"},
	"ConnectionReason":  {"key", "base_path", "url", "wrong_app", "unsupported", "not_arr_api", "server"},
	"ArrAPI":            {"v3", "v5"},
	// Code is the error codes internal/wire declares, which are no enum.
	"Code": {
		"store_unavailable", "stale_version", "wire_mismatch",
		"if_match_required",
		"bad_body", "bad_query", "cursor_invalid", "not_found", "method_not_allowed",
		"internal_error", "host_not_allowed", "ui_unbuilt", "auth_required",
		"cooldown_active",
		"queue_full", "held_limit", "job_running", "secret_key_file_gone", "pass_not_found", "pass_publishing",
		"bad_release_key", "duplicate_item", "feed_key_name_taken", "feed_key_invalid",
		"overrides_invalid", "overrides_too_large", "override_not_found", "invalid_body", "accounts_unavailable",
		"finding_changed",
		"nothing_to_dismiss", "outcome_unknown", "arr_changed",
		"arr_unsupported", "arr_unauthorized", "arr_status", "arr_bad_answer", "arr_timeout",
		"arr_unreachable", "arr_not_sent", "auth_https_required",
	},
}

func TestEnumsHoldExactlyTheirCodes(t *testing.T) {
	members := wireConstants(t)

	registered := map[string]bool{"Code": true}
	for _, typ := range wirespec.Enums() {
		name := typ.Name()
		registered[name] = true
		if typ == reflect.TypeFor[health.Level]() || typ == reflect.TypeFor[health.FactKind]() {
			continue // the conditions kit's, with its own test
		}
		if typ.Kind() != reflect.String {
			t.Errorf("enum %s is not a string enum", name)
		}
		want, ok := wantEnums[name]
		if !ok {
			t.Errorf("enum %s is registered but the spec lists no codes for it", name)
			continue
		}
		want = slices.Sorted(slices.Values(want))
		values := slices.Sorted(slices.Values(reflect.Zero(typ).Interface().(interface{ Values() []string }).Values()))
		if !slices.Equal(values, want) {
			t.Errorf("enum %s's Values lists %v, want %v", name, values, want)
		}
		for _, c := range members[name] {
			if !slices.Contains(want, c) {
				t.Errorf("enum %s has the constant %q, which its Values lacks", name, c)
			}
		}
	}
	for _, code := range members["Code"] {
		if !slices.Contains(wantEnums["Code"], code) {
			t.Errorf("internal/wire declares the code %s, which the spec does not list", code)
		}
	}
	for _, code := range wantEnums["Code"] {
		if _, ok := wirespec.Catalog.Lookup(errcode.Code(code)); !ok {
			t.Errorf("code %s has no catalog entry", code)
		}
	}
	for name := range wantEnums {
		if !registered[name] {
			t.Errorf("enum %s is not registered", name)
		}
	}
	for name := range members {
		if !registered[name] {
			t.Errorf("internal/wire declares string type %s with constants, but it is not registered", name)
		}
	}
}

// wireConstants type-checks internal/wire from source and returns the string
// values of the constants of each named string type it declares.
func wireConstants(t *testing.T) map[string][]string {
	t.Helper()
	dir := filepath.Join("..", "wire")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
	pkg, err := conf.Check("wire", fset, files, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	scope := pkg.Scope()
	for _, n := range scope.Names() {
		c, ok := scope.Lookup(n).(*types.Const)
		if !ok {
			continue
		}
		named, ok := c.Type().(*types.Named)
		if !ok || c.Val().Kind() != constant.String {
			continue
		}
		tn := named.Obj().Name()
		out[tn] = append(out[tn], constant.StringVal(c.Val()))
	}
	return out
}
