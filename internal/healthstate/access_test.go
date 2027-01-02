package healthstate_test

import (
	"testing"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/seadex-scout/internal/healthstate"
)

func TestAccess(t *testing.T) {
	expiring := health.Condition{Code: "tls_root_expiring", Level: health.LevelWarning, Since: t0}
	proxy := health.Condition{Code: "trusted_proxies_refused", ID: "2", Level: health.LevelProblem, Since: t0}
	for name, tc := range map[string]struct {
		lost  time.Time
		want  healthstate.Verdict
		all   []health.Condition
		codes []string
	}{
		"nothing wrong":                            {want: v(healthstate.OK, "")},
		"a certificate's last months warn":         {all: []health.Condition{expiring}, want: v(healthstate.Degraded, "tls_root_expiring"), codes: []string{"tls_root_expiring"}},
		"the people's file outranks a certificate": {lost: t0, all: []health.Condition{expiring}, want: v(healthstate.Failing, "accounts_unavailable"), codes: []string{"accounts_unavailable", "tls_root_expiring"}},
		"a proxy that does not count outranks it":  {all: []health.Condition{expiring, proxy}, want: v(healthstate.Failing, "trusted_proxies_refused"), codes: []string{"trusted_proxies_refused", "tls_root_expiring"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := healthstate.AccessConditions(tc.lost, tc.all)
			if verdict := healthstate.Worst(got); verdict != tc.want {
				t.Errorf("Worst = %+v, want %+v", verdict, tc.want)
			}
			if len(got) != len(tc.codes) {
				t.Fatalf("conditions = %+v, want %q", got, tc.codes)
			}
			for i := range got {
				if got[i].Code != tc.codes[i] || got[i].Unhealthy != (got[i].Code == healthstate.CodeAccountsUnavailable) {
					t.Errorf("condition %d = %+v, want %s", i, got[i], tc.codes[i])
				}
			}
		})
	}
}
