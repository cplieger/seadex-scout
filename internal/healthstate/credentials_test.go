package healthstate_test

import (
	"slices"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
)

// commits counts the commits that touched a row other than meta.store's,
// which the first transaction that ever commits writes.
type commits struct{ n int }

func (c *commits) options() store.Options {
	return store.Options{OnCommit: func(ch bolttable.Change) {
		if slices.ContainsFunc(ch.Subjects, func(s bolttable.Subject) bool { return len(s) == 0 || s[0] != store.MetaStore.Prefix }) {
			c.n++
		}
	}}
}

func (f *fixture) credentialsDetail(t *testing.T) healthstate.CredentialsDetail {
	t.Helper()
	var d healthstate.CredentialsDetail
	f.read(t, func(r *bolttable.ReadTx) error {
		var err error
		d, err = f.h.CredentialsDetail(r)
		return err
	})
	return d
}

func TestCredentialsInbound(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC)

	t.Run("rejected feed requests turn credentials degraded", func(t *testing.T) {
		f := openStore(t, store.Options{})
		var v healthstate.Verdict
		f.write(t, func(tx *store.Tx) error {
			var err error
			v, err = f.h.ObserveFeedRejections(tx, 2, t0)
			return err
		})
		if v.State != healthstate.Degraded || v.Reason != "feed_key_rejected" {
			t.Errorf("verdict = %+v, want degraded feed_key_rejected", v)
		}
		if d := f.credentialsDetail(t); d.FeedRejected24h != 2 {
			t.Errorf("feed rejections = %d, want 2", d.FeedRejected24h)
		}
		f.write(t, func(tx *store.Tx) error {
			var err error
			v, err = f.h.ObserveFeedRejections(tx, 0, t0.Add(25*time.Hour))
			return err
		})
		if v.State != healthstate.OK {
			t.Errorf("verdict once the 24 hours hold none = %+v, want ok", v)
		}
	})
}

func TestObserveProwlarr(t *testing.T) {
	t0 := time.Date(2026, 11, 14, 14, 0, 0, 0, time.UTC)
	nyaa := healthstate.ComponentID(healthstate.KindProwlarr, "nyaa")
	observe := func(t *testing.T, f *fixture, scope string, facts healthstate.ProwlarrFacts, now time.Time) healthstate.Verdict {
		t.Helper()
		var v healthstate.Verdict
		f.write(t, func(tx *store.Tx) error {
			var err error
			v, err = f.h.ObserveProwlarr(tx, scope, &facts, now)
			return err
		})
		return v
	}
	stored := func(t *testing.T, f *fixture, scope string) healthstate.ProwlarrFacts {
		t.Helper()
		var out healthstate.ProwlarrFacts
		f.read(t, func(r *bolttable.ReadTx) error {
			var err error
			out, err = f.h.ProwlarrFacts(r, scope)
			return err
		})
		return out
	}
	rejected := healthstate.ProwlarrFacts{
		LastAt: t0, Failures: map[string]int{"credentials": 2}, LastClass: "credentials",
		LastError: "401 Unauthorized", Latency: 120 * time.Millisecond, Configured: true, Observed: true,
	}

	t.Run("a refused key is a failed request and its facts are stored", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if v := observe(t, f, "nyaa", rejected, t0); v.State != healthstate.Degraded || v.Reason != "request_failed" {
			t.Errorf("verdict = %+v, want degraded request_failed: the key's own state is its gate's", v)
		}
		got := stored(t, f, "nyaa")
		if !got.LastAt.Equal(t0) || got.LastClass != "credentials" || got.LastError != "401 Unauthorized" ||
			got.Failures["credentials"] != 2 || got.Latency != 120*time.Millisecond || !got.Observed || !got.Configured {
			t.Errorf("stored facts = %+v, want %+v", got, rejected)
		}
	})

	t.Run("a transient failure is degraded, then ok after a good call", func(t *testing.T) {
		f := openStore(t, store.Options{})
		failed := healthstate.ProwlarrFacts{LastAt: t0, Failures: map[string]int{"unavailable": 1}, LastClass: "unavailable", Configured: true, Observed: true}
		if v := observe(t, f, "nyaa", failed, t0); v.State != healthstate.Degraded || v.Reason != "request_failed" {
			t.Errorf("verdict = %+v, want degraded request_failed", v)
		}
		good := failed
		good.LastClass, good.Successes, good.LastAt = "", 1, t0.Add(time.Hour)
		if v := observe(t, f, "nyaa", good, t0.Add(time.Hour)); v.State != healthstate.OK {
			t.Errorf("verdict = %+v, want ok", v)
		}
		if eps := f.episodes(t, nyaa); len(eps) != 1 || eps[0].Ended.IsZero() {
			t.Errorf("episodes = %+v, want one ended", eps)
		}
	})

	t.Run("unchanged facts write no row", func(t *testing.T) {
		var c commits
		f := openStore(t, c.options())
		observe(t, f, "nyaa", rejected, t0)
		before := c.n
		observe(t, f, "nyaa", rejected, t0.Add(time.Hour))
		if c.n != before {
			t.Errorf("unchanged facts committed %d writes, want none", c.n-before)
		}
	})

	t.Run("a scope with no passkey is not configured", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if v := observe(t, f, "ab", healthstate.ProwlarrFacts{}, t0); v.State != healthstate.NotConfigured {
			t.Errorf("verdict = %+v, want not configured", v)
		}
	})

	t.Run("a harvest latch is degraded", func(t *testing.T) {
		f := openStore(t, store.Options{})
		latched := healthstate.ProwlarrFacts{LastAt: t0, Successes: 3, HarvestLatch: "malformed", Configured: true, Observed: true}
		if v := observe(t, f, "nyaa", latched, t0); v.State != healthstate.Degraded || v.Reason != "harvest_latched" {
			t.Errorf("verdict = %+v, want degraded harvest_latched", v)
		}
		if got := stored(t, f, "nyaa"); got.HarvestLatch != "malformed" {
			t.Errorf("stored latch = %q, want malformed", got.HarvestLatch)
		}
	})
}

// observeSecondFactor is a Security save storing off as the switch.
func (f *fixture) observeSecondFactor(t *testing.T, off bool, now time.Time) healthstate.Verdict {
	t.Helper()
	f.secondFactorOff = off
	var v healthstate.Verdict
	f.write(t, func(tx *store.Tx) error {
		var err error
		v, err = f.h.ObserveSecondFactor(tx, now)
		return err
	})
	return v
}

func (f *fixture) observeOutsideSignIn(t *testing.T, username string, now time.Time) healthstate.Verdict {
	t.Helper()
	var v healthstate.Verdict
	f.write(t, func(tx *store.Tx) error {
		var err error
		v, err = f.h.ObserveOutsideSignIn(tx, username, now)
		return err
	})
	return v
}

func TestCredentialsSecondFactor(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)

	t.Run("the switch off is degraded and on again is ok", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if v := f.observeSecondFactor(t, true, t0); v.State != healthstate.Degraded || v.Reason != "second_factor_off" {
			t.Errorf("verdict off = %+v, want degraded second_factor_off", v)
		}
		if v := f.observeSecondFactor(t, false, t0.Add(time.Minute)); v.State != healthstate.OK {
			t.Errorf("verdict on = %+v, want ok", v)
		}
	})

	t.Run("an outside sign-in while off names the account until the switch is on", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.observeSecondFactor(t, true, t0)
		if v := f.observeOutsideSignIn(t, "owner", t0.Add(time.Minute)); v.State != healthstate.Degraded || v.Reason != "second_factor_off_public" {
			t.Errorf("verdict = %+v, want degraded second_factor_off_public", v)
		}
		if d := f.credentialsDetail(t); d.OutsideSignIn != "owner" {
			t.Errorf("detail = %+v, want owner's outside sign-in", d)
		}
		f.observeSecondFactor(t, true, t0.Add(2*time.Minute))
		if d := f.credentialsDetail(t); d.OutsideSignIn != "owner" {
			t.Errorf("a repeated off cleared the outside sign-in: %+v", d)
		}
		if v := f.observeSecondFactor(t, false, t0.Add(3*time.Minute)); v.State != healthstate.OK {
			t.Errorf("verdict after the switch is on = %+v, want ok", v)
		}
		if d := f.credentialsDetail(t); d.OutsideSignIn != "" {
			t.Errorf("detail after the switch is on = %+v, want no outside sign-in", d)
		}
	})

	t.Run("an outside sign-in while on records nothing", func(t *testing.T) {
		f := openStore(t, store.Options{})
		if v := f.observeOutsideSignIn(t, "owner", t0); v.State != healthstate.OK {
			t.Errorf("verdict = %+v, want ok", v)
		}
		if d := f.credentialsDetail(t); d.OutsideSignIn != "" {
			t.Errorf("outside sign-in = %q while the switch is on, want none", d.OutsideSignIn)
		}
	})

	t.Run("every observation reads the switch the part holds", func(t *testing.T) {
		f := openStore(t, store.Options{})
		f.secondFactorOff = true
		f.write(t, func(tx *store.Tx) error {
			v, err := f.h.ObserveFeedRejections(tx, 0, t0)
			if v.State != healthstate.Degraded || v.Reason != "second_factor_off" {
				t.Errorf("feed observation with the part off = %+v, want degraded second_factor_off", v)
			}
			return err
		})
		if v := f.observeOutsideSignIn(t, "owner", t0.Add(time.Minute)); v.Reason != "second_factor_off_public" {
			t.Errorf("outside sign-in with the part off = %+v, want degraded second_factor_off_public", v)
		}
		f.secondFactorOff = false
		f.write(t, func(tx *store.Tx) error {
			v, err := f.h.ObserveSecondFactor(tx, t0.Add(2*time.Minute))
			if v.State != healthstate.OK {
				t.Errorf("observation with the part on = %+v, want ok", v)
			}
			return err
		})
		if d := f.credentialsDetail(t); d.OutsideSignIn != "" {
			t.Errorf("outside sign-in = %q once the part is on, want none", d.OutsideSignIn)
		}
	})
}
