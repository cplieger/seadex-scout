package state

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestStoreKeepsAllOfAnEarlierBuildsFile reads a state.json with every member set
// that the build before the move to encoding/json/v2 wrote (commit 773a46f), and
// saves it again: the same bytes mean that no member was dropped or changed form,
// so a person can go back to that build too.
func TestStoreKeepsAllOfAnEarlierBuildsFile(t *testing.T) {
	written, err := os.ReadFile(filepath.Join("testdata", "state-773a46f.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, written, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(path, testLogger())
	st, err := store.Load(t.Context())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := store.Save(t.Context(), &st); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, written) {
		t.Errorf("the file changed:\n was %s\n now %s", written, saved)
	}
}
