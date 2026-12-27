// Package healthstate owns the store's health namespace: each component's
// condition, its observed facts and its problem episodes, and the pure rule
// per component that maps facts to a state. Only this package writes
// health.conditions, health.observations and health.problems.
package healthstate

import (
	"fmt"
	"strings"

	"github.com/cplieger/seadex-scout/internal/degradation"
)

// State is a component's health state.
type State string

// The states.
const (
	OK            State = "ok"
	Degraded      State = "degraded"
	Failing       State = "failing"
	Unknown       State = "unknown"
	NotConfigured State = "not_configured"
)

// Problem reports whether s opens or holds a problem episode.
func (s State) Problem() bool { return s == Degraded || s == Failing }

// Kind is a component's kind, the first part of its id.
type Kind string

// The component kinds. A keyed kind has one component per arr or scope.
const (
	KindScout       Kind = "scout"
	KindSeaDex      Kind = "seadex"
	KindAniList     Kind = "anilist"
	KindMapping     Kind = "mapping"
	KindIndexer     Kind = "indexer"
	KindCredentials Kind = "credentials"
	KindStore       Kind = "store"
	KindArr         Kind = "arr"
	KindArrWatch    Kind = "arr_watch"
	KindProwlarr    Kind = "prowlarr"
)

func (k Kind) keyed() (keyed, known bool) {
	switch k {
	case KindScout, KindSeaDex, KindAniList, KindMapping, KindIndexer, KindCredentials, KindStore:
		return false, true
	case KindArr, KindArrWatch, KindProwlarr:
		return true, true
	default:
		return false, false
	}
}

// Upstream reports whether k's components are outbound upstreams, whose
// calls telemetry buckets under the component's id.
func (k Kind) Upstream() bool {
	switch k {
	case KindSeaDex, KindAniList, KindMapping, KindArr, KindProwlarr:
		return true
	default:
		return false
	}
}

// ComponentID is the one builder of a component id: the kind alone for a
// singleton kind, else the kind, ":" and its key ("arr_watch:sonarr").
func ComponentID(kind Kind, key string) string {
	if key == "" {
		return string(kind)
	}
	return string(kind) + ":" + key
}

// ParseComponentID splits id into its kind and key. The key is everything
// after the kind's ":", so a key may hold ":" itself.
func ParseComponentID(id string) (Kind, string, error) {
	name, key, hasKey := strings.Cut(id, ":")
	kind := Kind(name)
	keyed, known := kind.keyed()
	switch {
	case !known:
		return "", "", fmt.Errorf("healthstate: component id %q names no known kind", id)
	case keyed && (!hasKey || key == ""):
		return "", "", fmt.Errorf("healthstate: component id %q has no key for kind %s", id, kind)
	case !keyed && hasKey:
		return "", "", fmt.Errorf("healthstate: component id %q gives a key to singleton kind %s", id, kind)
	}
	return kind, key, nil
}

// Verdict is a rule's answer: the state, the reason code the screens word,
// and the lasting condition the state stands for, if any.
type Verdict struct {
	State     State
	Reason    string
	Condition degradation.Condition
}

// rank orders the states a problem episode can hold.
func (s State) rank() int {
	switch s {
	case Failing:
		return 2
	case Degraded:
		return 1
	default:
		return 0
	}
}

func worse(a, b State) State {
	if b.rank() > a.rank() {
		return b
	}
	return a
}
