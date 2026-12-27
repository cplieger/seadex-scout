package wire

import (
	"time"

	"github.com/cplieger/go/httpwire"
)

// Bootstrap is GET /api/v1/bootstrap's answer: what every page needs before
// its first read. DeadlineAt is when a missing pass turns the scan stalled;
// PublicOrigin is the saved public URL's origin, empty while none is set.
type Bootstrap struct {
	DeadlineAt   *time.Time      `json:"deadline_at,omitempty"`
	PublicOrigin string          `json:"public_origin"`
	LastSeen     LastSeen        `json:"last_seen"`
	Display      DisplaySettings `json:"display"`
	Envelope
}

// LastSeen is the owner's last-visit mark: the change sequence value it was
// set at and when. Both are zero before the first mark.
type LastSeen struct {
	At  *time.Time `json:"at,omitempty"`
	Seq StoreSeq   `json:"seq"`
}

// Activity is one page of GET /api/v1/activity, newest first. Totals is set
// only for since=mark.
type Activity struct {
	Totals *ActivityTotals `json:"totals,omitempty"`
	httpwire.List[ActivityRow]
	Envelope
}

// ActivityRow is one activity row: a finished run, a problem episode, a
// grab record or an arr's first history read, by Kind.
type ActivityRow struct {
	Run      *RunRow         `json:"run,omitempty"`
	Problem  *ProblemEpisode `json:"problem,omitempty"`
	Grab     *GrabRecord     `json:"grab,omitempty"`
	Backfill *GrabBackfill   `json:"backfill,omitempty"`
	Kind     ActivityKind    `json:"kind"`
	Seq      StoreSeq        `json:"seq"`
}

// GrabBackfill is an arr's first history read: the Count grabs it recorded,
// each listed only under entry=, written At, the earliest grabbed Oldest.
// TopID is the row's place among its seq's grab records, as the cursor
// names it.
type GrabBackfill struct {
	At     time.Time `json:"at"`
	Oldest time.Time `json:"oldest"`
	Arr    Arr       `json:"arr"`
	TopID  RowID     `json:"top_id"`
	Count  Count     `json:"count"`
}

// ActivityTotals counts the rows above the owner's mark.
type ActivityTotals struct {
	Grabs         Count `json:"grabs"`
	ProblemsOpen  Count `json:"problems_open"`
	ProblemsEnded Count `json:"problems_ended"`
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

// ProblemEpisode is one problem episode of a health component. Ended is
// absent while it is open; Failure is set on an arr's.
type ProblemEpisode struct {
	Started   time.Time   `json:"started"`
	Ended     *time.Time  `json:"ended,omitempty"`
	Failure   *ArrFailure `json:"failure,omitempty"`
	Component string      `json:"component"`
	Arr       Arr         `json:"arr,omitzero"`
	Reason    string      `json:"reason,omitzero"`
	Condition string      `json:"condition,omitzero"`
	Worst     HealthState `json:"worst"`
	ID        RowID       `json:"id"`
}

// Health is GET /api/v1/health's answer: every component of the current
// configuration, the notices that stand, and the executor's work.
type Health struct {
	Components []Component `json:"components"`
	Notices    []Notice    `json:"notices"`
	Work       Work        `json:"work"`
	Envelope
}

// Work is what the executor runs now, read from its memory: Running is
// absent while no pass runs, and Queued is in queue order.
type Work struct {
	Running *RunningPass `json:"running,omitempty"`
	Queued  []QueuedPass `json:"queued"`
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
// component's state. A store_restored notice carries the backup's time and
// the keys it brought back.
type Notice struct {
	At       *time.Time    `json:"at,omitempty"`
	BackupAt *time.Time    `json:"backup_at,omitempty"`
	Kind     NoticeKind    `json:"kind"`
	Keys     []RestoredKey `json:"keys,omitempty"`
}

// RestoredKey is a key a restored backup holds: its kind (api or feed),
// name and creation time.
type RestoredKey struct {
	CreatedAt time.Time `json:"created_at"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
}

// Component is one health component's state. ID is the string a client
// passes back to GET /api/v1/health/{component}. Episode is its open problem
// episode; Failure the arr failure behind an arr's state; Gate the state of
// the upstream gate its calls go through, read when the answer is built;
// Corrupt the tables holding a corrupt row, on the store component.
type Component struct {
	Since     *time.Time      `json:"since,omitempty"`
	Episode   *ProblemEpisode `json:"episode,omitempty"`
	Failure   *ArrFailure     `json:"failure,omitempty"`
	Gate      *GateState      `json:"gate,omitempty"`
	ID        string          `json:"id"`
	Kind      ComponentKind   `json:"kind"`
	Arr       Arr             `json:"arr,omitzero"`
	State     HealthState     `json:"state"`
	Reason    string          `json:"reason,omitzero"`
	Condition string          `json:"condition,omitzero"`
	Corrupt   []string        `json:"corrupt,omitempty"`
}

// GateState is an upstream gate's state: its health, why it is not ok, and
// until when, absent when nothing ends. Pool is AniList's rate-limit budget,
// on the anilist component only.
type GateState struct {
	Until  *time.Time `json:"until,omitempty"`
	Pool   *GatePool  `json:"pool,omitempty"`
	Health GateHealth `json:"health"`
	Code   GateCode   `json:"code,omitzero"`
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

// HealthDetail is GET /api/v1/health/{component}'s answer: the component, its
// problem episodes of the last 90 days newest first, an upstream's calls,
// and its kind's facts: the indexer listener's expected callers and pairs,
// the series an arr's last walk could not read, SeaDex's census facts, a
// Prowlarr scope's calls, or the credentials.
type HealthDetail struct {
	Calls       *UpstreamCalls     `json:"calls,omitempty"`
	Indexer     *IndexerDetail     `json:"indexer,omitempty"`
	Walk        *ArrWalkDetail     `json:"walk,omitempty"`
	SeaDex      *SeaDexDetail      `json:"seadex,omitempty"`
	Prowlarr    *ProwlarrDetail    `json:"prowlarr,omitempty"`
	Credentials *CredentialsDetail `json:"credentials,omitempty"`
	Component   Component          `json:"component"`
	Episodes    []ProblemEpisode   `json:"episodes"`
	Envelope
}

// ProwlarrDetail is one Prowlarr scope's calls since the process started,
// searches and title harvests alike. LastAt is when the last call was sent,
// LastClass its failure class (absent when it succeeded) and LastError its
// text with the key redacted; HarvestLatch is the latch the last harvest run
// that queried the scope left on it.
type ProwlarrDetail struct {
	LastAt       *time.Time         `json:"last_at,omitempty"`
	LastClass    ProwlarrClass      `json:"last_class,omitzero"`
	LastError    string             `json:"last_error,omitzero"`
	HarvestLatch HarvestLatch       `json:"harvest_latch,omitzero"`
	Failures     []ProwlarrFailures `json:"failures"`
	LatencyMS    Millis             `json:"latency_ms"`
	Successes    Count              `json:"successes"`
}

// UpstreamCalls is an upstream's calls per hour over the kept 14 days,
// oldest first, an hour with no call left out. Each bucket's Latency
// counts its attempts by LatencyBoundsMS, each count those at most its
// bound and above the one before, and one more count for the slower ones.
type UpstreamCalls struct {
	LatencyBoundsMS []Millis     `json:"latency_bounds_ms"`
	Buckets         []CallBucket `json:"buckets"`
}

// CallBucket is an upstream's calls in the hour starting at Hour: the
// calls, their tries, the retries after a first try, the waits a 429 asked
// for, the failed calls by class in class name order, and the tries'
// latency counts.
type CallBucket struct {
	Hour     time.Time      `json:"hour"`
	Failures []CallFailures `json:"failures"`
	Latency  []Count        `json:"latency"`
	Calls    Count          `json:"calls"`
	Attempts Count          `json:"attempts"`
	Retries  Count          `json:"retries"`
	Waits    Count          `json:"waits"`
}

// CallFailures counts an hour's failed calls of one class.
type CallFailures struct {
	Class CallFailure `json:"class"`
	Count Count       `json:"count"`
}

// ProwlarrFailures counts a scope's failed calls of one class.
type ProwlarrFailures struct {
	Class ProwlarrClass `json:"class"`
	Count Count         `json:"count"`
}

// CredentialsDetail is the credentials component's facts: each outbound
// secret, the feed requests of the last 24 hours that presented no known
// key, OutsideSignIn, the account last signed in from an address neither
// private nor loopback while the second factor is off, and
// AllowedHostsRefused, the positions counted from 1 of the
// SEADEX_SCOUT_ALLOWED_HOSTS entries start ignored, never their text.
type CredentialsDetail struct {
	OutsideSignIn       string             `json:"outside_sign_in,omitzero"`
	Secrets             []CredentialSecret `json:"secrets"`
	AllowedHostsRefused []Count            `json:"allowed_hosts_refused,omitempty"`
	FeedRejected24h     Count              `json:"feed_rejected_24h"`
}

// CredentialSecret is one outbound secret, named by the settings part and
// field path that set it, with its state and its gate's verdict, absent on a
// secret that is not set or that no gate binds. DisabledAt is when a key
// turned off was turned off; Until is when a waiting key is sent again;
// Upstream is the component whose gate gives the verdict.
type CredentialSecret struct {
	Until      *time.Time  `json:"until,omitempty"`
	DisabledAt *time.Time  `json:"disabled_at,omitempty"`
	Part       string      `json:"part"`
	Path       string      `json:"path"`
	State      SecretState `json:"state"`
	Upstream   string      `json:"upstream,omitzero"`
	Verdict    KeyVerdict  `json:"verdict,omitzero"`
}

// SeaDexDetail is the SeaDex component's catalogue facts: TagsDropped
// counts the least-used tags the stored tag census leaves out past its
// row limit.
type SeaDexDetail struct {
	TagsDropped Count `json:"tags_dropped"`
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

// IndexerDetail is the indexer listener's expected callers with each one's
// counted reads and read state, and every (feed key, class) pair it keeps
// with that pair's newest counted read and read-gap state.
type IndexerDetail struct {
	Callers []IndexerCaller `json:"callers"`
	Pairs   []IndexerPair   `json:"pairs"`
}

// IndexerPair is one kept (feed key, class) pair. Key is a stored key's id,
// or 0 for SEADEX_SCOUT_FEED_KEY's.
type IndexerPair struct {
	LastRead time.Time   `json:"last_read"`
	Class    string      `json:"class"`
	State    HealthState `json:"state"`
	Key      FeedKeyRef  `json:"key"`
}

// IndexerCaller is one expected caller. Its reads are absent before the
// first counted one. Key names the feed key it reads with: a stored key's
// id, or 0 for SEADEX_SCOUT_FEED_KEY's.
type IndexerCaller struct {
	FirstRead *time.Time `json:"first_read,omitempty"`
	LastRead  *time.Time `json:"last_read,omitempty"`
	Arr       Arr        `json:"arr"`
	Route     string     `json:"route"`
	State     string     `json:"state"`
	Key       FeedKeyRef `json:"key"`
}

// Releases is one page of GET /api/v1/releases, newest first. Total counts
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
	ID        string      `json:"id,omitzero"`
	Arr       Arr         `json:"arr"`
	Title     string      `json:"title,omitzero"`
	Monitored bool        `json:"monitored"`
}

// Feed is GET /api/v1/feed's answer: what the Torznab feed serves now, per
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

// FeedKeys is GET /api/v1/feed/keys's answer. A key itself never crosses.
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

// Tags is GET /api/v1/tags's answer: the SeaDex tag census, most used first,
// with every tag the filters name.
type Tags struct {
	Tags []Tag `json:"tags"`
	Envelope
}

// Tag is one SeaDex tag. State is in_use, no_longer_used or, for a tag the
// filters name that SeaDex has not listed, not_seen.
type Tag struct {
	FirstSeen *time.Time `json:"first_seen,omitempty"`
	GoneSince *time.Time `json:"gone_since,omitempty"`
	Tag       string     `json:"tag"`
	Label     string     `json:"label"`
	State     TagState   `json:"state"`
	Count     Count      `json:"count"`
}

// ArrTags is GET /api/v1/arr-tags's answer: the union of the arrs' tag lists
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
