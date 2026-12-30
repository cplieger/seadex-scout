package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/wire"
)

var pathField = regexp.MustCompile(`\{[^}]+\}`)

// TestArrMessageSecretsNeverLeave fails Sonarr's series list with a 500
// whose message quotes a tracker URL carrying a passkey: the stored
// condition keeps the message through the arr text rule, the URL cut to its
// host, and GET /api/health answers it the same way, the passkey nowhere.
func TestArrMessageSecretsNeverLeave(t *testing.T) {
	t.Parallel()
	const passkey = "pk-5e1d07a9"
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{entries: map[int]int64{1: gib}, copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}}}
	f.serve(t, up, p.clock.now())
	up.failSonarrList(http.StatusInternalServerError, "Indexer failed: https://tracker.example/rss/"+passkey+"/feed")
	p.runExecuted(t, passes.KindFull)

	stored := p.condition(t, healthstate.ComponentID(healthstate.KindArr, "sonarr"))
	if want := "Indexer failed: https://tracker.example…"; stored.Failure.Detail != want {
		t.Fatalf("stored sonarr failure detail = %q, want %q", stored.Failure.Detail, want)
	}

	h := apiHealth(t, p.c.reads)
	answer, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(answer), passkey) {
		t.Errorf("GET /api/health carries the passkey: %s", answer)
	}
	var detail string
	for _, c := range h.Components {
		if c.Kind == wire.ComponentArr && c.Arr == wire.ArrSonarr && c.Failure != nil {
			detail = c.Failure.Detail
		}
	}
	if want := "Indexer failed: https://tracker.example…"; detail != want {
		t.Errorf("GET /api/health's sonarr failure detail = %q, want %q", detail, want)
	}
}
