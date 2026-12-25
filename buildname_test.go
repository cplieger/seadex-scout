package main

import (
	"runtime/debug"
	"testing"
)

// TestBuildNameIsTheStampedTag pins the build the mapping loader's refusals
// record: the tag the image build stamps, else the module version Go records.
func TestBuildNameIsTheStampedTag(t *testing.T) {
	stamped := buildVersion
	t.Cleanup(func() { buildVersion = stamped })
	buildVersion = "v3.0.0-dev.137"
	if got := buildName(); got != "v3.0.0-dev.137" {
		t.Errorf("buildName() with a stamped tag = %q, want v3.0.0-dev.137", got)
	}
	buildVersion = ""
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("no build info in a test binary")
	}
	if got := buildName(); got != bi.Main.Version {
		t.Errorf("buildName() with no stamp = %q, want the module version %q", got, bi.Main.Version)
	}
}
