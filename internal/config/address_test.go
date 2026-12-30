package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadTakesAnAddressInAnySpelling: a config that started before still starts.
func TestLoadTakesAnAddressInAnySpelling(t *testing.T) {
	for _, address := range []string{
		" http://sonarr:8989 ", "http://sönarr", "http://sonarr:08989", "http://sonarr:", "http://sonarr.:8989",
		"http://[2001:db8::10]:8989", "http://my_sonarr:8989", "HTTP://Sonarr:80/",
		"http://nas/tv shows/sonarr", "http://nas/fernsehen für mich", "http://nas/@home/sonarr",
		"http://nas/%40home/sonarr", "http://nas/a|b", "http://nas/a//sonarr",
	} {
		if err := loadAddress(t, address); err != nil {
			t.Errorf("sonarr.url %q: %v, want it accepted", address, err)
		}
	}
	for _, address := range []string{
		"http://kim:made-up@sonarr:8989", "http://kim@nas/@home", "http://sonarr:8989?a=b", "http://sonarr:0",
		"http://nas/a%2Fb", "http://nas/a/../sonarr",
	} {
		if loadAddress(t, address) == nil {
			t.Errorf("sonarr.url %q is accepted, want it refused", address)
		}
	}
}

// loadAddress reads and checks a config file with this address for Sonarr.
func loadAddress(t *testing.T, address string) error {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte("sonarr:\n  url: \""+address+"\"\n  api_key: k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(file)
	if err != nil {
		return err
	}
	return c.Validate()
}
