package healthstate_test

import (
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/seadex-scout/internal/healthstate"
)

func TestAccess(t *testing.T) {
	expiring := &httpserver.CertFacts{RootFinalWindowSince: t0, RootNotAfter: t0.AddDate(0, 0, 90)}
	for name, tc := range map[string]struct {
		facts healthstate.AccessFacts
		want  healthstate.Verdict
		ids   []string
	}{
		"nothing wrong":                            {healthstate.AccessFacts{Certs: &httpserver.CertFacts{RootNotAfter: t0}}, v(healthstate.OK, ""), nil},
		"no certificate is open yet":               {healthstate.AccessFacts{}, v(healthstate.OK, ""), nil},
		"a certificate's last months warn":         {healthstate.AccessFacts{Certs: expiring}, v(healthstate.Degraded, "tls_root_expiring"), []string{""}},
		"the people's file outranks a certificate": {healthstate.AccessFacts{AccountsSince: t0, Certs: expiring}, v(healthstate.Failing, "accounts_unavailable"), []string{"", ""}},
		"each refused proxy by its position": {
			healthstate.AccessFacts{Proxies: httpserver.ProxyRefusals{Positions: []int{0, 2}, RefusedSince: t0}},
			v(healthstate.Failing, "trusted_proxies_refused"),
			[]string{"0", "2"},
		},
		"a refused name by its position": {
			healthstate.AccessFacts{Names: httpserver.AuthorityRefusals{Aliases: []int{1}, Since: t0}},
			v(healthstate.Degraded, "host_list_refused"),
			[]string{"alias.1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := tc.facts.Conditions()
			if verdict := healthstate.Access(got); verdict != tc.want {
				t.Errorf("Access = %+v, want %+v", verdict, tc.want)
			}
			if len(got) != len(tc.ids) {
				t.Fatalf("conditions = %+v, want %d", got, len(tc.ids))
			}
			for i := range got {
				if got[i].ID != tc.ids[i] {
					t.Errorf("condition %d names %q, want %q", i, got[i].ID, tc.ids[i])
				}
				if err := healthstate.AccessCodes().Check(got[i]); err != nil {
					t.Error(err)
				}
			}
		})
	}
}
