package passes

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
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

// TestRunRowKeepsTheRulesText: a skipped arr's failure keeps the arr's words
// as the arr text rule gave them.
func TestRunRowKeepsTheRulesText(t *testing.T) {
	const secret = "sentinel-passkey-6c2e"
	var rec Record
	rec.Skipped = []Skip{{Arr: "sonarr", Failure: quotedFailure(secret)}}
	keepsNo(t, "rowOf", rowOf(&rec, hideSecret(secret)), secret)
}
