package wire

import "reflect"

// IndexerCheck answers a test of the indexer's settings: a check of each address
// that was sent.
type IndexerCheck struct {
	Checks []TrackerCheck `json:"checks"`
}

// TrackerCheck is one of them: Class and Call say why it failed, and Status is the HTTP
// status Prowlarr answered, where there was one.
type TrackerCheck struct {
	Call    *CallFailure      `json:"call,omitempty"`
	Tracker TrackerFilter     `json:"tracker"`
	Outcome ConnectionOutcome `json:"outcome"`
	Class   ProwlarrClass     `json:"class,omitzero"`
	Status  SafeInt           `json:"status,omitzero"`
}

// ConnectionCheck is one arr's connection test, a union on Outcome. A
// connected arr carries what its detection read (Sonarr's AnimeIDs
// feature included) and its item list's count or failure; a failed one
// carries the detection's failure with the reason arrapi's check named, and
// its list did not run.
type ConnectionCheck struct {
	Failure     *ArrFailure       `json:"failure,omitempty"`
	ListFailure *ArrFailure       `json:"list_failure,omitempty"`
	Items       *Count            `json:"items,omitempty"`
	Outcome     ConnectionOutcome `json:"outcome"`
	Arr         Arr               `json:"arr"`
	Version     string            `json:"version,omitzero"`
	API         ArrAPI            `json:"api,omitzero"`
	Reason      ConnectionReason  `json:"reason,omitzero"`
	AnimeIDs    bool              `json:"anime_ids,omitzero"`
}

// The members each ConnectionCheck outcome carries besides its outcome.
type (
	connectedCase struct {
		ListFailure *ArrFailure `json:"list_failure,omitempty"`
		Items       *Count      `json:"items,omitempty"`
		Arr         Arr         `json:"arr"`
		Version     string      `json:"version"`
		API         ArrAPI      `json:"api"`
		AnimeIDs    bool        `json:"anime_ids,omitzero"`
	}
	connectionFailedCase struct {
		Arr     Arr              `json:"arr"`
		Reason  ConnectionReason `json:"reason,omitzero"`
		Failure ArrFailure       `json:"failure"`
	}
)

// Cases names each ConnectionCheck outcome's members, keyed by outcome.
func (ConnectionCheck) Cases() (tag string, cases map[string]reflect.Type) {
	return "outcome", map[string]reflect.Type{
		string(ConnectionConnected): reflect.TypeFor[connectedCase](),
		string(ConnectionFailed):    reflect.TypeFor[connectionFailedCase](),
	}
}

// ConnectionOutcome is a connection test's outcome: connected once the
// arr's detection passed, failed otherwise.
type ConnectionOutcome string

// ConnectionOutcome values.
const (
	ConnectionConnected ConnectionOutcome = "connected"
	ConnectionFailed    ConnectionOutcome = "failed"
)

// Values lists the ConnectionOutcome members in wire order.
func (ConnectionOutcome) Values() []string {
	return []string{string(ConnectionConnected), string(ConnectionFailed)}
}

// ConnectionReason is what a failed connection test names to fix, arrapi's
// check reason: the API key; the URL's base path, which answered 404; the
// URL, wrong or unreachable; an address answering as another application;
// an arr arrapi cannot read; something that is not the arr's API; or the
// server or a proxy in front of it failing.
type ConnectionReason string

// ConnectionReason values.
const (
	ConnectionKey         ConnectionReason = "key"
	ConnectionBasePath    ConnectionReason = "base_path"
	ConnectionURL         ConnectionReason = "url"
	ConnectionWrongApp    ConnectionReason = "wrong_app"
	ConnectionUnsupported ConnectionReason = "unsupported"
	ConnectionNotArrAPI   ConnectionReason = "not_arr_api"
	ConnectionServer      ConnectionReason = "server"
)

// Values lists the ConnectionReason members in wire order.
func (ConnectionReason) Values() []string {
	return []string{
		string(ConnectionKey), string(ConnectionBasePath), string(ConnectionURL), string(ConnectionWrongApp),
		string(ConnectionUnsupported), string(ConnectionNotArrAPI), string(ConnectionServer),
	}
}

// ArrAPI is the API generation an arr answers on: v3 for Sonarr 4 and
// Radarr, v5 for Sonarr 5.
type ArrAPI string

// ArrAPI values.
const (
	ArrAPIv3 ArrAPI = "v3"
	ArrAPIv5 ArrAPI = "v5"
)

// Values lists the ArrAPI members in wire order.
func (ArrAPI) Values() []string { return []string{string(ArrAPIv3), string(ArrAPIv5)} }
