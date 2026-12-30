package main

import "testing"

// TestArrTextRule: before compose binds the held secrets, the rule is Text
// over no held value, so a URL is still cut; once bound, it is Text over
// every value held, so a reply quoting one is stored redacted.
func TestArrTextRule(t *testing.T) {
	t.Parallel()
	var rule arrTextRule
	const quote = "failed: https://tracker.example/rss/x passkey sentinel-ab-77e0"
	if got, want := rule.redact(quote), "failed: https://tracker.example… passkey sentinel-ab-77e0"; got != want {
		t.Errorf("the unbound rule = %q, want %q", got, want)
	}
	rule.bind((&testSecrets{abPasskey: "sentinel-ab-77e0"}).held())
	if got, want := rule.redact(quote), "failed: https://tracker.example… passkey [redacted]"; got != want {
		t.Errorf("the bound rule = %q, want %q", got, want)
	}
}
