package healthstate

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/store"
)

// quotedFailure is an arr failure whose every arr text quotes secret.
func quotedFailure(secret string) arrwalk.ArrFailure {
	return arrwalk.ArrFailure{
		Code: arrwalk.FailureUnsupported, Reason: "unknown", Detail: "failed: " + secret,
		App: "Sonarr " + secret, Version: "4.0 " + secret, Current: "v3 " + secret,
	}
}

// hideSecret is an arr text rule that replaces secret.
func hideSecret(secret string) arrwalk.Redact {
	return func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") }
}

// keepsNo fails t when v's JSON holds secret, or holds no "[redacted]".
func keepsNo(t *testing.T, what string, v any, secret string) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) || !strings.Contains(string(b), "[redacted]") {
		t.Errorf("%s = %s, want its arr text through the rule", what, b)
	}
}

// TestStoredFailuresKeepTheRulesText: a condition's failure and an unread
// series' failure keep the arr's words as the arr text rule gave them.
func TestStoredFailuresKeepTheRulesText(t *testing.T) {
	const secret = "sentinel-passkey-6c2e"
	f := quotedFailure(secret)
	keepsNo(t, "failureRowOf", failureRowOf(&f, hideSecret(secret)), secret)
	obs := arrObsOf(&ArrFacts{Unread: []SeriesFailure{{ArrID: 1, Failure: f}}}, hideSecret(secret))
	keepsNo(t, "arrObsOf", obs, secret)
}

// TestAClosedEpisodeMeetsTheRuleHeldNow: a problem episode whose failure
// quoted a value the rule did not hold yet is redacted when the episode
// ends, the write that carries that failure, once the rule holds it.
func TestAClosedEpisodeMeetsTheRuleHeldNow(t *testing.T) {
	const secret = "sentinel-passkey-90e4"
	held := ""
	s, err := store.NewSchema()
	if err != nil {
		t.Fatal(err)
	}
	h, err := Declare(s, secondFactorOn, func(s string) string {
		if held == "" {
			return s
		}
		return strings.ReplaceAll(s, held, "[redacted]")
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "seadex-scout.db"), s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	op := store.Op{Name: "test.observe", Kind: store.KindObserve}
	t0 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	fail := quotedFailure(secret)
	if err := st.Write(t.Context(), op, func(tx *store.Tx) error {
		_, err := h.ObserveArr(tx, "sonarr", ArrFacts{Configured: true, Walk: WalkFailed}, &fail, t0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	held = secret
	if err := st.Write(t.Context(), op, func(tx *store.Tx) error {
		_, err := h.ObserveArr(tx, "sonarr", ArrFacts{Configured: true, Walk: WalkComplete}, nil, t0.Add(time.Hour))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var eps []Episode
	if err := st.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		eps, err = h.Episodes(r, ComponentID(KindArr, "sonarr"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 || eps[0].Ended.IsZero() {
		t.Fatalf("episodes = %+v, want the one that ended", eps)
	}
	keepsNo(t, "the ended episode's failure", eps[0].Failure, secret)
}
