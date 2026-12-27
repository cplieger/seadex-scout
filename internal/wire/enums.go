package wire

import (
	"fmt"

	"github.com/cplieger/go/errcode"
)

// Verdict is a copy's judgement against SeaDex.
type Verdict string

// Verdict values.
const (
	VerdictHaveBest          Verdict = "have_best"
	VerdictHaveAlt           Verdict = "have_alt"
	VerdictHaveOlderRevision Verdict = "have_older_revision"
	VerdictHaveUnlisted      Verdict = "have_unlisted"
	VerdictUnverified        Verdict = "unverified"
	VerdictUnattributed      Verdict = "unattributed"
	VerdictWithheld          Verdict = "withheld"
	VerdictNoFile            Verdict = "no_file"
	VerdictNotOnSeaDex       Verdict = "not_on_seadex"
)

// Values lists the Verdict members in wire order.
func (Verdict) Values() []string {
	return []string{
		string(VerdictHaveBest),
		string(VerdictHaveAlt),
		string(VerdictHaveOlderRevision),
		string(VerdictHaveUnlisted),
		string(VerdictUnverified),
		string(VerdictUnattributed),
		string(VerdictWithheld),
		string(VerdictNoFile),
		string(VerdictNotOnSeaDex),
	}
}

// Bytes bounds a Verdict for the generated decoder and the binder.
func (Verdict) Bytes() (lo, hi int) { return 7, 19 }

// Action is what a copy's verdict asks of the owner.
type Action string

// Action values.
const (
	ActionBetterRelease    Action = "better_release"
	ActionNewerRevision    Action = "newer_revision"
	ActionMixedGroupManual Action = "mixed_group_manual"
	ActionUnverifiable     Action = "unverifiable"
	ActionIncomplete       Action = "incomplete"
	ActionTheoreticalBest  Action = "theoretical_best"
	ActionNoneAtBest       Action = "none_at_best"
	ActionNoneFiltered     Action = "none_filtered"
	ActionNoneUnobtainable Action = "none_unobtainable"
	ActionNoneNotJudged    Action = "none_not_judged"
)

// Values lists the Action members in wire order.
func (Action) Values() []string {
	return []string{
		string(ActionBetterRelease),
		string(ActionNewerRevision),
		string(ActionMixedGroupManual),
		string(ActionUnverifiable),
		string(ActionIncomplete),
		string(ActionTheoreticalBest),
		string(ActionNoneAtBest),
		string(ActionNoneFiltered),
		string(ActionNoneUnobtainable),
		string(ActionNoneNotJudged),
	}
}

// Bytes bounds an Action for the generated decoder and the binder.
func (Action) Bytes() (lo, hi int) { return 10, 18 }

// Scope is the part of a series a copy covers: a season with its number, or
// a set of episodes.
type Scope string

// Scope values.
const (
	ScopeSeason   Scope = "season"
	ScopeEpisodes Scope = "episodes"
)

// Values lists the Scope members in wire order.
func (Scope) Values() []string { return []string{string(ScopeSeason), string(ScopeEpisodes)} }

// CopyShape says whether a copy is judged, hidden or kept as the owner set it.
type CopyShape string

// CopyShape values.
const (
	ShapeJudged CopyShape = "judged"
	ShapeHidden CopyShape = "hidden"
	ShapeKept   CopyShape = "kept"
)

// Values lists the CopyShape members in wire order.
func (CopyShape) Values() []string {
	return []string{string(ShapeJudged), string(ShapeHidden), string(ShapeKept)}
}

// Arr names one of the two arrs.
type Arr string

// Arr values.
const (
	ArrSonarr Arr = "sonarr"
	ArrRadarr Arr = "radarr"
)

// Values lists the Arr members in wire order.
func (Arr) Values() []string { return []string{string(ArrSonarr), string(ArrRadarr)} }

// Bytes bounds an Arr for the generated decoder and the binder.
func (Arr) Bytes() (lo, hi int) { return 6, 6 }

// Numbering says whether the arr numbers a copy's episodes as SeaDex does.
type Numbering string

// Numbering values.
const (
	NumberingSame    Numbering = "same"
	NumberingDiffers Numbering = "differs"
)

// Values lists the Numbering members in wire order.
func (Numbering) Values() []string { return []string{string(NumberingSame), string(NumberingDiffers)} }

// MatchedBy names how a copy was tied to its SeaDex entry.
type MatchedBy string

// MatchedBy values.
const (
	MatchedByMapping MatchedBy = "mapping"
	MatchedByTitle   MatchedBy = "title"
)

// Values lists the MatchedBy members in wire order.
func (MatchedBy) Values() []string { return []string{string(MatchedByMapping), string(MatchedByTitle)} }

// LastChange is the kind of a copy's last state change.
type LastChange string

// LastChange values.
const (
	LastChangeAdded    LastChange = "added"
	LastChangeFound    LastChange = "found"
	LastChangeResolved LastChange = "resolved"
	LastChangeCleared  LastChange = "cleared"
	LastChangeVerdict  LastChange = "verdict"
	LastChangeHidden   LastChange = "hidden"
	LastChangeKept     LastChange = "kept"
)

// Values lists the LastChange members in wire order.
func (LastChange) Values() []string {
	return []string{
		string(LastChangeAdded),
		string(LastChangeFound),
		string(LastChangeResolved),
		string(LastChangeCleared),
		string(LastChangeVerdict),
		string(LastChangeHidden),
		string(LastChangeKept),
	}
}

// HiddenReason is why a copy is hidden.
type HiddenReason string

// HiddenReason values.
const (
	HiddenSpecialsOff       HiddenReason = "specials_off"
	HiddenNotPlacedInSeries HiddenReason = "not_placed_in_series"
	HiddenOtherCopyJudged   HiddenReason = "other_copy_judged"
)

// Values lists the HiddenReason members in wire order.
func (HiddenReason) Values() []string {
	return []string{
		string(HiddenSpecialsOff),
		string(HiddenNotPlacedInSeries),
		string(HiddenOtherCopyJudged),
	}
}

// PlaceCause is why a copy could not be placed in its series.
type PlaceCause string

// PlaceCause values.
const (
	PlaceNotPlaced        PlaceCause = "not_placed"
	PlaceOrderNoMappingID PlaceCause = "order_no_mapping_id"
	PlaceOrderNoSonarrID  PlaceCause = "order_no_sonarr_id"
	PlaceOrderNotInOrder  PlaceCause = "order_not_in_order"
)

// Values lists the PlaceCause members in wire order.
func (PlaceCause) Values() []string {
	return []string{
		string(PlaceNotPlaced),
		string(PlaceOrderNoMappingID),
		string(PlaceOrderNoSonarrID),
		string(PlaceOrderNotInOrder),
	}
}

// FeedWithheld is why a release is kept out of the Torznab feed.
type FeedWithheld string

// FeedWithheld values.
const (
	WithheldNoStatedRun          FeedWithheld = "no_stated_run"
	WithheldRunNotConsecutive    FeedWithheld = "run_not_consecutive"
	WithheldRunOutOfRange        FeedWithheld = "run_out_of_range"
	WithheldTorrentNotEntryAlone FeedWithheld = "torrent_not_entry_alone"
	WithheldContestedTitle       FeedWithheld = "contested_title"
	WithheldSeriesNotInSonarr    FeedWithheld = "series_not_in_sonarr"
	WithheldNoMapping            FeedWithheld = "no_mapping"
	WithheldFiltered             FeedWithheld = "filtered"
	WithheldUnobtainable         FeedWithheld = "unobtainable"
)

// Values lists the FeedWithheld members in wire order.
func (FeedWithheld) Values() []string {
	return []string{
		string(WithheldNoStatedRun),
		string(WithheldRunNotConsecutive),
		string(WithheldRunOutOfRange),
		string(WithheldTorrentNotEntryAlone),
		string(WithheldContestedTitle),
		string(WithheldSeriesNotInSonarr),
		string(WithheldNoMapping),
		string(WithheldFiltered),
		string(WithheldUnobtainable),
	}
}

// ReportKind is one kind of report animap's issue form takes.
type ReportKind string

// ReportKind values.
const (
	ReportWrongTVDBPlacement ReportKind = "wrong_tvdb_placement"
	ReportWrongTMDBMovie     ReportKind = "wrong_tmdb_movie"
	ReportMissingTVDB        ReportKind = "missing_tvdb"
	ReportMissingTMDB        ReportKind = "missing_tmdb"
	ReportNotPlaced          ReportKind = "not_placed"
	ReportWrongParts         ReportKind = "wrong_parts"
)

// Values lists the ReportKind members in wire order.
func (ReportKind) Values() []string {
	return []string{
		string(ReportWrongTVDBPlacement),
		string(ReportWrongTMDBMovie),
		string(ReportMissingTVDB),
		string(ReportMissingTMDB),
		string(ReportNotPlaced),
		string(ReportWrongParts),
	}
}

// HealthState is a health component's state.
type HealthState string

// HealthState values.
const (
	HealthOK            HealthState = "ok"
	HealthDegraded      HealthState = "degraded"
	HealthFailing       HealthState = "failing"
	HealthUnknown       HealthState = "unknown"
	HealthNotConfigured HealthState = "not_configured"
)

// Values lists the HealthState members in wire order.
func (HealthState) Values() []string {
	return []string{
		string(HealthOK),
		string(HealthDegraded),
		string(HealthFailing),
		string(HealthUnknown),
		string(HealthNotConfigured),
	}
}

// ComponentKind is a health component's kind.
type ComponentKind string

// ComponentKind values.
const (
	ComponentScout       ComponentKind = "scout"
	ComponentArr         ComponentKind = "arr"
	ComponentArrWatch    ComponentKind = "arr_watch"
	ComponentSeaDex      ComponentKind = "seadex"
	ComponentAniList     ComponentKind = "anilist"
	ComponentMapping     ComponentKind = "mapping"
	ComponentIndexer     ComponentKind = "indexer"
	ComponentProwlarr    ComponentKind = "prowlarr"
	ComponentStore       ComponentKind = "store"
	ComponentCredentials ComponentKind = "credentials"
)

// Values lists the ComponentKind members in wire order.
func (ComponentKind) Values() []string {
	return []string{
		string(ComponentScout),
		string(ComponentArr),
		string(ComponentArrWatch),
		string(ComponentSeaDex),
		string(ComponentAniList),
		string(ComponentMapping),
		string(ComponentIndexer),
		string(ComponentProwlarr),
		string(ComponentStore),
		string(ComponentCredentials),
	}
}

// PassKind is the kind of a pass.
type PassKind string

// PassKind values.
const (
	PassReconcile  PassKind = "reconcile"
	PassTick       PassKind = "tick"
	PassReevaluate PassKind = "reevaluate"
	PassEntry      PassKind = "entry"
)

// Values lists the PassKind members in wire order.
func (PassKind) Values() []string {
	return []string{
		string(PassReconcile),
		string(PassTick),
		string(PassReevaluate),
		string(PassEntry),
	}
}

// RunOutcome is how a pass's run ended.
type RunOutcome string

// RunOutcome values.
const (
	RunOK          RunOutcome = "ok"
	RunDegraded    RunOutcome = "degraded"
	RunFailed      RunOutcome = "failed"
	RunCancelled   RunOutcome = "cancelled"
	RunSkipped     RunOutcome = "skipped"
	RunInterrupted RunOutcome = "interrupted"
)

// Values lists the RunOutcome members in wire order.
func (RunOutcome) Values() []string {
	return []string{
		string(RunOK),
		string(RunDegraded),
		string(RunFailed),
		string(RunCancelled),
		string(RunSkipped),
		string(RunInterrupted),
	}
}

// PassPhase is the phase a pass's run is in, or the one it ended in.
type PassPhase string

// PassPhase values, in the order a pass runs them.
const (
	PhaseQueued            PassPhase = "queued"
	PhaseStarted           PassPhase = "started"
	PhaseProbing           PassPhase = "probing"
	PhaseWalkingSonarr     PassPhase = "walking_sonarr"
	PhaseWalkingRadarr     PassPhase = "walking_radarr"
	PhaseCheckingMapping   PassPhase = "checking_mapping"
	PhaseFetchingCatalogue PassPhase = "fetching_catalogue"
	PhaseFetchingWindow    PassPhase = "fetching_window"
	PhaseFetchingEntries   PassPhase = "fetching_entries"
	PhaseReadingItems      PassPhase = "reading_items"
	PhaseBuildingFeed      PassPhase = "building_feed"
	PhaseAdvancingFeed     PassPhase = "advancing_feed"
	PhaseMatching          PassPhase = "matching"
	PhasePublishing        PassPhase = "publishing"
)

// Values lists the PassPhase members in wire order.
func (PassPhase) Values() []string {
	return []string{
		string(PhaseQueued),
		string(PhaseStarted),
		string(PhaseProbing),
		string(PhaseWalkingSonarr),
		string(PhaseWalkingRadarr),
		string(PhaseCheckingMapping),
		string(PhaseFetchingCatalogue),
		string(PhaseFetchingWindow),
		string(PhaseFetchingEntries),
		string(PhaseReadingItems),
		string(PhaseBuildingFeed),
		string(PhaseAdvancingFeed),
		string(PhaseMatching),
		string(PhasePublishing),
	}
}

// ChangeKind names what a changed frame covers: the views that hold it
// read again.
type ChangeKind string

// ChangeKind values.
const (
	KindCopy        ChangeKind = "copy"
	KindEntry       ChangeKind = "entry"
	KindDismissal   ChangeKind = "dismissal"
	KindGrabs       ChangeKind = "grabs"
	KindGrabBatch   ChangeKind = "grab_batch"
	KindRuns        ChangeKind = "runs"
	KindHealth      ChangeKind = "health"
	KindProblems    ChangeKind = "problems"
	KindLastSeen    ChangeKind = "last_seen"
	KindSettings    ChangeKind = "settings"
	KindOverrides   ChangeKind = "overrides"
	KindFeedKeys    ChangeKind = "feed_keys"
	KindSecurityLog ChangeKind = "security_log"
	KindFeed        ChangeKind = "feed"
	KindUpstream    ChangeKind = "upstream"
	KindTags        ChangeKind = "tags"
	KindArrTags     ChangeKind = "arr_tags"
	// KindStoreHealth, KindRunProgress and KindGateState are the in-memory
	// kinds, sent with no rev: they follow the store's in-memory health, the
	// executor's queue and running pass, and the upstream gates' states, not
	// a commit.
	KindStoreHealth ChangeKind = "store_health"
	KindRunProgress ChangeKind = "run_progress"
	KindGateState   ChangeKind = "gate_state"
)

// Values lists the ChangeKind members in wire order.
func (ChangeKind) Values() []string {
	return []string{
		string(KindCopy),
		string(KindEntry),
		string(KindDismissal),
		string(KindGrabs),
		string(KindGrabBatch),
		string(KindRuns),
		string(KindHealth),
		string(KindProblems),
		string(KindLastSeen),
		string(KindSettings),
		string(KindOverrides),
		string(KindFeedKeys),
		string(KindSecurityLog),
		string(KindFeed),
		string(KindUpstream),
		string(KindTags),
		string(KindArrTags),
		string(KindStoreHealth),
		string(KindRunProgress),
		string(KindGateState),
	}
}

// GrabSource is where a grab came from.
type GrabSource string

// GrabSource values.
const (
	SourceUI   GrabSource = "ui"
	SourceFeed GrabSource = "feed"
	SourceArr  GrabSource = "arr"
)

// Values lists the GrabSource members in wire order.
func (GrabSource) Values() []string {
	return []string{string(SourceUI), string(SourceFeed), string(SourceArr)}
}

// GrabStep is a grab's download step as the arr reports it.
type GrabStep string

// GrabStep values.
const (
	StepDownloading    GrabStep = "downloading"
	StepDownloaded     GrabStep = "downloaded"
	StepImportBlocked  GrabStep = "import_blocked"
	StepDownloadFailed GrabStep = "download_failed"
)

// Values lists the GrabStep members in wire order.
func (GrabStep) Values() []string {
	return []string{
		string(StepDownloading),
		string(StepDownloaded),
		string(StepImportBlocked),
		string(StepDownloadFailed),
	}
}

// GrabState is a grab record's state; grablog's states cross as these codes.
type GrabState string

// GrabState values.
const (
	GrabSending        GrabState = "sending"
	GrabUnconfirmed    GrabState = "unconfirmed"
	GrabGrabbed        GrabState = "grabbed"
	GrabDownloading    GrabState = "downloading"
	GrabDownloaded     GrabState = "downloaded"
	GrabImportBlocked  GrabState = "import_blocked"
	GrabDownloadFailed GrabState = "download_failed"
	GrabNotInQueue     GrabState = "not_in_queue"
	GrabNeverQueued    GrabState = "never_queued"
	GrabUntracked      GrabState = "untracked"
	GrabImported       GrabState = "imported"
	GrabFailed         GrabState = "failed"
	GrabIgnored        GrabState = "ignored"
	GrabReplaced       GrabState = "replaced"
	GrabRefused        GrabState = "refused"
	GrabNotSeen        GrabState = "not_seen"
)

// Values lists the GrabState members in wire order.
func (GrabState) Values() []string {
	return []string{
		string(GrabSending),
		string(GrabUnconfirmed),
		string(GrabGrabbed),
		string(GrabDownloading),
		string(GrabDownloaded),
		string(GrabImportBlocked),
		string(GrabDownloadFailed),
		string(GrabNotInQueue),
		string(GrabNeverQueued),
		string(GrabUntracked),
		string(GrabImported),
		string(GrabFailed),
		string(GrabIgnored),
		string(GrabReplaced),
		string(GrabRefused),
		string(GrabNotSeen),
	}
}

// OpenCheck is the entry open check's answer for one copy.
type OpenCheck string

// OpenCheck values.
const (
	CheckSame    OpenCheck = "same"
	CheckUpdated OpenCheck = "updated"
	CheckGone    OpenCheck = "gone"
	CheckError   OpenCheck = "error"
)

// Values lists the OpenCheck members in wire order.
func (OpenCheck) Values() []string {
	return []string{
		string(CheckSame),
		string(CheckUpdated),
		string(CheckGone),
		string(CheckError),
	}
}

// OfferVerdict is the arr's verdict on a grab offer.
type OfferVerdict string

// OfferVerdict values.
const (
	OfferApproved            OfferVerdict = "approved"
	OfferRejected            OfferVerdict = "rejected"
	OfferTemporarilyRejected OfferVerdict = "temporarily_rejected"
)

// Values lists the OfferVerdict members in wire order.
func (OfferVerdict) Values() []string {
	return []string{
		string(OfferApproved),
		string(OfferRejected),
		string(OfferTemporarilyRejected),
	}
}

// SearchNote is a note on how a release search was asked.
type SearchNote string

// SearchNote values.
const (
	NoteAnimeSeasonQuery    SearchNote = "anime_season_query"
	NoteSingleEpisodeSeason SearchNote = "single_episode_season"
	NoteAbsoluteSpecial     SearchNote = "absolute_special"
)

// Values lists the SearchNote members in wire order.
func (SearchNote) Values() []string {
	return []string{
		string(NoteAnimeSeasonQuery),
		string(NoteSingleEpisodeSeason),
		string(NoteAbsoluteSpecial),
	}
}

// ActivityKind is the kind of an activity row.
type ActivityKind string

// ActivityKind values.
const (
	ActivityPass         ActivityKind = "pass"
	ActivityProblem      ActivityKind = "problem"
	ActivityGrab         ActivityKind = "grab"
	ActivityGrabBackfill ActivityKind = "grab_backfill"
)

// Values lists the ActivityKind members in wire order.
func (ActivityKind) Values() []string {
	return []string{
		string(ActivityPass),
		string(ActivityProblem),
		string(ActivityGrab),
		string(ActivityGrabBackfill),
	}
}

// TagState is a SeaDex tag's place in the census.
type TagState string

// TagState values.
const (
	TagInUse        TagState = "in_use"
	TagNoLongerUsed TagState = "no_longer_used"
	TagNotSeen      TagState = "not_seen"
)

// Values lists the TagState members in wire order.
func (TagState) Values() []string {
	return []string{string(TagInUse), string(TagNoLongerUsed), string(TagNotSeen)}
}

// NoticeKind is a health notice's kind.
type NoticeKind string

// NoticeKind values.
const (
	NoticeStoreRestored NoticeKind = "store_restored"
)

// Values lists the NoticeKind members in wire order.
func (NoticeKind) Values() []string {
	return []string{string(NoticeStoreRestored)}
}

// SecretState is a secret's state: set, not set, or stored but sealed under
// a key file this start does not hold (unreadable). It is never a verdict:
// whether a service refused a key is the credentials component's.
type SecretState string

// SecretState values.
const (
	SecretSet        SecretState = "set"
	SecretNotSet     SecretState = "not_set"
	SecretUnreadable SecretState = "unreadable"
)

// Values lists the SecretState members in wire order.
func (SecretState) Values() []string {
	return []string{string(SecretSet), string(SecretNotSet), string(SecretUnreadable)}
}

// SecretChange is what a settings save did to one stored secret.
type SecretChange string

// SecretChange values.
const (
	SecretKept     SecretChange = "kept"
	SecretReplaced SecretChange = "replaced"
	SecretCleared  SecretChange = "cleared"
)

// Values lists the SecretChange members in wire order.
func (SecretChange) Values() []string {
	return []string{string(SecretKept), string(SecretReplaced), string(SecretCleared)}
}

// LogLevel is the log's level, as PUT /api/v1/log-level sets it until
// the next restart.
type LogLevel string

// LogLevel values.
const (
	LogDebug LogLevel = "debug"
	LogInfo  LogLevel = "info"
	LogWarn  LogLevel = "warn"
	LogError LogLevel = "error"
)

// Values lists the LogLevel members in wire order.
func (LogLevel) Values() []string {
	return []string{string(LogDebug), string(LogInfo), string(LogWarn), string(LogError)}
}

// UnmarshalText accepts exactly a member, so a body naming another level is
// refused before any handler runs.
func (l *LogLevel) UnmarshalText(text []byte) error {
	switch v := LogLevel(text); v {
	case LogDebug, LogInfo, LogWarn, LogError:
		*l = v
		return nil
	}
	return fmt.Errorf("%q is not debug, info, warn or error", text)
}

// SecretSource is the channel SEADEX_SCOUT_FEED_KEY's value came from: the
// variable itself, or the file its _FILE form names.
type SecretSource string

// SecretSource values.
const (
	SourceEnv  SecretSource = "env"
	SourceFile SecretSource = "file"
)

// Values lists the SecretSource members in wire order.
func (SecretSource) Values() []string { return []string{string(SourceEnv), string(SourceFile)} }

// ProwlarrClass is the failure class a Prowlarr call is counted under.
type ProwlarrClass string

// ProwlarrClass values.
const (
	ProwlarrCredentials ProwlarrClass = "credentials"
	ProwlarrRateLimited ProwlarrClass = "rate_limited"
	ProwlarrMalformed   ProwlarrClass = "malformed"
	ProwlarrRejected    ProwlarrClass = "rejected"
	ProwlarrUnavailable ProwlarrClass = "unavailable"
)

// Values lists the ProwlarrClass members in wire order.
func (ProwlarrClass) Values() []string {
	return []string{
		string(ProwlarrCredentials),
		string(ProwlarrRateLimited),
		string(ProwlarrMalformed),
		string(ProwlarrRejected),
		string(ProwlarrUnavailable),
	}
}

// CallFailure is the class an upstream's failed call is counted under, by
// httpclient's classification.
type CallFailure string

// CallFailure values.
const (
	CallTransient CallFailure = "transient"
	CallPermanent CallFailure = "permanent"
	CallAuth      CallFailure = "auth"
	CallRateLimit CallFailure = "rate_limit"
	CallTooLarge  CallFailure = "too_large"
)

// Values lists the CallFailure members in wire order.
func (CallFailure) Values() []string {
	return []string{
		string(CallTransient),
		string(CallPermanent),
		string(CallAuth),
		string(CallRateLimit),
		string(CallTooLarge),
	}
}

// HarvestLatch is the latch a title harvest run left on a Prowlarr scope.
type HarvestLatch string

// HarvestLatch values.
const (
	HarvestMalformed  HarvestLatch = "malformed"
	HarvestRejected   HarvestLatch = "rejected"
	HarvestNoProgress HarvestLatch = "no_progress"
)

// Values lists the HarvestLatch members in wire order.
func (HarvestLatch) Values() []string {
	return []string{
		string(HarvestMalformed),
		string(HarvestRejected),
		string(HarvestNoProgress),
	}
}

// SecurityLogKind is a security log entry kind the app appends; the
// library's own kinds cross as their codes.
type SecurityLogKind string

// SecurityLogKind values.
const (
	SecurityPublicURLChanged     SecurityLogKind = "public_url_changed"
	SecurityOIDCProviderChanged  SecurityLogKind = "oidc_provider_changed"
	SecuritySecondFactorChanged  SecurityLogKind = "second_factor_changed"
	SecuritySessionLimitsChanged SecurityLogKind = "session_limits_changed"
)

// Values lists the SecurityLogKind members in wire order.
func (SecurityLogKind) Values() []string {
	return []string{
		string(SecurityPublicURLChanged),
		string(SecurityOIDCProviderChanged),
		string(SecuritySecondFactorChanged),
		string(SecuritySessionLimitsChanged),
	}
}

// OIDCHeld is why access holds single sign-on off under the Security part.
type OIDCHeld string

// OIDCHeldMultiFactorUnset is access's reason oidc_multi_factor_unset: a
// second factor is required and no multi-factor claim is named.
const OIDCHeldMultiFactorUnset OIDCHeld = "oidc_multi_factor_unset"

// Values lists the OIDCHeld members in wire order.
func (OIDCHeld) Values() []string { return []string{string(OIDCHeldMultiFactorUnset)} }

// ArrFailureCode is the class of a failed arr call. Each value but
// ArrEpisodesFailed is also an error code, since an answer failing with that
// class carries it as code; ArrEpisodesFailed names a walk's own stop, which
// no route answers.
type ArrFailureCode string

// ArrFailureCode values.
const (
	ArrChanged        ArrFailureCode = "arr_changed"
	ArrUnsupported    ArrFailureCode = "arr_unsupported"
	ArrUnauthorized   ArrFailureCode = "arr_unauthorized"
	ArrStatus         ArrFailureCode = "arr_status"
	ArrBadAnswer      ArrFailureCode = "arr_bad_answer"
	ArrTimeout        ArrFailureCode = "arr_timeout"
	ArrUnreachable    ArrFailureCode = "arr_unreachable"
	ArrEpisodesFailed ArrFailureCode = "arr_episodes_failed"
	ArrNotSent        ArrFailureCode = "arr_not_sent"
)

// Values lists the ArrFailureCode members in wire order.
func (ArrFailureCode) Values() []string {
	return []string{
		string(ArrChanged),
		string(ArrUnsupported),
		string(ArrUnauthorized),
		string(ArrStatus),
		string(ArrBadAnswer),
		string(ArrTimeout),
		string(ArrUnreachable),
		string(ArrEpisodesFailed),
		string(ArrNotSent),
	}
}

// UnreachableCause is why an arr could not be reached.
type UnreachableCause string

// UnreachableCause values.
const (
	CauseDNS     UnreachableCause = "dns"
	CauseRefused UnreachableCause = "refused"
	CauseReset   UnreachableCause = "reset"
	CauseTLS     UnreachableCause = "tls"
	CauseUnknown UnreachableCause = "unknown"
)

// Values lists the UnreachableCause members in wire order.
func (UnreachableCause) Values() []string {
	return []string{
		string(CauseDNS),
		string(CauseRefused),
		string(CauseReset),
		string(CauseTLS),
		string(CauseUnknown),
	}
}

// ArrFailureReason is the reason an arr_unsupported or an arr_not_sent
// failure carries. For arr_unsupported it is why the arr's API cannot be
// read; for arr_not_sent it is the code the arr's gate refused the call with.
// ReasonUnknown stands for a reason arrapi adds later or a refusal no arr
// gate gives.
type ArrFailureReason string

// ArrFailureReason values.
const (
	ReasonV5Unreachable      ArrFailureReason = "v5_unreachable"
	ReasonUnsupportedVersion ArrFailureReason = "unsupported_version"
	ReasonUnknownGeneration  ArrFailureReason = "unknown_generation"
	ReasonWrongApp           ArrFailureReason = "wrong_app"
	ReasonNotAPI             ArrFailureReason = "not_api"
	ReasonNoVersionHeader    ArrFailureReason = "no_version_header"
	ReasonUnknown            ArrFailureReason = "unknown"
	ReasonHeld               ArrFailureReason = "upstream_held"
	ReasonCooling            ArrFailureReason = "upstream_cooling"
	ReasonCredentialWait     ArrFailureReason = "upstream_credential_wait"     //nolint:gosec // G101: a refusal code, not a credential
	ReasonCredentialDisabled ArrFailureReason = "upstream_credential_disabled" //nolint:gosec // G101: a refusal code, not a credential
	ReasonDestinationRefused ArrFailureReason = "destination_refused"
)

// Values lists the ArrFailureReason members in wire order.
func (ArrFailureReason) Values() []string {
	return []string{
		string(ReasonV5Unreachable),
		string(ReasonUnsupportedVersion),
		string(ReasonUnknownGeneration),
		string(ReasonWrongApp),
		string(ReasonNotAPI),
		string(ReasonNoVersionHeader),
		string(ReasonUnknown),
		string(ReasonHeld),
		string(ReasonCooling),
		string(ReasonCredentialWait),
		string(ReasonCredentialDisabled),
		string(ReasonDestinationRefused),
	}
}

// GateHealth is an upstream gate's health as callgate reports it.
type GateHealth string

// GateHealth values.
const (
	GateOK       GateHealth = "ok"
	GateDegraded GateHealth = "degraded"
	GateDisabled GateHealth = "disabled"
)

// Values lists the GateHealth members in wire order.
func (GateHealth) Values() []string {
	return []string{string(GateOK), string(GateDegraded), string(GateDisabled)}
}

// GateCode is why an upstream gate is not ok, callgate's state code: held
// for one pool's hold, slowed for the whole upstream's, unreachable while it
// cools after temporary failures, credential_wait and credential_disabled
// for its key. No v3 gate sets a time cap, so paced is never met.
type GateCode string

// GateCode values.
const (
	GateHeld               GateCode = "held"
	GateSlowed             GateCode = "slowed"
	GateUnreachable        GateCode = "unreachable"
	GateCredentialWait     GateCode = "credential_wait"     //nolint:gosec // G101: a state code, not a credential
	GateCredentialDisabled GateCode = "credential_disabled" //nolint:gosec // G101: a state code, not a credential
	GatePaced              GateCode = "paced"
)

// Values lists the GateCode members in wire order.
func (GateCode) Values() []string {
	return []string{
		string(GateHeld),
		string(GateSlowed),
		string(GateUnreachable),
		string(GateCredentialWait),
		string(GateCredentialDisabled),
		string(GatePaced),
	}
}

// KeyVerdict is an outbound key's verdict at its gate: accepted,
// credential_wait while it waits after a refusal, credential_disabled once
// the gate has turned it off.
type KeyVerdict string

// KeyVerdict values.
const (
	KeyAccepted           KeyVerdict = "accepted"
	KeyCredentialWait     KeyVerdict = "credential_wait"     //nolint:gosec // G101: a verdict code, not a credential
	KeyCredentialDisabled KeyVerdict = "credential_disabled" //nolint:gosec // G101: a verdict code, not a credential
)

// Values lists the KeyVerdict members in wire order.
func (KeyVerdict) Values() []string {
	return []string{string(KeyAccepted), string(KeyCredentialWait), string(KeyCredentialDisabled)}
}

// The host check's two sources, which its refusal's remediation names:
// AllowedHostsVar, the variable listing the extra host names it admits, and
// PublicURLPlace, where the public URL it admits is set.
const (
	AllowedHostsVar = "SEADEX_SCOUT_ALLOWED_HOSTS"
	PublicURLPlace  = "the public URL in Settings"
)

// The error answers' codes, the values a client branches on. The auth codes
// are access's, which the app's gate answers in its own envelope.
const (
	CodeStoreUnavailable   errcode.Code = "store_unavailable"
	CodeStoreCorrupt       errcode.Code = "store_corrupt"
	CodeStaleVersion       errcode.Code = "stale_version"
	CodeWireMismatch       errcode.Code = "wire_mismatch"
	CodeBadBody            errcode.Code = "bad_body"
	CodeBadQuery           errcode.Code = "bad_query"
	CodeCursorInvalid      errcode.Code = "cursor_invalid"
	CodeBodyTooLarge       errcode.Code = "body_too_large"
	CodeNotFound           errcode.Code = "not_found"
	CodeMethodNotAllowed   errcode.Code = "method_not_allowed"
	CodeInternal           errcode.Code = "internal_error"
	CodeHostNotAllowed     errcode.Code = "host_not_allowed"
	CodeUIUnbuilt          errcode.Code = "ui_unbuilt"
	CodePreconditionFailed errcode.Code = "precondition_failed"
	CodeAuthRequired       errcode.Code = "auth_required"
	CodeAuthSessionExpired errcode.Code = "auth_session_expired"
	CodeAuthKeyInvalid     errcode.Code = "auth_key_invalid"
	CodePersonRequired     errcode.Code = "person_required"
	CodeAuthScopeRequired  errcode.Code = "auth_scope_required"
	CodeAuthUnavailable    errcode.Code = "auth_unavailable"
	CodeSettingsInvalid    errcode.Code = "settings_invalid"
	CodeCooldownActive     errcode.Code = "cooldown_active"
	CodeQueueFull          errcode.Code = "queue_full"
	CodeHeldLimit          errcode.Code = "held_limit"
	CodeJobRunning         errcode.Code = "job_running"
	CodeLastMethod         errcode.Code = "last_method"
	CodeRPIDMoves          errcode.Code = "rp_id_moves"
	CodeIfMatchRequired    errcode.Code = "if_match_required"
	CodePassNotFound       errcode.Code = "pass_not_found"
	CodePassPublishing     errcode.Code = "pass_publishing"
	CodeOfferExpired       errcode.Code = "offer_expired"
	CodeBadOffer           errcode.Code = "bad_offer"
	CodeBadRelease         errcode.Code = "bad_release"
	CodeBadReleaseKey      errcode.Code = "bad_release_key"
	CodeDuplicateItem      errcode.Code = "duplicate_item"
	CodeFeedKeyNameTaken   errcode.Code = "feed_key_name_taken"
	CodeFeedKeyInvalid     errcode.Code = "feed_key_invalid"
	CodeOverridesInvalid   errcode.Code = "overrides_invalid"
	CodeOverridesTooLarge  errcode.Code = "overrides_too_large"
	CodeArrRejected        errcode.Code = "arr_rejected"
	CodeArrRefused         errcode.Code = "arr_refused"
	CodeArrSearchBusy      errcode.Code = "arr_search_busy"
	CodeBatchRunning       errcode.Code = "batch_running"
	CodeBatchTooLarge      errcode.Code = "batch_too_large"
	CodeCopyChanged        errcode.Code = "copy_changed"
	CodeFindingChanged     errcode.Code = "finding_changed"
	CodeGrabInProgress     errcode.Code = "grab_in_progress"
	CodeNoGrabScope        errcode.Code = "no_grab_scope"
	CodeNoSearchScope      errcode.Code = "no_search_scope"
	CodeNothingToDismiss   errcode.Code = "nothing_to_dismiss"
	CodeOutcomeUnknown     errcode.Code = "outcome_unknown"
	CodeReleaseUnavailable errcode.Code = "release_unavailable"
	CodeArrChanged         errcode.Code = errcode.Code(ArrChanged)
	CodeArrUnsupported     errcode.Code = errcode.Code(ArrUnsupported)
	CodeArrUnauthorized    errcode.Code = errcode.Code(ArrUnauthorized)
	CodeArrStatus          errcode.Code = errcode.Code(ArrStatus)
	CodeArrBadAnswer       errcode.Code = errcode.Code(ArrBadAnswer)
	CodeArrTimeout         errcode.Code = errcode.Code(ArrTimeout)
	CodeArrUnreachable     errcode.Code = errcode.Code(ArrUnreachable)
	CodeArrNotSent         errcode.Code = errcode.Code(ArrNotSent)
)

// access's codes that the gate or a Security save answers too.
const (
	CodeAuthSecondFactorRequired errcode.Code = "auth_second_factor_required"
	CodeAuthLastMethod           errcode.Code = "auth_last_method"
	CodeAuthRecentAuthRequired   errcode.Code = "auth_recent_auth_required"
	CodeAuthHTTPSRequired        errcode.Code = "auth_https_required"
	CodeAuthBadRequest           errcode.Code = "auth_bad_request"
	CodeAuthInvalidCredentials   errcode.Code = "auth_invalid_credentials" //nolint:gosec // G101: an error code, not a credential
)
