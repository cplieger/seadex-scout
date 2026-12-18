package releasename

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// copyManifest is COPY.json: where the reader in episode/ was copied from
// and each file's sha256.
type copyManifest struct {
	Module string     `json:"module"`
	Commit string     `json:"commit"`
	From   string     `json:"from"`
	Files  []copyFile `json:"files"`
}

type copyFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// TestTheReaderIsAnUnchangedCopy: episode/ holds exactly the files
// COPY.json lists, each byte-identical to the arrapi commit it names, so an
// edit, a missing file or an unlisted one fails here.
func TestTheReaderIsAnUnchangedCopy(t *testing.T) {
	raw, err := os.ReadFile("COPY.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m copyManifest
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("COPY.json: %v", err)
	}
	if m.Module != "github.com/cplieger/arrapi/v4" || m.From != "releasename/upstream/episode" || len(m.Commit) != 40 {
		t.Errorf("COPY.json names %s %s at %q, want arrapi/v4 releasename/upstream/episode at a full commit", m.Module, m.From, m.Commit)
	}
	entries, err := os.ReadDir("episode")
	if err != nil {
		t.Fatal(err)
	}
	var onDisk, listed []string
	for _, e := range entries {
		onDisk = append(onDisk, e.Name())
	}
	for _, f := range m.Files {
		listed = append(listed, f.Name)
	}
	slices.Sort(onDisk)
	slices.Sort(listed)
	if !slices.Equal(onDisk, listed) {
		t.Errorf("episode/ holds %q, COPY.json lists %q", onDisk, listed)
	}
	for _, f := range m.Files {
		t.Run(f.Name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("episode", f.Name))
			if err != nil {
				t.Fatal(err)
			}
			if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != f.SHA256 {
				t.Errorf("episode/%s differs from the arrapi copy COPY.json names", f.Name)
			}
		})
	}
}
