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

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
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
	"Scope":      {"season", "episodes"},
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
	"FeedWithheld": {
		"no_stated_run", "run_not_consecutive", "run_out_of_range", "torrent_not_entry_alone",
		"contested_title", "series_not_in_sonarr", "no_mapping", "filtered", "unobtainable",
	},
	"ReportKind": {
		"wrong_tvdb_placement", "wrong_tmdb_movie", "missing_tvdb", "missing_tmdb", "not_placed", "wrong_parts",
	},
	"HealthState": {"ok", "degraded", "failing", "unknown", "not_configured"},
	"ComponentKind": {
		"scout", "arr", "arr_watch", "seadex", "anilist", "mapping", "indexer", "prowlarr",
		"store", "credentials",
	},
	"PassKind":         {"reconcile", "tick", "reevaluate", "entry"},
	"StartKind":        {"tick", "reconcile", "reevaluate"},
	"CancelState":      {"dropped", "stopping"},
	"DismissalOutcome": {"dismissed", "restored", "changed", "nothing_to_dismiss", "not_found"},
	"RunOutcome":       {"ok", "degraded", "failed", "cancelled", "skipped", "interrupted"},
	"ChangeKind": {
		"copy", "entry", "dismissal", "grabs", "grab_batch", "runs", "health", "problems",
		"last_seen", "settings", "overrides", "feed_keys", "security_log", "feed", "upstream",
		"tags", "arr_tags", "store_health", "run_progress", "gate_state",
	},
	"GrabSource": {"ui", "feed", "arr"},
	"GrabStep":   {"downloading", "downloaded", "import_blocked", "download_failed"},
	"GrabState": {
		"sending", "unconfirmed", "grabbed", "downloading", "downloaded", "import_blocked",
		"download_failed", "not_in_queue", "never_queued", "untracked", "imported", "failed",
		"ignored", "replaced", "refused", "not_seen",
	},
	"OpenCheck":    {"same", "updated", "gone", "error"},
	"OfferVerdict": {"approved", "rejected", "temporarily_rejected"},
	"SearchNote":   {"anime_season_query", "single_episode_season", "absolute_special"},
	"ActivityKind": {"pass", "problem", "grab", "grab_backfill"},
	"PassPhase": {
		"queued", "started", "probing", "walking_sonarr", "walking_radarr", "checking_mapping",
		"fetching_catalogue", "fetching_window", "fetching_entries", "reading_items", "building_feed",
		"advancing_feed", "matching", "publishing",
	},
	"TagState":      {"in_use", "no_longer_used", "not_seen"},
	"NoticeKind":    {"store_restored"},
	"SecretState":   {"set", "not_set", "unreadable"},
	"SecretChange":  {"kept", "replaced", "cleared"},
	"LogLevel":      {"debug", "info", "warn", "error"},
	"SecretSource":  {"env", "file"},
	"ProwlarrClass": {"credentials", "rate_limited", "malformed", "rejected", "unavailable"},
	"CallFailure":   {"transient", "permanent", "auth", "rate_limit", "too_large"},
	"HarvestLatch":  {"malformed", "rejected", "no_progress"},
	"SecurityLogKind": {
		"public_url_changed", "oidc_provider_changed", "second_factor_changed",
		"session_limits_changed",
	},
	"OIDCHeld": {"oidc_multi_factor_unset"},
	"ArrFailureCode": {
		"arr_changed", "arr_unsupported", "arr_unauthorized", "arr_status", "arr_bad_answer",
		"arr_timeout", "arr_unreachable", "arr_episodes_failed", "arr_not_sent",
	},
	"UnreachableCause": {"dns", "refused", "reset", "tls", "unknown"},
	"ArrFailureReason": {
		"v5_unreachable", "unsupported_version", "unknown_generation", "wrong_app", "not_api",
		"no_version_header", "unknown", "upstream_held", "upstream_cooling", "upstream_credential_wait",
		"upstream_credential_disabled", "destination_refused",
	},
	"GateHealth":     {"ok", "degraded", "disabled"},
	"GateCode":       {"held", "slowed", "unreachable", "credential_wait", "credential_disabled", "paced"},
	"KeyVerdict":     {"accepted", "credential_wait", "credential_disabled"},
	"SinceMark":      {"mark"},
	"ActivityFilter": {"pass", "problem", "grab"},
	"ReleaseStatus": {
		"not_grabbed", "sending", "unconfirmed", "grabbed", "downloading", "downloaded", "import_blocked",
		"download_failed", "not_in_queue", "never_queued", "untracked", "imported", "failed", "ignored",
		"replaced", "refused", "not_seen", "unknown",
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
		"store_unavailable", "store_corrupt", "stale_version", "wire_mismatch",
		"if_match_required",
		"bad_body", "bad_query", "cursor_invalid", "body_too_large", "not_found", "method_not_allowed",
		"internal_error", "host_not_allowed", "ui_unbuilt", "precondition_failed", "auth_required",
		"auth_session_expired", "auth_key_invalid", "person_required", "auth_scope_required",
		"auth_unavailable", "auth_second_factor_required", "settings_invalid", "cooldown_active",
		"queue_full", "held_limit", "job_running", "last_method", "rp_id_moves", "pass_not_found", "pass_publishing", "offer_expired",
		"bad_offer", "bad_release", "bad_release_key", "duplicate_item", "feed_key_name_taken", "feed_key_invalid",
		"overrides_invalid", "overrides_too_large", "arr_rejected",
		"arr_refused", "arr_search_busy", "batch_running", "batch_too_large", "copy_changed",
		"finding_changed", "grab_in_progress", "no_grab_scope", "no_search_scope",
		"nothing_to_dismiss", "outcome_unknown", "release_unavailable", "arr_changed",
		"arr_unsupported", "arr_unauthorized", "arr_status", "arr_bad_answer", "arr_timeout",
		"arr_unreachable", "arr_not_sent", "auth_last_method", "auth_recent_auth_required", "auth_https_required", "auth_bad_request",
		"auth_invalid_credentials",
	},
}

func TestEnumsHoldExactlyTheirCodes(t *testing.T) {
	wirePkg := reflect.TypeFor[wire.Verdict]().PkgPath()
	members := wireConstants(t)

	registered := map[string]bool{"Code": true}
	for _, typ := range wirespec.Enums() {
		name := typ.Name()
		registered[name] = true
		if typ.PkgPath() != wirePkg {
			t.Errorf("enum %s is registered from %s, want %s", name, typ.PkgPath(), wirePkg)
		}
		if typ.Kind() != reflect.String {
			t.Errorf("enum %s is not a string enum", name)
		}
		want, ok := wantEnums[name]
		if !ok {
			t.Errorf("enum %s is registered but the spec lists no codes for it", name)
			continue
		}
		got := slices.Clone(members[name])
		want = slices.Clone(want)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("enum %s holds %v, want %v", name, got, want)
		}
		values := slices.Sorted(slices.Values(reflect.Zero(typ).Interface().(interface{ Values() []string }).Values()))
		if !slices.Equal(values, got) {
			t.Errorf("enum %s's Values lists %v, want its constants %v", name, values, got)
		}
	}
	codes := slices.Sorted(slices.Values(members["Code"]))
	if want := slices.Sorted(slices.Values(wantEnums["Code"])); !slices.Equal(codes, want) {
		t.Errorf("internal/wire declares the codes %v, want each of %v once", codes, want)
	}
	for _, code := range codes {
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

// TestPassPhaseIsTheRunsPhases: the wire's pass phases are the phases the
// run rows store, so the projection passes a stored phase through unchanged.
func TestPassPhaseIsTheRunsPhases(t *testing.T) {
	var stored []string
	for _, p := range passes.Phases() {
		stored = append(stored, string(p))
	}
	slices.Sort(stored)
	want := slices.Sorted(slices.Values(wantEnums["PassPhase"]))
	if !slices.Equal(stored, want) {
		t.Errorf("passes.Phases() = %v, want the wire's PassPhase codes %v", stored, want)
	}
}
