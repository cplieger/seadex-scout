package healthstate_test

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The words of an arr_episodes_failed failure state its two counts, so the
// stored condition keeps them and new counts are a change of class.
func TestEpisodeBudgetCountsAreStored(t *testing.T) {
	budget := arrwalk.ArrFailure{Code: arrwalk.FailureEpisodesFailed, Failed: 5, Kept: 40}
	f := openStore(t, store.Options{})
	f.observeArr(t, "sonarr", walkFailed, budget, t0)
	if c, _ := f.condition(t, sonarrWalk); c.Failure != budget {
		t.Errorf("condition failure = %+v, want %+v", c.Failure, budget)
	}
	if e := f.episodes(t, sonarrWalk); len(e) != 1 || e[0].Failure != budget {
		t.Errorf("episodes = %+v, want one with %+v", e, budget)
	}

	recount := arrwalk.ArrFailure{Code: arrwalk.FailureEpisodesFailed, Failed: 5, Kept: 41}
	f.observeArr(t, "sonarr", walkFailed, recount, t0.Add(time.Hour))
	if c, _ := f.condition(t, sonarrWalk); c.Failure != recount || !c.Since.Equal(t0) {
		t.Errorf("condition = %+v, want %+v since %v", c, recount, t0)
	}
	if e := f.episodes(t, sonarrWalk); len(e) != 1 || e[0].Failure != budget {
		t.Errorf("episodes = %+v, want one keeping the counts it opened with", e)
	}
}
