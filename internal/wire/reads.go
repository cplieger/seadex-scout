package wire

import (
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// Bootstrap is GET /api/bootstrap's answer: what every page needs before
// its first read. DeadlineAt is when a missing pass turns the scan stalled;
// PublicOrigin is the https address people reach the app at, empty while none
// is known.
type Bootstrap struct {
	DeadlineAt   *time.Time       `json:"deadline_at,omitempty"`
	PublicOrigin string           `json:"public_origin"`
	LastSeen     LastSeen         `json:"last_seen"`
	Display      settings.Display `json:"display"`
	Envelope
}

// LastSeen is the owner's last-visit mark: the change sequence value it was
// set at and when. Both are zero before the first mark.
type LastSeen struct {
	At  *time.Time `json:"at,omitempty"`
	Seq StoreSeq   `json:"seq"`
}

// Activity is one page of GET /api/activity, newest first. Totals is set
// only for since=mark.
type Activity struct {
	Totals *ActivityTotals `json:"totals,omitempty"`
	httpwire.List[ActivityRow]
	Envelope
}

// ActivityRow is one activity row: a finished run or a grab of the last
// week, by Kind.
type ActivityRow struct {
	Run  *RunRow      `json:"run,omitempty"`
	Grab *GrabRecord  `json:"grab,omitempty"`
	Kind ActivityKind `json:"kind"`
}

// ActivityTotals counts the rows above the owner's mark.
type ActivityTotals struct {
	Grabs         Count `json:"grabs"`
	CopiesRemoved Count `json:"copies_removed"`
}

// RunRow is one pass run. Started is absent while it is queued; Finished
// and Outcome are absent while it is open. Phase is the phase it is in or
// ended in, at Step of its pipeline's Steps (both absent outside one).
// PhaseDurations are in the order the pass ran them. Skipped lists each arr
// the pass skipped with the failure its walk met; Judged, Changed and
// Removed count its copies, NewItems the feed items it added.
type RunRow struct {
	Queued         time.Time       `json:"queued"`
	Started        *time.Time      `json:"started,omitempty"`
	Finished       *time.Time      `json:"finished,omitempty"`
	Kind           PassKind        `json:"kind"`
	Trigger        string          `json:"trigger"`
	Outcome        RunOutcome      `json:"outcome,omitzero"`
	Phase          PassPhase       `json:"phase"`
	Class          string          `json:"class,omitzero"`
	Reasons        []string        `json:"reasons,omitempty"`
	Skipped        []SkippedArr    `json:"skipped,omitempty"`
	PhaseDurations []PhaseDuration `json:"phase_durations,omitempty"`
	ID             PassID          `json:"id"`
	Step           Count           `json:"step,omitzero"`
	Steps          Count           `json:"steps,omitzero"`
	Judged         Count           `json:"judged"`
	Changed        Count           `json:"changed"`
	Removed        Count           `json:"removed"`
	Findings       Count           `json:"findings"`
	NewItems       Count           `json:"new_items"`
	Baseline       bool            `json:"baseline"`
}

// PhaseDuration is the time a run spent in one phase.
type PhaseDuration struct {
	Phase      PassPhase `json:"phase"`
	DurationMS Millis    `json:"duration_ms"`
}

// SkippedArr is one arr a pass skipped, with its reason and, for a failed
// walk, the failure.
type SkippedArr struct {
	Failure *ArrFailure `json:"failure,omitempty"`
	Arr     Arr         `json:"arr"`
	Reason  string      `json:"reason"`
}

// Health is GET /api/health's answer: every component of the current
// configuration, the notices that stand, and the executor's work.
type Health struct {
	Components []Component `json:"components"`
	Notices    []Notice    `json:"notices"`
	Work       Work        `json:"work"`
	Envelope
}

// Work is what the executor runs now, read from its memory: Running is
// absent while no pass runs, and Queued is in queue order. NextFullCheck is when the
// next full check comes by itself, absent while one is due: after a check that could
// not read Sonarr, Radarr or SeaDex it comes sooner, once they answer again.
type Work struct {
	Running       *RunningPass `json:"running,omitempty"`
	NextFullCheck *time.Time   `json:"next_full_check,omitempty"`
	Queued        []QueuedPass `json:"queued"`
}

// RunningPass is the running pass: its run id, kind, the phase it reached
// and its step, Step of Steps, both absent before its pipeline is known.
type RunningPass struct {
	Started time.Time `json:"started"`
	Kind    PassKind  `json:"kind"`
	Phase   PassPhase `json:"phase"`
	ID      PassID    `json:"id"`
	Step    Count     `json:"step,omitzero"`
	Steps   Count     `json:"steps,omitzero"`
}

// QueuedPass is a request waiting behind the running pass, by the run id a
// cancel takes.
type QueuedPass struct {
	Kind PassKind `json:"kind"`
	ID   PassID   `json:"id"`
}

// Notice is a past event the owner should read, which changes no
// component's state. A store_restored notice carries the backup's time, and
// FeedKeysOff when its feed keys came back revoked: make a new one, and put it into Sonarr and Radarr.
type Notice struct {
	At          *time.Time `json:"at,omitempty"`
	BackupAt    *time.Time `json:"backup_at,omitempty"`
	Kind        NoticeKind `json:"kind"`
	FeedKeysOff bool       `json:"feed_keys_off,omitzero"`
}

// Component is one health component's state. ID is the string a client
// passes back to GET /api/health/{component}. Failure is the arr
// failure behind an arr's state, Call why the last call to another service failed, Gate
// the state of the upstream gate its calls go through, read when the answer is built.
type Component struct {
	Since     *time.Time    `json:"since,omitempty"`
	Failure   *ArrFailure   `json:"failure,omitempty"`
	Call      *CallFailure  `json:"call,omitempty"`
	Gate      *GateState    `json:"gate,omitempty"`
	ID        string        `json:"id"`
	Kind      ComponentKind `json:"kind"`
	Arr       Arr           `json:"arr,omitzero"`
	State     HealthState   `json:"state"`
	Reason    string        `json:"reason,omitzero"`
	Condition string        `json:"condition,omitzero"`
}

// GateState is an upstream gate's state: its health, why it is not ok, and
// until when, absent when nothing ends. Disable is why a key was turned off,
// and Status the HTTP status that turned it off or made it wait. Pool is
// AniList's rate-limit budget, on the anilist component only.
type GateState struct {
	Until   *time.Time  `json:"until,omitempty"`
	Pool    *GatePool   `json:"pool,omitempty"`
	Health  GateHealth  `json:"health"`
	Code    GateCode    `json:"code,omitzero"`
	Disable GateDisable `json:"disable,omitzero"`
	Status  SafeInt     `json:"status,omitzero"`
}

// GatePool is the figures an upstream last reported for its rate limit:
// the calls Remaining of Limit until Reset. Reported is false before its
// first answer, and the figures are then unknown.
type GatePool struct {
	Reset     *time.Time `json:"reset,omitempty"`
	Remaining Count      `json:"remaining"`
	Limit     Count      `json:"limit"`
	Reported  bool       `json:"reported"`
}

// HealthDetail is GET /api/health/{component}'s answer: the component and
// its kind's facts: the series an arr's last walk could not read, a Prowlarr
// scope's calls, the credentials, or what is wrong with the store or with how
// people reach the app.
type HealthDetail struct {
	Walk        *ArrWalkDetail     `json:"walk,omitempty"`
	Prowlarr    *ProwlarrDetail    `json:"prowlarr,omitempty"`
	Credentials *CredentialsDetail `json:"credentials,omitempty"`
	Access      *AccessDetail      `json:"access,omitempty"`
	Store       *StoreDetail       `json:"store,omitempty"`
	Component   Component          `json:"component"`
	Envelope
}

// ProwlarrDetail is one Prowlarr scope's calls, searches and title harvests
// alike: Failures and Successes count them since the process started. LastAt is
// when the last call was sent to the scope's present URL with its present key,
// LastClass its failure class (absent when it succeeded) and LastError its text
// with the key redacted; HarvestLatch is the latch the last harvest run that
// queried the scope so left on it.
type ProwlarrDetail struct {
	LastAt       *time.Time         `json:"last_at,omitempty"`
	LastClass    ProwlarrClass      `json:"last_class,omitzero"`
	LastError    string             `json:"last_error,omitzero"`
	HarvestLatch HarvestLatch       `json:"harvest_latch,omitzero"`
	Failures     []ProwlarrFailures `json:"failures"`
	LatencyMS    Millis             `json:"latency_ms"`
	Successes    Count              `json:"successes"`
}

// ProwlarrFailures counts a scope's failed calls of one class.
type ProwlarrFailures struct {
	Class ProwlarrClass `json:"class"`
	Count Count         `json:"count"`
}

// AccessDetail is what is wrong with how people and programs reach the app, the
// worst first. A refused entry of a list is named by its position from 0, never
// by its text.
type AccessDetail struct {
	Conditions []health.Condition `json:"conditions"`
}

// StoreDetail is what is wrong with the files of the store, their backups and the
// settings in them. id names the file.
type StoreDetail struct {
	Conditions []health.Condition `json:"conditions"`
}

// CredentialsDetail is the credentials component's facts: each outbound
// secret, and FeedRefused, the feed requests since the start that presented
// no known key, the last at FeedRefusedAt.
type CredentialsDetail struct {
	FeedRefusedAt *time.Time         `json:"feed_refused_at,omitempty"`
	Secrets       []CredentialSecret `json:"secrets"`
	FeedRefused   Count              `json:"feed_refused"`
}

// CredentialSecret is one outbound secret, named by its section of the settings
// and its name there, with its state and its gate's verdict, absent on a
// secret that is not set or that no gate binds. DisabledAt is when a key
// turned off was turned off, Disable why and Status the HTTP status that did
// it, which a waiting key has too; Until is when a waiting key is sent again;
// Upstream is the component whose gate gives the verdict. NotInUse marks a key of a
// Sonarr or Radarr that is turned off: its verdict stands and raises no problem.
type CredentialSecret struct {
	Until      *time.Time              `json:"until,omitempty"`
	DisabledAt *time.Time              `json:"disabled_at,omitempty"`
	Section    string                  `json:"section"`
	Secret     string                  `json:"secret"`
	State      settingsapi.SecretState `json:"state"`
	Upstream   string                  `json:"upstream,omitzero"`
	Verdict    KeyVerdict              `json:"verdict,omitzero"`
	Disable    GateDisable             `json:"disable,omitzero"`
	Status     SafeInt                 `json:"status,omitzero"`
	NotInUse   bool                    `json:"not_in_use,omitempty"`
}

// ArrWalkDetail is the series an arr's last walk could not fetch episodes
// for, each with its failure; UnreadMore counts those past the kept list.
type ArrWalkDetail struct {
	Unread     []UnreadSeries `json:"unread"`
	UnreadMore Count          `json:"unread_more"`
}

// UnreadSeries is one series a walk could not fetch episodes for.
type UnreadSeries struct {
	Failure *ArrFailure `json:"failure,omitempty"`
	ArrID   SafeInt     `json:"arr_id"`
}

// Releases is one page of GET /api/releases, newest first. Total counts
// the matching items the feed serves.
type Releases struct {
	httpwire.List[ReleaseItem]
	Envelope
}

// ReleaseItem is one feed item with each copy it is for.
type ReleaseItem struct {
	FirstSeen time.Time     `json:"first_seen"`
	Key       string        `json:"key"`
	Title     string        `json:"title"`
	Tracker   string        `json:"tracker"`
	Seadex    string        `json:"seadex,omitzero"`
	Copies    []ReleaseCopy `json:"copies"`
	Bytes     ByteSize      `json:"bytes,omitzero"`
	ALID      ALID          `json:"al_id,omitzero"`
}

// ReleaseCopy is one copy a feed item is for, with that arr's current grab
// record for the item. A copy the library does not hold has no ID.
type ReleaseCopy struct {
	Grab      *GrabRecord `json:"grab,omitempty"`
	Monitored *bool       `json:"monitored,omitempty"`
	ID        string      `json:"id,omitzero"`
	Arr       Arr         `json:"arr"`
	Title     string      `json:"title,omitzero"`
}

// Feed is GET /api/feed's answer: what the Torznab feed serves now, per
// scope. Generation is the publish that built it, 0 before the first.
type Feed struct {
	Scopes []FeedScope `json:"scopes"`
	Envelope
	Generation StoreSeq `json:"generation"`
}

// FeedScope is one Torznab scope: whether its Torznab URL is set and how
// many items it serves.
type FeedScope struct {
	Scope      string `json:"scope"`
	Served     Count  `json:"served"`
	Configured bool   `json:"configured"`
}

// FeedKeys is GET /api/feed/keys/all's answer. A key itself never crosses.
type FeedKeys struct {
	Keys []FeedKey `json:"keys"`
	Envelope
}

// FeedKey is one feed key's name, display prefix and suffix, and when it
// was created, last used and revoked.
type FeedKey struct {
	CreatedAt time.Time  `json:"created_at"`
	LastUsed  *time.Time `json:"last_used,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Suffix    string     `json:"suffix"`
	ID        FeedKeyID  `json:"id"`
}

// Tags is GET /api/tags/all's answer: how often SeaDex uses each tag now, most
// used first, with every tag the filters name.
type Tags struct {
	Tags []Tag `json:"tags"`
	Envelope
}

// Tag is one SeaDex tag. State is in_use, or not_in_seadex for a tag the
// filters name that no SeaDex release carries now.
type Tag struct {
	Tag   string   `json:"tag"`
	Label string   `json:"label"`
	State TagState `json:"state"`
	Count Count    `json:"count"`
}

// ArrTags is GET /api/arr-tags/all's answer: the union of the arrs' tag lists
// by label, as each arr's last walk returned them, sorted by label.
type ArrTags struct {
	Tags []ArrTag `json:"tags"`
	Envelope
}

// ArrTag is one tag label and the arrs that have it, Sonarr first. Labels
// compare case-insensitively, as the arr_tags filters apply them; the label
// is the first arr's spelling.
type ArrTag struct {
	Label string `json:"label"`
	Arrs  []Arr  `json:"arrs"`
}
