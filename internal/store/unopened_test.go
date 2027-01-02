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
// are told apart from a file that is gone or damaged, which alone needs a backup. SQLite has no word
// for a file that this user may read and not write, so what the system says of the files counts beside.
func TestWhyAStoreDoesNotOpen(t *testing.T) {
	t.Parallel()
	refused := errors.New("attempt to write a readonly database (8)")
	for name, tc := range map[string]struct {
		err  error
		want string
		kept error
	}{
		"a file that can only be read":      {err: refused, want: "no_access", kept: syscall.EACCES},
		"a file on a disk only for reading": {err: refused, want: "read_only", kept: syscall.EROFS},
		"a damaged file of somebody else":   {err: fmt.Errorf("open: %w", sqlitestore.ErrDamaged), want: "damaged", kept: syscall.EACCES},
		"a full disk":                       {err: fmt.Errorf("open: %w", sqlitestore.ErrFull), want: "full"},
		"a full disk, by the system":        {err: &fs.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, want: "full"},
		"a limit of the user":               {err: &fs.PathError{Op: "write", Path: "x", Err: syscall.EDQUOT}, want: "full"},
		"files of somebody else":            {err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}, want: "no_access"},
		"a folder that can only be read":    {err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EROFS}, want: "read_only"},
		"a damaged file":                    {err: fmt.Errorf("open: %w", sqlitestore.ErrDamaged), want: "damaged"},
		"a file that is gone":               {err: fmt.Errorf("open: %w", sqlitestore.ErrMissing), want: "missing"},
		"a file that is gone, not its log":  {err: errors.Join(sqlitestore.ErrMissing, sqlitestore.ErrLogAlone), want: "log_alone"},
		"something else":                    {err: errors.New("made-up"), want: "other"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := whyOf(tc.err, tc.kept); got != tc.want || !slices.Contains(whyNot(), got) {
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
