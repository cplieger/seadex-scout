package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/cplieger/go/sqlitestore"
)

// TestWhyAStoreDoesNotOpen: a full disk, files of somebody else and a folder that can only be read
// are told apart from a file that is gone or damaged, which alone needs a backup.
func TestWhyAStoreDoesNotOpen(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"a full disk":                      {fmt.Errorf("open: %w", sqlitestore.ErrFull), "full"},
		"a full disk, by the system":       {&fs.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, "full"},
		"a limit of the user":              {&fs.PathError{Op: "write", Path: "x", Err: syscall.EDQUOT}, "full"},
		"files of somebody else":           {&fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}, "no_access"},
		"a folder that can only be read":   {&fs.PathError{Op: "open", Path: "x", Err: syscall.EROFS}, "read_only"},
		"a damaged file":                   {fmt.Errorf("open: %w", sqlitestore.ErrDamaged), "damaged"},
		"a file that is gone":              {fmt.Errorf("open: %w", sqlitestore.ErrMissing), "missing"},
		"a file that is gone, not its log": {errors.Join(sqlitestore.ErrMissing, sqlitestore.ErrLogAlone), "log_alone"},
		"something else":                   {errors.New("made-up"), "other"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := whyOf(tc.err); got != tc.want || !slices.Contains(whyNot(), got) {
				t.Errorf("= %q, want %q, one of %q", got, tc.want, whyNot())
			}
		})
	}
}

// TestMayOpen: whether the files are this user's again is looked at each time. Every other cause
// waits for a person.
func TestMayOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := errors.Join(os.Mkdir(LiveDir(dir), 0o700), os.WriteFile(filepath.Join(LiveDir(dir), "seadex-scout.db"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	for why, want := range map[string]bool{WhyNoAccess: true, WhyFull: false, WhyReadOnly: false, "damaged": false, "missing": false, "other": false} {
		if got := (&OpenError{Why: why}).MayOpen(dir); got != want {
			t.Errorf("%s: may open = %t, want %t", why, got, want)
		}
		if got := (&OpenError{Why: why}).MayOpen(filepath.Join(dir, "gone")); got {
			t.Errorf("%s: may open = true though the folder is gone", why)
		}
	}
}
