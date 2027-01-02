package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/status"
)

// TestAKeyThatEverybodyCanOpen: it is told only where everybody on the machine can really open the
// key: the file lets them, and so does its folder. A group is somebody's choice. The data folder that
// our own README makes is open for reading, and the folders in it are not.
func TestAKeyThatEverybodyCanOpen(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		folder, file os.FileMode
		want         bool
	}{
		"as the app makes it":           {0o700, 0o600, false},
		"an open file in a shut folder": {0o700, 0o644, false},
		"a shut file in an open folder": {0o755, 0o600, false},
		"both for the group":            {0o750, 0o640, false},
		"both open":                     {0o755, 0o644, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			data := t.TempDir()
			make := func(folder, file string) string {
				at := filepath.Join(data, folder)
				if err := os.Mkdir(at, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(at, file), []byte("made-up"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(filepath.Join(at, file), tc.file); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(at, tc.folder); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(at, file)
			}
			key, leaf := make("keys", "seadex-scout.key"), make("tls", "leaf.pem")
			first := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
			var o openFiles
			o.look(key, filepath.Dir(leaf), first)
			o.look(key, filepath.Dir(leaf), first.Add(time.Hour))
			got := o.conditions()
			if !tc.want {
				if len(got) != 0 {
					t.Errorf("= %+v, want nothing", got)
				}
				return
			}
			if len(got) != 2 || got[0].ID != idKeyFile || got[1].ID != idTLS {
				t.Fatalf("= %+v, want the key file and the certificate", got)
			}
			for _, c := range got {
				// A file system with lists of rights, such as ZFS, shows the mode as one.
				if grant, _ := c.Facts.Text("grant"); grant != "other" && grant != "acl_everyone" || !c.Since.Equal(first) || c.Unhealthy {
					t.Errorf("= %+v, want everybody since the first look, and healthy", c)
				}
				if err := status.Codes().Check(c); err != nil {
					t.Error(err)
				}
			}
			if err := os.Chmod(key, 0o600); err != nil {
				t.Fatal(err)
			}
			if o.look(key, filepath.Dir(leaf), first.Add(2*time.Hour)); len(o.conditions()) != 1 {
				t.Errorf("after the rights are right = %+v, want the certificate alone", o.conditions())
			}
		})
	}
}
