package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cplieger/go/sqlitestore"
)

// Why the store cannot be opened though every row of it is still there: once the cause is gone it
// opens, and a backup would only lose what was saved since.
const (
	WhyFull     = "full"
	WhyNoAccess = "no_access"
	WhyReadOnly = "read_only"
)

// whyOther is a cause that has no word.
const whyOther = "other"

// causes are the words of OpenError.Why, the first that holds.
var causes = []struct {
	is  error
	why string
}{
	{sqlitestore.ErrFull, WhyFull},
	{syscall.ENOSPC, WhyFull},
	{syscall.EDQUOT, WhyFull},
	{syscall.EROFS, WhyReadOnly},
	{sqlitestore.ErrCopied, "copied"},
	{sqlitestore.ErrLogMissing, "log_missing"},
	{sqlitestore.ErrLogAlone, "log_alone"},
	{sqlitestore.ErrMissing, "missing"},
	{sqlitestore.ErrDamaged, "damaged"},
	{fs.ErrPermission, WhyNoAccess},
}

func whyOf(err error) string {
	for _, c := range causes {
		if errors.Is(err, c.is) {
			return c.why
		}
	}
	return whyOther
}

// whyNot are all words of OpenError.Why.
func whyNot() (all []string) {
	for _, c := range causes {
		if len(all) == 0 || all[len(all)-1] != c.why {
			all = append(all, c.why)
		}
	}
	return append(all, whyOther)
}

// Helps is what somebody does first about a store that cannot be opened for why, "" where only
// the commands on the stopped app help.
func Helps(why string) string {
	switch why {
	case WhyFull:
		return "The disk of the data folder is full, and the store is whole. Make room on it, then start the container again."
	case WhyNoAccess:
		return "seadex-scout may not read or write its own files, and the store is whole. Give the files to the user that seadex-scout runs as. It looks again each minute and then goes on by itself."
	case WhyReadOnly:
		return "The data folder can only be read. Mount it without :ro, or repair its disk, then start the container again."
	}
	return ""
}

// MayOpen reports that the cause e.Why of a store below dir is gone, as far as anybody can tell
// without opening it. It is false for a cause after which the app has to start again, or a person
// runs a command.
func (e *OpenError) MayOpen(dir string) bool { return e.Why == WhyNoAccess && mine(LiveDir(dir)) }

// mine reports that this user may read and write dir and every file in it, and opens none: closing
// one would end the lock that the process has on it.
func mine(dir string) bool {
	const execute, write, read = 1, 2, 4 // as access(2) has them
	if syscall.Access(dir, read|write|execute) != nil {
		return false
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, f := range files {
		if syscall.Access(filepath.Join(dir, f.Name()), read|write) != nil {
			return false
		}
	}
	return true
}

// GiveBack is the command that gives the folder at dir back to the user of this process.
func GiveBack(dir string) string {
	return fmt.Sprintf("run `chown -R %d:%d` as root on the folder of the server that is mounted at %s", os.Getuid(), os.Getgid(), dir)
}
