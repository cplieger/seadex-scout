package alerting

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type shippedRule struct {
	Annotations map[string]string `yaml:"annotations"`
	Alert       string            `yaml:"alert"`
	Expr        string            `yaml:"expr"`
}

// classRules are the shipped rules that alert on each class's series.
var classRules = map[Class]string{
	BetterRelease: "SeadexScoutBetterReleaseFound",
	MixedGroup:    "SeadexScoutMixedGroupManual",
	Unverifiable:  "SeadexScoutReleaseUnverifiable",
}

var labelRef = regexp.MustCompile(`\$labels\.([A-Za-z_][A-Za-z0-9_]*)`)

func readShippedRules(t *testing.T) map[string]shippedRule {
	t.Helper()
	raw, err := os.ReadFile("../../alerts/promql.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Groups []struct {
			Rules []shippedRule `yaml:"rules"`
		} `yaml:"groups"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	rules := map[string]shippedRule{}
	for _, g := range doc.Groups {
		for _, r := range g.Rules {
			if _, dup := rules[r.Alert]; dup {
				t.Errorf("alerts/promql.yaml declares %s twice", r.Alert)
			}
			rules[r.Alert] = r
		}
	}
	return rules
}

func TestManifestCoversEveryDeployedRule(t *testing.T) {
	rules := readShippedRules(t)
	for c, alert := range classRules {
		t.Run(string(c), func(t *testing.T) {
			r, ok := rules[alert]
			if !ok {
				t.Fatalf("alerts/promql.yaml has no rule %s", alert)
			}
			if sel := `class="` + string(c) + `"`; !strings.Contains(r.Expr, sel) {
				t.Errorf("%s's expr %q does not select %s", alert, r.Expr, sel)
			}
			for name, text := range r.Annotations {
				for _, m := range labelRef.FindAllStringSubmatch(text, -1) {
					joined := strings.Contains(r.Expr, "group_left ("+m[1]+")")
					if !slices.Contains(LabelNames(), m[1]) && !joined {
						t.Errorf("annotation %s reads $labels.%s, which the release family does not export and the expr does not join", name, m[1])
					}
				}
			}
		})
	}
}
