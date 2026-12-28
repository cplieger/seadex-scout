package healthstate_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// credentials is the credentials component's verdict at now, after observe
// wrote it.
func (f *fixture) credentials(t *testing.T, now time.Time, observe func(tx *store.Tx) error) healthstate.Verdict {
	t.Helper()
	storetest.Write(t, f.st, observe)
	c, _ := f.condition(t, healthstate.ComponentID(healthstate.KindCredentials, ""), now)
	return c.Verdict
}

func (f *fixture) feedRefusals(t *testing.T, refused bool, now time.Time) healthstate.Verdict {
	t.Helper()
	return f.credentials(t, now, func(tx *store.Tx) error { return f.h.ObserveFeedRefusals(tx, refused, now) })
}

// secondFactor is a Security save storing off as the switch.
func (f *fixture) secondFactor(t *testing.T, off bool, now time.Time) healthstate.Verdict {
	t.Helper()
	f.secondFactorOff = off
	return f.credentials(t, now, func(tx *store.Tx) error { return f.h.ObserveSecondFactor(tx, now) })
}

func (f *fixture) signInOutside(t *testing.T, username string, now time.Time) healthstate.Verdict {
	t.Helper()
	return f.credentials(t, now, func(tx *store.Tx) error { return f.h.ObserveOutsideSignIn(tx, username, now) })
}

func (f *fixture) wantOutsideSignIn(t *testing.T, want string) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) error {
		got, err := f.h.OutsideSignIn(r)
		if got != want {
			t.Errorf("outside sign-in = %q, want %q", got, want)
		}
		return err
	})
}

func TestCredentialsInbound(t *testing.T) {
	f := openStore(t)
	if got := f.feedRefusals(t, true, t0); got != v(healthstate.Degraded, "feed_key_rejected") {
		t.Errorf("verdict = %+v, want degraded feed_key_rejected", got)
	}
	if got := f.feedRefusals(t, false, t0.Add(25*time.Hour)); got.State != healthstate.OK {
		t.Errorf("verdict once the 24 hours hold none = %+v, want ok", got)
	}
}

func TestCredentialsSecondFactor(t *testing.T) {
	t.Run("the switch off is degraded and on again is ok", func(t *testing.T) {
		f := openStore(t)
		if got := f.secondFactor(t, true, t0); got != v(healthstate.Degraded, "second_factor_off") {
			t.Errorf("verdict off = %+v, want degraded second_factor_off", got)
		}
		if got := f.secondFactor(t, false, t0.Add(time.Minute)); got.State != healthstate.OK {
			t.Errorf("verdict on = %+v, want ok", got)
		}
	})

	t.Run("an outside sign-in while off names the account until the switch is on", func(t *testing.T) {
		f := openStore(t)
		f.secondFactor(t, true, t0)
		if got := f.signInOutside(t, "owner", t0.Add(time.Minute)); got != v(healthstate.Degraded, "second_factor_off_public") {
			t.Errorf("verdict = %+v, want degraded second_factor_off_public", got)
		}
		f.wantOutsideSignIn(t, "owner")
		f.secondFactor(t, true, t0.Add(2*time.Minute))
		f.wantOutsideSignIn(t, "owner")
		if got := f.secondFactor(t, false, t0.Add(3*time.Minute)); got.State != healthstate.OK {
			t.Errorf("verdict after the switch is on = %+v, want ok", got)
		}
		f.wantOutsideSignIn(t, "")
	})

	t.Run("an outside sign-in while on records nothing", func(t *testing.T) {
		f := openStore(t)
		if got := f.signInOutside(t, "owner", t0); got.State != healthstate.OK {
			t.Errorf("verdict = %+v, want ok", got)
		}
		f.wantOutsideSignIn(t, "")
	})

	t.Run("every observation reads the switch the part holds", func(t *testing.T) {
		f := openStore(t)
		f.secondFactorOff = true
		if got := f.feedRefusals(t, false, t0); got != v(healthstate.Degraded, "second_factor_off") {
			t.Errorf("feed observation with the part off = %+v, want degraded second_factor_off", got)
		}
		if got := f.signInOutside(t, "owner", t0.Add(time.Minute)); got.Reason != "second_factor_off_public" {
			t.Errorf("outside sign-in with the part off = %+v, want degraded second_factor_off_public", got)
		}
		if got := f.secondFactor(t, false, t0.Add(2*time.Minute)); got.State != healthstate.OK {
			t.Errorf("observation with the part on = %+v, want ok", got)
		}
		f.wantOutsideSignIn(t, "")
	})

	t.Run("the feed's watch and a sign-in keep each other's facts", func(t *testing.T) {
		f := openStore(t)
		f.secondFactor(t, true, t0)
		f.feedRefusals(t, true, t0)
		f.signInOutside(t, "owner", t0)
		f.feedRefusals(t, true, t0)
		f.wantOutsideSignIn(t, "owner")
		if got := f.secondFactor(t, false, t0); got != v(healthstate.Degraded, "feed_key_rejected") {
			t.Errorf("verdict once the switch is on = %+v, want the feed's still", got)
		}
	})
}

func TestObserveProwlarr(t *testing.T) {
	observe := func(t *testing.T, f *fixture, facts *healthstate.ProwlarrFacts, now time.Time) healthstate.Verdict {
		t.Helper()
		storetest.Write(t, f.st, func(tx *store.Tx) error { return f.h.ObserveProwlarr(tx, "nyaa", facts, now) })
		c, _ := f.condition(t, healthstate.ComponentID(healthstate.KindProwlarr, "nyaa"), now)
		return c.Verdict
	}
	rejected := healthstate.ProwlarrFacts{
		LastAt: t0, Failures: map[string]int{"credentials": 2}, LastClass: "credentials",
		LastError: "401 Unauthorized", Latency: 120 * time.Millisecond, Configured: true, Observed: true,
	}

	t.Run("a refused key is a failed request, its facts are stored and a good call is ok", func(t *testing.T) {
		f := openStore(t)
		if got := observe(t, f, &rejected, t0); got != v(healthstate.Degraded, "request_failed") {
			t.Errorf("verdict = %+v, want degraded request_failed: the key's own state is its gate's", got)
		}
		storetest.Read(t, f.st, func(r *store.ReadTx) error {
			got, err := f.h.ProwlarrFacts(r, "nyaa")
			if !reflect.DeepEqual(got, rejected) {
				t.Errorf("stored facts = %+v, want %+v", got, rejected)
			}
			return err
		})
		good := rejected
		good.LastClass, good.Successes, good.LastAt = "", 1, t0.Add(time.Hour)
		if got := observe(t, f, &good, t0.Add(time.Hour)); got.State != healthstate.OK {
			t.Errorf("verdict after a good call = %+v, want ok", got)
		}
	})

	t.Run("a scope with no passkey is not configured", func(t *testing.T) {
		if got := observe(t, openStore(t), &healthstate.ProwlarrFacts{}, t0); got.State != healthstate.NotConfigured {
			t.Errorf("verdict = %+v, want not configured", got)
		}
	})
}
