package main

import (
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestChangeLinesNameTheirActor pins the actor on the composed
// daemon's writers: the executor's passes, whoever started them, the
// owner's session and an API key by its name.
func TestChangeLinesNameTheirActor(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, _, _, keys := triageFixture(t, p)

	t.Run("a pass the owner started writes as scout under its run", func(t *testing.T) {
		p.runComposedExecutor(t)
		owner := p.ownerSession(t, time.Now())
		started := p.startPass(t, owner, wire.StartReconcile)
		p.awaitFinished(t, uint64(started.PassID))
		// The row is readable before its write returns and logs the line.
		p.awaitReleased(t)
		run := strconv.FormatUint(uint64(started.PassID), 10)
		i := slices.Index(rec.AttrValuesExact("scan.pass.finished", "run_id"), run)
		if i < 0 {
			t.Fatalf("pass finished run_id = %q, want one naming run %s", rec.AttrValuesExact("scan.pass.finished", "run_id"), run)
		}
		if got := rec.AttrValuesExact("scan.pass.finished", "actor"); len(got) <= i || got[i] != "scout" {
			t.Errorf("pass finished actors = %q, want scout on run %s's line", got, run)
		}
	})
	t.Run("the owner's session writes under their name", func(t *testing.T) {
		owner := p.ownerSession(t, time.Now())
		if w := p.dismiss(t, owner, finding, keys[finding]); w.Code != http.StatusOK {
			t.Fatalf("PUT = %d %s", w.Code, w.Body)
		}
		if got, _ := rec.AttrValueExact("finding.copy.dismissed", "actor"); got != harnessOwner {
			t.Errorf("dismissed actor = %q, want %s", got, harnessOwner)
		}
	})
	t.Run("an API key writes under its name and its owner's", func(t *testing.T) {
		key := p.ownerKey(t, working...)
		if w := p.call(t, key, http.MethodPost, dismissalPath(finding)+"/restore", nil); w.Code != http.StatusNoContent {
			t.Fatalf("DELETE = %d %s", w.Code, w.Body)
		}
		if got, _ := rec.AttrValueExact("finding.copy.shown_again", "actor"); got != "script ("+harnessOwner+")" {
			t.Errorf("shown again actor = %q, want the key's name and its owner's", got)
		}
	})
}
