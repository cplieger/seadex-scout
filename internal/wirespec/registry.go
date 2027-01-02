package wirespec

import (
	"reflect"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Union lets each case of Type, told apart by its Tag field, carry only the
// fields its case lists. Required names, per case, the listed fields that
// case always sends and never as null; the server must write each of them.
// Type's Cases method names the same cases.
type Union struct {
	Type     reflect.Type
	Cases    map[string][]string
	Required map[string][]string
	Tag      string
}

// Enums are the wire's string enums, each listing its members in Values.
func Enums() []reflect.Type {
	return []reflect.Type{
		reflect.TypeFor[wire.Verdict](),
		reflect.TypeFor[wire.Action](),
		reflect.TypeFor[wire.Scope](),
		reflect.TypeFor[wire.CopyShape](),
		reflect.TypeFor[wire.Arr](),
		reflect.TypeFor[wire.Numbering](),
		reflect.TypeFor[wire.MatchedBy](),
		reflect.TypeFor[wire.LastChange](),
		reflect.TypeFor[wire.HiddenReason](),
		reflect.TypeFor[wire.PlaceCause](),
		reflect.TypeFor[wire.ReleaseNote](),
		reflect.TypeFor[wire.FeedWithheld](),
		reflect.TypeFor[wire.HealthState](),
		reflect.TypeFor[wire.ComponentKind](),
		reflect.TypeFor[wire.PassKind](),
		reflect.TypeFor[wire.RunOutcome](),
		reflect.TypeFor[wire.PassPhase](),
		reflect.TypeFor[wire.StartKind](),
		reflect.TypeFor[wire.CancelState](),
		reflect.TypeFor[wire.DismissalOutcome](),
		reflect.TypeFor[wire.GrabSource](),
		reflect.TypeFor[wire.GrabState](),
		reflect.TypeFor[wire.OpenCheck](),
		reflect.TypeFor[wire.ActivityKind](),
		reflect.TypeFor[wire.TagState](),
		reflect.TypeFor[wire.NoticeKind](),
		reflect.TypeFor[accesswire.LogOrder](),
		reflect.TypeFor[settingsapi.SecretState](),
		reflect.TypeFor[settingsapi.Effect](),
		reflect.TypeFor[backupapi.Why](),
		reflect.TypeFor[backupapi.Refused](),
		reflect.TypeFor[backupapi.Outcome](),
		reflect.TypeFor[backupapi.Condition](),
		reflect.TypeFor[backupapi.Trouble](),
		reflect.TypeFor[backupapi.Replacer](),
		reflect.TypeFor[settings.LogLevel](),
		reflect.TypeFor[settings.LogFormat](),
		reflect.TypeFor[settings.Column](),
		reflect.TypeFor[settings.Surface](),
		reflect.TypeFor[wire.ProwlarrClass](),
		reflect.TypeFor[wire.HarvestLatch](),
		reflect.TypeFor[wire.ArrFailureCode](),
		reflect.TypeFor[wire.UnreachableCause](),
		reflect.TypeFor[wire.CallCause](),
		reflect.TypeFor[wire.ArrFailureReason](),
		reflect.TypeFor[wire.GateHealth](),
		reflect.TypeFor[wire.GateCode](),
		reflect.TypeFor[wire.KeyVerdict](),
		reflect.TypeFor[wire.GateDisable](),
		reflect.TypeFor[health.Level](),
		reflect.TypeFor[health.FactKind](),
		reflect.TypeFor[status.ConditionCode](),
		reflect.TypeFor[wire.SinceMark](),
		reflect.TypeFor[wire.ActivityFilter](),
		reflect.TypeFor[wire.ReleaseStatus](),
		reflect.TypeFor[wire.TrackerFilter](),
		reflect.TypeFor[wire.LibraryFilter](),
		reflect.TypeFor[wire.SeaDexFilter](),
		reflect.TypeFor[wire.NeedFilter](),
		reflect.TypeFor[wire.SeenFilter](),
		reflect.TypeFor[wire.Flag](),
		reflect.TypeFor[wire.Only](),
		reflect.TypeFor[wire.LibrarySort](),
		reflect.TypeFor[wire.ExportFormat](),
		reflect.TypeFor[wire.ConnectionOutcome](),
		reflect.TypeFor[wire.ConnectionReason](),
		reflect.TypeFor[wire.ArrAPI](),
	}
}

// Unions are the wire's tagged unions.
func Unions() []Union {
	return []Union{arrFailureUnion(), copyCheckedUnion(), connectionCheckUnion()}
}

// connectionCheckUnion lets each connection test outcome carry only its own
// fields.
func connectionCheckUnion() Union {
	const version, api, reason, failure = "version", "api", "reason", "failure"
	return Union{
		Type: reflect.TypeFor[wire.ConnectionCheck](),
		Tag:  "outcome",
		Cases: map[string][]string{
			string(wire.ConnectionConnected): {"arr", version, api, "anime_ids", "items", "list_failure"},
			string(wire.ConnectionFailed):    {"arr", reason, failure},
		},
		Required: map[string][]string{
			string(wire.ConnectionConnected): {version, api},
			string(wire.ConnectionFailed):    {failure},
		},
	}
}

// copyCheckedUnion lets each entry open check answer carry only its own
// fields.
func copyCheckedUnion() Union {
	const arr, failure = "arr", "failure"
	return Union{
		Type: reflect.TypeFor[wire.CopyChecked](),
		Tag:  "answer",
		Cases: map[string][]string{
			string(wire.CheckSame):    {arr},
			string(wire.CheckUpdated): {arr, "item"},
			string(wire.CheckGone):    {arr},
			string(wire.CheckError):   {arr, failure},
		},
		Required: map[string][]string{
			string(wire.CheckError): {failure},
		},
	}
}

// arrFailureUnion lets each arr failure class carry only its own fields.
func arrFailureUnion() Union {
	const detail, sentence, httpStatus = "detail", "sentence", "status"
	return Union{
		Type: reflect.TypeFor[wire.ArrFailure](),
		Tag:  "code",
		Cases: map[string][]string{
			string(wire.ArrChanged):        {},
			string(wire.ArrUnsupported):    {"reason", "app", "version", "current"},
			string(wire.ArrUnauthorized):   {httpStatus, detail, sentence},
			string(wire.ArrStatus):         {httpStatus, "transient", detail, sentence},
			string(wire.ArrBadAnswer):      {sentence},
			string(wire.ArrTimeout):        {"deadline_ms", sentence},
			string(wire.ArrUnreachable):    {"cause", detail, sentence},
			string(wire.ArrEpisodesFailed): {"failed", "kept"},
			string(wire.ArrNotSent):        {"reason", "until"},
		},
	}
}
