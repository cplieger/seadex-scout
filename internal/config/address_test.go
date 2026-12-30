package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestProperAddress: what a person may write for one place becomes the one spelling
// the arr client reads, and nothing that means something else is touched.
func TestProperAddress(t *testing.T) {
	for raw, want := range map[string]string{
		" http://sonarr:8989 ":                               "http://sonarr:8989",
		"http://sonarr.:8989":                                "http://sonarr:8989",
		"http://sonarr.media.svc.cluster.local.:8989/sonarr": "http://sonarr.media.svc.cluster.local:8989/sonarr",
		"http://sönarr:8989":                                 "http://xn--snarr-jua:8989",
		"http://my_sonarr:8989/":                             "http://my_sonarr:8989",
		"http://sonarr:08989":                                "http://sonarr:8989",
		"http://sonarr:":                                     "http://sonarr",
		"http://[2001:db8::10]:8989":                         "http://[2001:db8::10]:8989",
		"http://[2001:db8::10]":                              "http://[2001:db8::10]",
		"http://nas/a//b/../sonarr/":                         "http://nas/a/sonarr",
		"http://nas/tv shows/sonarr":                         "http://nas/tv%20shows/sonarr",
		"http://nas/fernsehen für mich":                      "http://nas/fernsehen%20f%C3%BCr%20mich",
		"http://nas/@home/sonarr":                            "http://nas/%40home/sonarr",
		"":                                                   "",

		// The client refuses these for what they mean, so they stay as written.
		"http://kim:pw@sonarr:8989":   "http://kim:pw@sonarr:8989",
		"http://sonarr:8989?a=b":      "http://sonarr:8989?a=b",
		"http://sonarr:8989#x":        "http://sonarr:8989#x",
		"http://sonarr:0":             "http://sonarr:0",
		"http://nas/a%2Fb":            "http://nas/a%2Fb",
		"sonarr:8989":                 "sonarr:8989",
		"http://sonarr:8989:8989/x y": "http://sonarr:8989:8989/x y",
	} {
		if got := properAddress(raw); got != want {
			t.Errorf("properAddress(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestLoadTakesAnAddressInAnySpelling: a config that started before still starts.
func TestLoadTakesAnAddressInAnySpelling(t *testing.T) {
	for _, address := range []string{
		"http://sonarr.:8989", "http://sönarr", "http://sonarr:08989", "http://sonarr:", "http://nas/./sonarr", "http://nas/a//sonarr",
		"http://nas/tv shows/sonarr", "http://nas/@home/sonarr", "http://nas/a|b",
	} {
		file := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(file, []byte("sonarr:\n  url: \""+address+"\"\n  api_key: k\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(file)
		if err != nil {
			t.Fatalf("Load(%s) = %v", address, err)
		}
		if err := c.Validate(); err != nil {
			t.Errorf("Validate(sonarr.url %s) = %v, want it accepted", address, err)
		}
	}
}
