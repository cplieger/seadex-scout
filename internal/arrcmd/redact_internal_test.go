package arrcmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBatchRowKeepsTheRulesText: every line's rejections, the arr's words,
// keep the text the arr text rule gives them when the row is written.
func TestBatchRowKeepsTheRulesText(t *testing.T) {
	const secret = "sentinel-passkey-6c2e"
	row := batchRow{Lines: map[int]lineRow{
		0: lineRowOf(&Line{Offered: Offered{Rejections: []string{"refused https://tracker.example/" + secret}}}),
		1: lineRowOf(&Line{Offered: Offered{Rejections: []string{"key " + secret}}}),
	}}
	row.redactText(func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") })
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) || strings.Count(string(b), "[redacted]") != 2 {
		t.Errorf("the batch row = %s, want both lines' rejections through the rule", b)
	}
}
