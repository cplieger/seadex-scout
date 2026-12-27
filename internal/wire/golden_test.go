package wire_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/animapreport"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

const regenerate = "UPDATE_GOLDEN=1 go test ./internal/wire/ -run TestGolden"

var epoch = [16]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0xfe, 0xdc, 0xba, 0x98, 0x76, 0x54, 0x32, 0x10}

var (
	at1 = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	at2 = time.Date(2026, 11, 9, 14, 30, 0, 0, time.UTC)
	pct = wire.SafeInt(42)
	gib = wire.ByteSize(1 << 30)
	eps = wire.Count(28)

	rejudgeSeq = wire.StoreSeq(90312)

	downloading = wire.GrabRecord{
		ID: 7, Seq: 90300, Arr: wire.ArrSonarr, ALID: 154587, Item: 501, Source: wire.GrabSource("feed"),
		State: wire.GrabState("downloading"), InProgress: true, Step: wire.GrabStep("downloading"),
		Title: "[Best] Frieren S01", Indexer: "seadex-scout (Nyaa)", CreatedAt: at1, StateAt: at2, GrabbedAt: &at1,
		Progress: &pct, EpisodeCount: 28, StepMessage: []string{"Downloading"},
	}
	imported = wire.GrabRecord{
		ID: 3, Seq: 88000, Arr: wire.ArrSonarr, ALID: 154587, Item: 501, Source: wire.GrabSource("arr"),
		State: wire.GrabState("imported"), Title: "[Old] Frieren S01", CreatedAt: at1, StateAt: at1,
		GrabbedAt: &at1, EndedAt: &at1, EpisodeCount: 28, ImportedCount: 28, Baseline: true,
	}
	judgedCopy = wire.Copy{
		ID: "154587:sonarr", Arr: wire.ArrSonarr, ALID: 154587, Item: 501, Year: 2023, Title: "Frieren",
		Shape: wire.ShapeJudged, LastChange: wire.LastChangeFound, StateSince: at1, StateSeq: 90100, Version: 3,
		Verdict: wire.VerdictHaveAlt, Action: wire.ActionBetterRelease, MatchedBy: wire.MatchedByMapping,
		Numbering: wire.NumberingSame, ReleaseKey: "rk-1", Monitored: true, AltTitles: []string{"Sousou no Frieren"},
		Scope: wire.CopyScope{Kind: wire.ScopeSeason, Season: 1},
		Holds: wire.Holds{Bytes: &gib, Episodes: &eps, Groups: []string{"SubsPlease"}},
		SeaDex: []wire.SeaDexRelease{
			{Group: "Best", Tracker: "Nyaa", URL: "https://nyaa.si/view/1", Bytes: 64 << 30, Best: true},
			{Group: "SubsPlease", Tracker: "Nyaa", URL: "https://nyaa.si/view/2", Bytes: 1 << 30, CurrentBytes: 1 << 30},
		},
		Releases: []wire.CopyRelease{{ReleaseKey: "rk-1", Title: "[Best] Frieren S01", Category: 5070}},
		Grab:     &downloading,
	}
	sonarrEpisode = wire.ProblemEpisode{
		Started: at1, Component: "arr:sonarr", Arr: wire.ArrSonarr, Reason: "walk_failed", Worst: wire.HealthFailing, ID: 12,
		Failure: &wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRefused},
	}
	sonarrWalk = wire.Component{
		Since: &at1, ID: "arr:sonarr", Kind: wire.ComponentArr, Arr: wire.ArrSonarr, State: wire.HealthFailing,
		Reason: "walk_failed", Episode: &sonarrEpisode, Failure: &wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRefused},
	}
	hiddenCopy = wire.Copy{
		ID: "2:radarr", Arr: wire.ArrRadarr, ALID: 2, Item: 77, Title: "A special", Shape: wire.ShapeHidden,
		LastChange: wire.LastChangeHidden, StateSince: at1, StateSeq: 90000, Version: 1,
		HiddenReason: wire.HiddenSpecialsOff, AltTitles: []string{}, SeaDex: []wire.SeaDexRelease{},
		Releases: []wire.CopyRelease{}, Holds: wire.Holds{Groups: []string{}},
	}
)

// errorGoldens are refusals as the catalog writes them: each pins a code's
// remediation and detail type in v3's catalog.
var errorGoldens = map[string]*httpwire.Error{
	"error_envelope_full": {
		Code: wire.CodeArrStatus, Message: "Sonarr answered 503: a temporary error.", Reason: "transient",
		Fields:     []errcode.Field{{Path: "connections.sonarr.url", Code: errcode.FieldMalformed}},
		RetryAfter: 5 * time.Second,
		Detail:     wire.ArrFailure{Code: wire.ArrStatus, Status: 503, Transient: true, Detail: "Service Unavailable"},
	},
	"error_reason": {Code: wire.CodeLastMethod, Message: "the save would leave no way to sign in", Reason: "oidc"},
	"error_failure": {
		Code: wire.CodeArrUnauthorized, Message: "Sonarr refused access (403): forbidden by proxy",
		Detail: wire.ArrFailure{Code: wire.ArrUnauthorized, Status: 403, Detail: "forbidden by proxy"},
	},
	"error_failure_reason": {
		Code: wire.CodeArrRefused, Message: "Sonarr answered 400: bad title", Reason: "arr_status",
		Detail: wire.ArrFailure{Code: wire.ArrStatus, Status: 400, Detail: "bad title"},
	},
	"error_outcome_unknown": {Code: wire.CodeOutcomeUnknown, Message: "the write may have been stored; seadex-scout is restarting"},
}

// goldens are wire answers, each endpoint's among them. The client's tests
// decode some endpoint answers among them with the generated decoders.
var goldens = map[string]any{
	"envelope":                        wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
	"arr_failure_changed":             wire.ArrFailure{Code: wire.ArrChanged},
	"arr_failure_unsupported":         wire.ArrFailure{Code: wire.ArrUnsupported, Reason: wire.ReasonWrongApp, App: "Radarr", Version: "5.14.0.9383"},
	"arr_failure_unsupported_v5":      wire.ArrFailure{Code: wire.ArrUnsupported, Reason: wire.ReasonV5Unreachable, App: "Sonarr", Version: "5.0.1.2780", Current: "v5"},
	"arr_failure_unauthorized":        wire.ArrFailure{Code: wire.ArrUnauthorized, Status: 401},
	"arr_failure_status":              wire.ArrFailure{Code: wire.ArrStatus, Status: 503, Transient: true, Detail: "Service Unavailable"},
	"arr_failure_status_may_have_run": wire.ArrFailure{Code: wire.ArrStatus, Status: 500, Transient: true, MayHaveRun: true, Detail: "database is locked"},
	"arr_failure_bad_answer":          wire.ArrFailure{Code: wire.ArrBadAnswer},
	"arr_failure_timeout":             wire.ArrFailure{Code: wire.ArrTimeout, DeadlineMS: 10000},
	"arr_failure_timeout_plain":       wire.ArrFailure{Code: wire.ArrTimeout},
	"arr_failure_unreachable":         wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRefused},
	"arr_failure_episodes_failed":     wire.ArrFailure{Code: wire.ArrEpisodesFailed, Failed: 5, Kept: 40},
	"bootstrap": wire.Bootstrap{
		Envelope:     wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		DeadlineAt:   &at2,
		PublicOrigin: "https://scout.example",
		LastSeen:     wire.LastSeen{Seq: 90200, At: &at1},
		Display:      wire.DisplaySettings{Columns: []string{"verdict"}, IncludeAltUpgrades: true},
	},
	"library": wire.Library{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		List: httpwire.List[wire.LibraryCopy]{
			Items: []wire.LibraryCopy{
				{Copy: judgedCopy, New: true, Dismissal: &wire.CopyDismissal{At: at1, ReleaseKey: "rk-1", Action: wire.ActionBetterRelease, HeldGroups: []string{"SubsPlease"}}},
				{Copy: hiddenCopy},
			},
			NextCursor: "c2", PrevCursor: "c0", Offset: 50, Total: 120,
		},
	},
	"library_counts": wire.LibraryCounts{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Total:    659, Matched: 41,
		Facets: wire.LibraryFacets{
			Need:      map[wire.NeedFilter]wire.Count{"upgrade": 41, "manual": 3, "maybe": 2, "withheld": 1},
			Verdict:   map[wire.Verdict]wire.Count{"have_alt": 41, "have_best": 600},
			Action:    map[wire.Action]wire.Count{"better_release": 41},
			Arr:       map[wire.Arr]wire.Count{"sonarr": 30, "radarr": 11},
			Seen:      map[wire.SeenFilter]wire.Count{"new": 4, "changed": 6},
			Special:   map[wire.Flag]wire.Count{"1": 2, "0": 39},
			Ignored:   map[wire.Only]wire.Count{"1": 0},
			Dismissed: map[wire.Only]wire.Count{"1": 1},
			Hidden:    map[wire.Only]wire.Count{"1": 14},
		},
	},
	"entry": wire.Entry{
		Envelope:    wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		ALID:        154587,
		SeaDex:      &wire.SeaDexRecord{Notes: "Best: the BD remux.", TheoreticalBest: "BD remux", URL: "https://seadex.moe/154587/"},
		Mapping:     &wire.Mapping{TvdbID: 424536, SeasonTvdb: 1, AniDBID: 17617},
		Override:    &wire.Override{SavedAt: at1, Version: 2, Mapping: wire.Mapping{TvdbID: 424536, SeasonTvdb: 2}},
		OverrideTag: "9f86d081884c7d65.2",
		Copies:      []wire.Copy{judgedCopy},
		Dismissals:  []wire.Dismissal{},
		Items: []wire.ArrItem{{
			Arr: wire.ArrSonarr, ID: 501, Title: "Frieren", URL: "https://sonarr.example/series/frieren",
			AltTitles: []string{"Sousou no Frieren"}, Groups: []string{"SubsPlease"}, TvdbID: 424536, Year: 2023, HasFile: true,
		}},
		Grabs:   []wire.CopyGrabs{{Arr: wire.ArrSonarr, Records: []wire.GrabRecord{downloading, imported}}},
		Reports: []wire.CopyReport{reportOf(&judgedCopy)},
	},
	"feed": wire.Feed{
		Envelope:   wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Scopes:     []wire.FeedScope{{Scope: "nyaa", Configured: true, Served: 186}, {Scope: "ab"}},
		Generation: 412,
	},
	"releases": wire.Releases{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		List: httpwire.List[wire.ReleaseItem]{Items: []wire.ReleaseItem{
			{
				FirstSeen: at2, Key: "nyaa:1902345", Title: "[SubsPlease] Frieren S01 (1080p)", Tracker: "nyaa", Seadex: "best",
				Bytes: 1 << 30, ALID: 154587,
				Copies: []wire.ReleaseCopy{{Grab: &downloading, ID: "154587:sonarr", Arr: wire.ArrSonarr, Title: "Frieren", Monitored: true}},
			},
			{
				FirstSeen: at1, Key: "ab:88231", Title: "[Arid] Look Back (BD 1080p)", Tracker: "ab", Seadex: "alt", ALID: 2,
				Copies: []wire.ReleaseCopy{{Arr: wire.ArrRadarr}},
			},
		}, NextCursor: "c2VhbGVkLW5leHQ", PrevCursor: "c2VhbGVkLXByZXY", Offset: 50, Total: 186},
	},
	"activity": wire.Activity{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Totals:   &wire.ActivityTotals{Grabs: 1, ProblemsOpen: 1, CopiesRemoved: 2},
		List: httpwire.List[wire.ActivityRow]{Items: []wire.ActivityRow{
			{Kind: wire.ActivityGrab, Seq: 90300, Grab: &downloading},
			{Kind: wire.ActivityProblem, Seq: 90200, Problem: &sonarrEpisode},
			{Kind: wire.ActivityPass, Seq: 90100, Run: &wire.RunRow{
				Queued: at1, Started: &at1, Finished: &at2, Kind: wire.PassReconcile, Trigger: "timer", Outcome: wire.RunDegraded,
				Phase: wire.PhasePublishing, Step: 8, Steps: 8,
				PhaseDurations: []wire.PhaseDuration{
					{Phase: wire.PhaseStarted, DurationMS: 400},
					{Phase: wire.PhaseWalkingSonarr, DurationMS: 31000},
					{Phase: wire.PhaseCheckingMapping, DurationMS: 900},
					{Phase: wire.PhaseFetchingCatalogue, DurationMS: 12500},
					{Phase: wire.PhaseBuildingFeed, DurationMS: 2100},
					{Phase: wire.PhaseMatching, DurationMS: 3300},
					{Phase: wire.PhasePublishing, DurationMS: 1800},
				},
				Reasons: []string{"walk-failed"}, ID: 88, Judged: 700, Changed: 3, Removed: 2, Findings: 1, NewItems: 4,
				Skipped: []wire.SkippedArr{{Arr: wire.ArrSonarr, Reason: "walk-failed", Failure: &wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRefused}}},
			}},
		}, NextCursor: "c2VhbGVkLW5leHQ", Total: 120},
	},
	"health": wire.Health{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Components: []wire.Component{
			sonarrWalk,
			{Since: &at1, ID: "indexer", Kind: wire.ComponentIndexer, State: wire.HealthOK},
			{
				Since: &at1, ID: "anilist", Kind: wire.ComponentAniList, State: wire.HealthDegraded, Reason: "held",
				Gate: &wire.GateState{
					Until: &at2, Health: wire.GateDegraded, Code: wire.GateSlowed,
					Pool: &wire.GatePool{Reset: &at2, Remaining: 0, Limit: 90, Reported: true},
				},
			},
			{ID: "seadex", Kind: wire.ComponentSeaDex, State: wire.HealthOK, Gate: &wire.GateState{Health: wire.GateOK}},
			{ID: "store", Kind: wire.ComponentStore, State: wire.HealthFailing, Reason: "store_corrupt", Corrupt: []string{"view.copies"}},
		},
		Notices: []wire.Notice{
			{Kind: wire.NoticeStoreRestored, At: &at2, BackupAt: &at1, Keys: []wire.RestoredKey{{CreatedAt: at1, Kind: "feed", Name: "Sonarr"}}},
		},
		Work: wire.Work{
			Running: &wire.RunningPass{Started: at2, Kind: wire.PassReconcile, Phase: wire.PhaseWalkingRadarr, ID: 41, Step: 3, Steps: 8},
			Queued:  []wire.QueuedPass{{Kind: wire.PassTick, ID: 42}},
		},
	},
	"tags": wire.Tags{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Tags: []wire.Tag{
			{FirstSeen: &at1, Tag: "dual audio", Label: "Dual Audio", State: wire.TagInUse, Count: 2104},
			{FirstSeen: &at1, GoneSince: &at2, Tag: "hdr", Label: "HDR", State: wire.TagNoLongerUsed},
			{Tag: "dub", Label: "dub", State: wire.TagNotSeen},
		},
	},
	"arr_tags": wire.ArrTags{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Tags: []wire.ArrTag{
			{Label: "4k", Arrs: []wire.Arr{wire.ArrRadarr}},
			{Label: "anime", Arrs: []wire.Arr{wire.ArrSonarr, wire.ArrRadarr}},
		},
	},
	"feed_keys": wire.FeedKeys{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Keys: []wire.FeedKey{
			{CreatedAt: at1, LastUsed: &at2, Name: "Sonarr", Prefix: "sx_ab", Suffix: "yz", ID: 1},
			{CreatedAt: at1, RevokedAt: &at2, Name: "Old", Prefix: "sx_ef", Suffix: "uv", ID: 2},
		},
	},
	"feed_key_created": wire.FeedKeyCreated{
		Key:     "ssf_test-key",
		FeedKey: wire.FeedKey{CreatedAt: at1, Name: "Sonarr", Prefix: "ssf_test", Suffix: "-key", ID: 3},
	},
	"health_arr": wire.HealthDetail{
		Envelope:  wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Component: sonarrWalk,
		Episodes:  []wire.ProblemEpisode{sonarrEpisode},
		Walk: &wire.ArrWalkDetail{
			Unread:     []wire.UnreadSeries{{ArrID: 501, Failure: &wire.ArrFailure{Code: wire.ArrTimeout, DeadlineMS: 30000}}},
			UnreadMore: 2,
		},
	},
	"health_indexer": wire.HealthDetail{
		Envelope:  wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Component: wire.Component{Since: &at1, ID: "indexer", Kind: wire.ComponentIndexer, State: wire.HealthOK},
		Episodes:  []wire.ProblemEpisode{},
		Indexer: &wire.IndexerDetail{
			Callers: []wire.IndexerCaller{
				{FirstRead: &at1, LastRead: &at2, Arr: wire.ArrSonarr, Route: "prowlarr", State: "ok", Key: 3},
				{Arr: wire.ArrRadarr, Route: "direct", State: "waiting"},
			},
			Pairs: []wire.IndexerPair{{LastRead: at2, Class: "tv", State: wire.HealthOK, Key: 3}},
		},
	},
	"health_seadex": wire.HealthDetail{
		Envelope:  wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Component: wire.Component{Since: &at1, ID: "seadex", Kind: wire.ComponentSeaDex, State: wire.HealthOK},
		Episodes:  []wire.ProblemEpisode{},
		SeaDex:    &wire.SeaDexDetail{TagsDropped: 4},
		Calls: &wire.UpstreamCalls{
			LatencyBoundsMS: []wire.Millis{100, 300, 1000, 3000, 10000, 30000},
			Buckets: []wire.CallBucket{
				{Hour: at1.Truncate(time.Hour), Failures: []wire.CallFailures{}, Latency: []wire.Count{3, 1, 0, 0, 0, 0, 0}, Calls: 4, Attempts: 4},
				{
					Hour: at2.Truncate(time.Hour), Failures: []wire.CallFailures{{Class: wire.CallTransient, Count: 1}},
					Latency: []wire.Count{1, 0, 2, 0, 0, 0, 1}, Calls: 2, Attempts: 4, Retries: 2, Waits: 1,
				},
			},
		},
	},
	"health_credentials": wire.HealthDetail{
		Envelope:  wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Component: wire.Component{ID: "credentials", Kind: wire.ComponentCredentials, State: wire.HealthFailing, Reason: "credential_disabled"},
		Episodes:  []wire.ProblemEpisode{},
		Credentials: &wire.CredentialsDetail{
			FeedRejected24h: 3, OutsideSignIn: "owner", AllowedHostsRefused: []wire.Count{2, 4},
			Secrets: []wire.CredentialSecret{
				{Verdict: wire.KeyCredentialWait, Until: &at2, Upstream: "arr:sonarr", Part: "connections", Path: "sonarr.api_key", State: wire.SecretSet},
				{Part: "connections", Path: "radarr.api_key", State: wire.SecretUnreadable},
				{
					Verdict: wire.KeyCredentialDisabled, Upstream: "prowlarr:nyaa",
					Part: "indexer", Path: "prowlarr_key", State: wire.SecretSet, DisabledAt: &at2,
				},
				{Part: "indexer", Path: "ab_passkey", State: wire.SecretNotSet},
			},
		},
	},
	"health_prowlarr": wire.HealthDetail{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Component: wire.Component{
			Since: &at2, ID: "prowlarr:nyaa", Kind: wire.ComponentProwlarr, State: wire.HealthDegraded, Reason: "harvest_latched",
			Gate: &wire.GateState{Until: &at2, Health: wire.GateDegraded, Code: wire.GateCredentialWait},
		},
		Episodes: []wire.ProblemEpisode{},
		Prowlarr: &wire.ProwlarrDetail{
			LastAt: &at2, Failures: []wire.ProwlarrFailures{{Class: wire.ProwlarrMalformed, Count: 3}, {Class: wire.ProwlarrUnavailable, Count: 1}},
			LastClass: wire.ProwlarrMalformed, LastError: "decode torznab: unexpected EOF", HarvestLatch: wire.HarvestMalformed,
			LatencyMS: 840, Successes: 12,
		},
	},
	"settings_connections": wire.Settings{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Part:     "connections", Version: 2, Tag: "9f86d081884c7d65.2", SavedAt: &at1,
		Secrets: map[string]wire.SecretEntry{"sonarr.api_key": {State: wire.SecretSet}, "radarr.api_key": {State: wire.SecretNotSet}},
		Connections: &wire.ConnectionsSettings{
			Sonarr: wire.ArrConnection{URL: "http://sonarr.example:8989", Enabled: true},
			Radarr: wire.ArrConnection{},
		},
	},
	"settings_security": wire.Settings{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Part:     "security", Version: 3, Tag: "9f86d081884c7d65.3", SavedAt: &at1,
		Secrets: map[string]wire.SecretEntry{"oidc.client_secret": {State: wire.SecretSet}},
		Security: &wire.SecuritySettings{
			PublicURL: "https://seadex.example.com", SessionIdleMinutes: 10080, SessionAbsoluteMinutes: 43200,
			RequireSecondFactor: true,
			OIDCError:           "oidc: invalid configuration: the largest flow cookie's name and value pass 4096 bytes",
			OIDC: wire.OIDCSettings{
				Issuer: "https://id.example.com", ClientID: "seadex-scout", Label: "Authelia", Enabled: true,
				MultiFactorClaim: "amr", MultiFactorValues: []string{"mfa"},
			},
		},
	},
	"entry_checked": wire.EntryChecked{Copies: []wire.CopyChecked{
		{
			Answer: wire.CheckUpdated, Arr: wire.ArrSonarr,
			Item: &wire.ArrItem{Arr: wire.ArrSonarr, ID: 501, Title: "Frieren", AltTitles: []string{}, Groups: []string{"Best"}, HasFile: true},
		},
		{Answer: wire.CheckSame, Arr: wire.ArrRadarr},
	}},
	"entry_checked_gone_error": wire.EntryChecked{Copies: []wire.CopyChecked{
		{Answer: wire.CheckError, Arr: wire.ArrSonarr, Failure: &wire.ArrFailure{Code: wire.ArrTimeout, DeadlineMS: 10000}},
		{Answer: wire.CheckGone, Arr: wire.ArrRadarr},
	}},
	"pass_started":   wire.PassStarted{PassID: 4812, Position: 1},
	"pass_cancelled": wire.PassCancelled{PassID: 4812, State: wire.CancelStopping},
	"dismissal": wire.Dismissal{
		ID: "154587:sonarr", Arr: wire.ArrSonarr, ALID: 154587, At: at1, ReleaseKey: "0123456789abcdef0123456789abcdef",
		Action: wire.ActionBetterRelease, Groups: []string{"SubsPlease"},
	},
	"dismissals_bulk": wire.DismissalBulkResult{Skipped: 2, Items: []wire.DismissalResult{
		{ALID: 154587, Arr: wire.ArrSonarr, Outcome: wire.OutcomeDismissed},
		{ALID: 154587, Arr: wire.ArrRadarr, Outcome: wire.OutcomeChanged},
		{ALID: 2, Arr: wire.ArrRadarr, Outcome: wire.OutcomeNotFound},
	}},
	"last_seen":    wire.LastSeen{Seq: 90311, At: &at1},
	"ignore_saved": wire.IgnoreSaved{Version: 7, Changed: 2},
	"overrides": wire.Overrides{
		Envelope: wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 4812, Seq: 90311}, "v3.0.0-dev.3"),
		Overrides: []wire.OverrideRow{
			{ALID: 21, Tag: "9f86d081884c7d65.1", Override: wire.Override{SavedAt: at1, Version: 1, Mapping: wire.Mapping{TvdbID: 81797, SeasonKind: "present", SeasonTvdb: 1}}},
			{ALID: 47, Tag: "9f86d081884c7d65.3", Override: wire.Override{SavedAt: at2, Version: 3, Mapping: wire.Mapping{TmdbMovies: []wire.SafeInt{30, 149}, AniDBID: 9}}},
		},
	},
	"override_saved":   wire.OverrideSaved{SavedAt: at2, Version: 4, Tag: "9f86d081884c7d65.4", Changed: 1, Seq: rejudgeSeq},
	"override_removed": wire.OverrideRemoved{Changed: 1, Seq: rejudgeSeq},
	"override_preview": wire.OverridePreview{Copies: []wire.CopyPreview{
		{
			Arr: wire.ArrSonarr,
			Before: &wire.CopyJudgement{
				Shape: wire.ShapeJudged, Verdict: wire.VerdictHaveAlt, Action: wire.ActionBetterRelease,
				MatchedBy: wire.MatchedByMapping, Scope: wire.CopyScope{Kind: wire.ScopeSeason, Season: 1}, Item: 501,
			},
			After: &wire.CopyJudgement{
				Shape: wire.ShapeJudged, Verdict: wire.VerdictUnattributed, PlaceCause: wire.PlaceNotPlaced,
				MatchedBy: wire.MatchedByMapping, Scope: wire.CopyScope{Kind: wire.ScopeEpisodes, Episodes: []wire.EpisodeRef{{Season: 2, Episode: 1}}, Of: 12, Placed: 1}, Item: 501,
			},
		},
		{
			Arr:    wire.ArrRadarr,
			Before: &wire.CopyJudgement{Shape: wire.ShapeJudged, Verdict: wire.VerdictNoFile, Withheld: string(wire.WithheldNoStatedRun), Item: 77},
		},
	}},
	"overrides_imported": wire.OverridesImported{Added: 2, Updated: 1, Unchanged: 40, Removed: 3, Changed: 5, Seq: rejudgeSeq},
	"settings_saved": wire.SettingsSaved{
		Changed: &eps, Seq: &rejudgeSeq,
		PartSettings: wire.PartSettings{
			Part: "filters", Version: 8, Tag: "9f86d081884c7d65.8", SavedAt: &at2,
			Filters: &wire.FiltersSettings{
				ExcludeTags: map[string][]string{"remux": {"best"}}, ArrTagsInclude: []string{}, ArrTagsExclude: []string{"4k"},
				Ignore: []wire.SafeInt{21}, RequireDualAudio: true,
			},
		},
	},
	"secrets_saved": wire.SettingsSaved{PartSettings: wire.PartSettings{
		Part: "connections", Version: 3, Tag: "9f86d081884c7d65.3", SavedAt: &at2,
		Secrets: map[string]wire.SecretEntry{
			"sonarr.api_key": {State: wire.SecretSet, Change: wire.SecretReplaced}, "radarr.api_key": {State: wire.SecretNotSet, Change: wire.SecretCleared},
		},
		Connections: &wire.ConnectionsSettings{Sonarr: wire.ArrConnection{URL: "http://sonarr.example:8989", Enabled: true}},
	}},
	"display_saved": wire.SettingsSaved{PartSettings: wire.PartSettings{
		Part: "display", Version: 4, Tag: "9f86d081884c7d65.4", SavedAt: &at2,
		Display: &wire.DisplaySettings{Columns: []string{"verdict"}, ShortcutsOff: true},
	}},
	"store_verify": wire.StoreVerify{Mismatches: []wire.StoreMismatch{
		{Name: "derived.copies", Undecodable: 1}, {Name: "derived.copies.by_feed_item", Missing: 2, Extra: 1},
	}},
	"changed": wire.Changed{
		StoreEpoch: "0123456789abcdeffedcba9876543210", Rev: 4813,
		Kinds: []wire.ChangeKind{wire.KindCopy, wire.KindRuns},
	},
	"changed_store_health": wire.Changed{
		StoreEpoch: "0123456789abcdeffedcba9876543210",
		Kinds:      []wire.ChangeKind{wire.KindStoreHealth},
	},
}

// reportOf is c's report links as the entry route builds them.
func reportOf(c *wire.Copy) wire.CopyReport {
	r := animapreport.New("v3.0.0-dev.3").For(&animapreport.Copy{
		Record:  &mapping.Record{AniListID: int(c.ALID), AniDBID: 17617, TvdbID: 424536, SeasonKind: mapping.SeasonPresent, SeasonTvdb: 1},
		Facts:   mapping.Mapping{Seasons: []mapping.SeasonRange{{Season: 1, First: 1, Last: 28}}, SeasonsTvdb: 424536},
		Release: "v2026.11.02", Arr: c.Arr, Verdict: c.Verdict, PlaceCause: c.PlaceCause, MatchedBy: c.MatchedBy,
		Withheld: animapreport.FeedWithheld(c.Releases), AniListID: int(c.ALID),
	})
	out := wire.CopyReport{Arr: c.Arr, Suggested: r.Suggested}
	for _, l := range r.Links {
		out.Links = append(out.Links, wire.ReportLink{Kind: l.Kind, URL: l.URL})
	}
	return out
}

// written is e's body as the catalog writes it, indented as the goldens are.
func written(t *testing.T, e *httpwire.Error) []byte {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/entries/154587", nil)
	r = r.WithContext(httpserver.WithRequestID(r.Context(), "req-01"))
	w := httptest.NewRecorder()
	wirespec.Catalog.WriteError(w, r, e)
	env, err := httpwire.DecodeEnvelope(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if env.Code != e.Code {
		t.Fatalf("the catalog answered %s for %s: %s", env.Code, e.Code, w.Body.Bytes())
	}
	var out bytes.Buffer
	if err := json.Indent(&out, bytes.TrimSuffix(w.Body.Bytes(), []byte("\n")), "", "  "); err != nil {
		t.Fatal(err)
	}
	return append(out.Bytes(), '\n')
}

func TestGolden(t *testing.T) {
	for name, v := range goldens {
		t.Run(name, func(t *testing.T) {
			got, err := json.MarshalIndent(v, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, name, append(got, '\n'), ", then run the client's golden decoder tests in web")
		})
	}
	for name, e := range errorGoldens {
		t.Run(name, func(t *testing.T) { checkGolden(t, name, written(t, e), "") })
	}
}

// checkGolden compares got with testdata/<name>.json, or writes it there
// under UPDATE_GOLDEN=1; then is the mismatch message's step after the
// regeneration.
func checkGolden(t *testing.T, name string, got []byte, then string) {
	t.Helper()
	path := filepath.Join("testdata", name+".json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; write it with %s", err, regenerate)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the wire value:\n%s\nregenerate with %s%s", path, got, regenerate, then)
	}
}

// decodeStrict decodes file, one JSON value, into a new value of v's type,
// refusing a field the type does not declare.
func decodeStrict(file []byte, v any) (any, error) {
	out := reflect.New(reflect.TypeOf(v))
	dec := json.NewDecoder(bytes.NewReader(file))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out.Interface()); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the value")
	}
	return out.Elem().Interface(), nil
}

// The client decodes the same files, so each must decode into its Go type
// with no field the type lacks and carry the golden's value.
func TestGoldensDecodeIntoTheirTypes(t *testing.T) {
	for name, v := range goldens {
		t.Run(name, func(t *testing.T) {
			file, err := os.ReadFile(filepath.Join("testdata", name+".json"))
			if err != nil {
				t.Fatalf("%v; write it with %s", err, regenerate)
			}
			got, err := decodeStrict(file, v)
			if err != nil {
				t.Fatalf("%s does not decode into %T: %v", name, v, err)
			}
			again, err := json.MarshalIndent(got, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(append(again, '\n'), file) {
				t.Errorf("%s decodes to a value that encodes as\n%s", name, again)
			}
		})
	}
}

func TestGoldenFilesHaveAValue(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		name := filepath.Base(f[:len(f)-len(".json")])
		_, ok := goldens[name]
		if _, isError := errorGoldens[name]; !ok && !isError {
			t.Errorf("%s has no wire value in this test; delete it or add its value", f)
		}
	}
}

func TestEnvelopeCarriesWireAndBuild(t *testing.T) {
	b, err := json.Marshal(wire.NewEnvelope(wire.Position{Epoch: epoch, Rev: 7, Seq: 3}, "v3.0.0-dev.3"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if got, ok := m["wire"].(float64); !ok || int(got) != wire.Version {
		t.Errorf("wire = %v, want %d", m["wire"], wire.Version)
	}
	if got := m["build"]; got != "v3.0.0-dev.3" {
		t.Errorf("build = %v, want v3.0.0-dev.3", got)
	}
	if got := m["store_epoch"]; got != "0123456789abcdeffedcba9876543210" {
		t.Errorf("store_epoch = %v, want the epoch's 32 hex digits", got)
	}
	for _, k := range []string{"rev", "seq"} {
		if _, ok := m[k]; !ok {
			t.Errorf("envelope has no %q", k)
		}
	}
}
