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

// Why the store cannot be opened where something around it is wrong and not the file itself, as far as
// anybody can tell: once that is put right it opens, and a backup would lose what was saved since.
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

// whyOf is the word for err, or for what keeps this user from the files where err has none: SQLite
// does not say that it may read a file and not write it.
func whyOf(err, kept error) string {
	for _, c := range causes {
		if errors.Is(err, c.is) {
			return c.why
		}
	}
	switch {
	case errors.Is(kept, syscall.EROFS):
		return WhyReadOnly
	case errors.Is(kept, fs.ErrPermission):
		return WhyNoAccess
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
		return "The disk of the data folder is full. Make room on it, then start the container again."
	case WhyNoAccess:
		return "seadex-scout may not read or write its own files. Give the files to the user that seadex-scout runs as, with the right to read and write them. It looks again each minute and then goes on by itself."
	case WhyReadOnly:
		return "The data folder can only be read. Mount it without :ro, or repair its disk, then start the container again."
	}
	return ""
}

// MayOpen reports that the cause e.Why of a store below dir is gone, as far as anybody can tell
// without opening it. It is false for a cause after which the app has to start again, or a person
// runs a command.
func (e *OpenError) MayOpen(dir string) bool {
	return e.Why == WhyNoAccess && keptFrom(LiveDir(dir)) == nil
}

// keptFrom is what keeps this user from reading and writing dir or a file in it, nil for nothing. It
// opens no file: closing one would end the lock that the process has on it.
func keptFrom(dir string) error {
	const execute, write, read = 1, 2, 4 // as access(2) has them
	if err := syscall.Access(dir, read|write|execute); err != nil {
		return err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := syscall.Access(filepath.Join(dir, f.Name()), read|write); err != nil {
			return err
		}
	}
	return nil
}

// GiveBack are the commands that give the folder at dir to the user of this process, who may then
// read and write in it.
func GiveBack(dir string) string {
	return fmt.Sprintf("run `chown -R %d:%d` and `chmod -R u+rwX` as root on the folder of the server that is mounted at %s", os.Getuid(), os.Getgid(), dir)
}
