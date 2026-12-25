package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/cplieger/seadex-scout/internal/app"
)

// TestTheDescriptionIsUpToDate: openapi.json is what the program hands out.
// Run "go generate" when this fails.
func TestTheDescriptionIsUpToDate(t *testing.T) {
	file := filepath.Join(t.TempDir(), "openapi.json")
	if code := describe(t.Context(), app.Config{}, []string{file}); code != 0 {
		t.Fatalf("describe ended with %d", code)
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, description) {
		t.Error("openapi.json is not up to date: run go generate")
	}
}
