package passes

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// The phases a pass names between the executor's.
const (
	PhaseProbing           Phase = "probing"
	PhaseWalkingSonarr     Phase = "walking_sonarr"
	PhaseWalkingRadarr     Phase = "walking_radarr"
	PhaseCheckingMapping   Phase = "checking_mapping"
	PhaseFetchingCatalogue Phase = "fetching_catalogue"
	PhaseFetchingWindow    Phase = "fetching_window"
	PhaseFetchingEntries   Phase = "fetching_entries"
	PhaseReadingItems      Phase = "reading_items"
	PhaseBuildingFeed      Phase = "building_feed"
	PhaseAdvancingFeed     Phase = "advancing_feed"
	PhaseMatching          Phase = "matching"
)

// allPhases is every phase in one order, each pipeline's list a subsequence
// of it, so durations listed in this order are in the order a pass ran.
var allPhases = []Phase{
	PhaseQueued, PhaseStarted, PhaseProbing, PhaseWalkingSonarr, PhaseWalkingRadarr, PhaseCheckingMapping,
	PhaseFetchingCatalogue, PhaseFetchingWindow, PhaseFetchingEntries, PhaseReadingItems, PhaseBuildingFeed,
	PhaseAdvancingFeed, PhaseMatching, PhasePublishing,
}

// Phases answers every phase a run row can name, in the order of a pass.
func Phases() []Phase { return slices.Clone(allPhases) }

// Pipeline is the list of steps a pass follows. A run's step counts in the
// pipeline the scout follows, which can differ from the request's kind: a
// quick request runs a full check until one has published.
type Pipeline string

// The pipelines.
const (
	PipelineFull       Pipeline = "full"
	PipelineQuick      Pipeline = "quick"
	PipelineReevaluate Pipeline = "reevaluate"
	PipelineEntry      Pipeline = "entry"
)

var pipelinePhases = map[Pipeline][]Phase{
	PipelineFull: {
		PhaseStarted, PhaseWalkingSonarr, PhaseWalkingRadarr, PhaseCheckingMapping, PhaseFetchingCatalogue,
		PhaseBuildingFeed, PhaseMatching, PhasePublishing,
	},
	PipelineQuick: {
		PhaseProbing, PhaseCheckingMapping, PhaseFetchingWindow, PhaseAdvancingFeed, PhaseMatching, PhasePublishing,
	},
	PipelineReevaluate: {PhaseStarted, PhasePublishing},
	PipelineEntry:      {PhaseStarted, PhaseFetchingEntries, PhaseReadingItems, PhaseMatching, PhasePublishing},
}

// Phases answers p's steps in order.
func (p Pipeline) Phases() []Phase { return slices.Clone(pipelinePhases[p]) }

// step is phase's place in p: zero N for a phase outside it, and the zero
// Step for no pipeline.
func (p Pipeline) step(phase Phase) Step {
	list := pipelinePhases[p]
	if len(list) == 0 {
		return Step{}
	}
	return Step{N: slices.Index(list, phase) + 1, Of: len(list)}
}

// Step is a run's place in its pipeline: step N of Of. N is 0 at a phase
// outside the pipeline, and Of is 0 for a pass that follows none.
type Step struct {
	N  int
	Of int
}

// PhaseDuration is the time a run spent in one phase.
type PhaseDuration struct {
	Phase    Phase
	Duration time.Duration
}

// PhaseDurations answers the run's durations in the order of Phases; a
// phase Phases does not hold comes last, by name.
func (f *Finish) PhaseDurations() []PhaseDuration {
	if len(f.Durations) == 0 {
		return nil
	}
	rank := func(p Phase) int {
		if i := slices.Index(allPhases, p); i >= 0 {
			return i
		}
		return len(allPhases)
	}
	phases := slices.SortedFunc(maps.Keys(f.Durations), func(a, b Phase) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b))
	})
	out := make([]PhaseDuration, len(phases))
	for i, p := range phases {
		out[i] = PhaseDuration{Phase: p, Duration: f.Durations[p]}
	}
	return out
}
