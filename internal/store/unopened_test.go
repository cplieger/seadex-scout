package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
)

// TestWhyAStoreDoesNotOpen: a full disk, files of somebody else and a folder that can only be read
// are told apart from a file that is gone or damaged, which alone needs a backup. A file that this
// user may read and not write is tried in TestAFileOnlyForReading.
func TestWhyAStoreDoesNotOpen(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"a full disk":                      {err: fmt.Errorf("open: %w", sqlitestore.ErrFull), want: "full"},
		"a full disk, by the system":       {err: &fs.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, want: "full"},
		"a limit of the user":              {err: &fs.PathError{Op: "write", Path: "x", Err: syscall.EDQUOT}, want: "full"},
		"files of somebody else":           {err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}, want: "no_access"},
		"a folder that can only be read":   {err: &fs.PathError{Op: "open", Path: "x", Err: syscall.EROFS}, want: "read_only"},
		"a damaged file":                   {err: fmt.Errorf("open: %w", sqlitestore.ErrDamaged), want: "damaged"},
		"a file that is gone":              {err: fmt.Errorf("open: %w", sqlitestore.ErrMissing), want: "missing"},
		"a file of a newer version":        {err: fmt.Errorf("open: %w", sqlitestore.ErrNewer), want: "newer"},
		"a file that is gone, not its log": {err: errors.Join(sqlitestore.ErrMissing, sqlitestore.ErrLogAlone), want: "log_alone"},
		"something else":                   {err: errors.New("made-up"), want: "other"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := whyOf(tc.err); got != tc.want || !slices.Contains(reasons(t), got) {
				t.Errorf("= %q, want %q, one of %q", got, tc.want, reasons(t))
			}
		})
	}
}

// TestAFileOnlyForReading: SQLite says that it may not write, and the library's word for it is that
// the files belong to somebody else. Root may write in all of them, so it cannot be tried as root.
func TestAFileOnlyForReading(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write in each file")
	}
	dir := t.TempDir()
	st, err := Open(t.Context(), dir, Options{Build: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(st.Close(), os.Chmod(filepath.Join(LiveDir(dir), FileName+".db"), 0o400)); err != nil {
		t.Fatal(err)
	}
	_, err = Open(t.Context(), dir, Options{Build: "v1"})
	if oerr, is := errors.AsType[*OpenError](err); !is || oerr.Why != WhyNoAccess {
		t.Errorf("= %v, want it closed for %s", err, WhyNoAccess)
	} else {
		_ = oerr.Release()
	}
}

// reasons are all that sqlitestore has for a file that does not open.
func reasons(t *testing.T) []string {
	t.Helper()
	all := ConditionCodes()
	i := slices.IndexFunc(all, func(c health.Code) bool { return c.Name == sqlitestore.CondUnreadable })
	if i < 0 || len(all[i].Facts) != 1 || all[i].Facts[0].Name != factReason {
		t.Fatalf("store_unreadable of %v, want it with its reason", all.Names())
	}
	return all[i].Facts[0].Values
}

// TestEachReasonHasItsOwnWords: what helps is another thing for each. A backup is never named for a
// reason for which it would only lose what was saved since.
func TestEachReasonHasItsOwnWords(t *testing.T) {
	t.Parallel()
	said := map[string]string{}
	for _, why := range reasons(t) {
		says := Helps(why)
		if other, twice := said[says]; twice || says == "" {
			t.Errorf("%s and %s have the same words: %q", why, other, says)
		}
		said[says] = why
		if why != whyOther && strings.Contains(says, "backup") != Replaceable(why) {
			t.Errorf("%s: names a backup %t, and a backup is among what helps: %t", why, !Replaceable(why), Replaceable(why))
		}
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
	for why, want := range map[string]bool{WhyNoAccess: true, whyFull: false, WhyReadOnly: false, "damaged": false, "missing": false, "other": false} {
		if got := (&OpenError{Why: why}).MayOpen(dir); got != want {
			t.Errorf("%s: may open = %t, want %t", why, got, want)
		}
		if got := (&OpenError{Why: why}).MayOpen(filepath.Join(dir, "gone")); got {
			t.Errorf("%s: may open = true though the folder is gone", why)
		}
	}
}
