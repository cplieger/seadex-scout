package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/cplieger/go/sqlitestore"
)

// The reasons of store_unreadable, which are words of sqlitestore.
const (
	whyDamaged    = "damaged"
	whyMissing    = "missing"
	whyLogAlone   = "log_alone"
	whyLogMissing = "log_missing"
	whyCopied     = "copied"
	whyNewer      = "newer"
	whyNextStart  = "next_start"
	WhyNoAccess   = "no_access"
	whyFull       = "full"
	WhyReadOnly   = "read_only"
	whyOther      = "other"
)

// factReason is the fact of store_unreadable that has the reason.
const factReason = "reason"

// whyOf is sqlitestore's word for err. SQLite does not say that it may read a file and not write it,
// so where there is no word what keeps this user from the files counts.
func whyOf(err, kept error) string {
	c := sqlitestore.Unreadable(FileName, time.Time{}, err)
	why, _ := c.Facts.Text(factReason)
	switch {
	case why != whyOther:
	case errors.Is(kept, syscall.EROFS):
		return WhyReadOnly
	case errors.Is(kept, fs.ErrPermission):
		return WhyNoAccess
	}
	return string(why)
}

// Helps is what somebody does first about a store that cannot be opened for why.
func Helps(why string) string {
	const command = "`docker compose run --rm seadex-scout store "
	switch why {
	case whyFull:
		return "The disk of the data folder is full. Make room on it, then start the container again."
	case WhyNoAccess:
		return "seadex-scout may not read or write its own files. Give the files to the user that seadex-scout runs as, with the right to read and write them. It looks again each minute and then goes on by itself."
	case WhyReadOnly:
		return "The data folder can only be read. Mount it without :ro, or repair its disk, then start the container again."
	case whyNewer:
		return "A newer version of seadex-scout wrote the store. Start that version again. Or stop the container and run " + command + "back`, which sets aside what was saved since the update."
	case whyNextStart:
		return "The store could not be read for a moment and has missed the update. Start the container again."
	case whyDamaged:
		return "The store is damaged. Take a backup back."
	case whyMissing:
		return "The file of the store is not in its place. Put it back there, or take a backup back."
	case whyLogAlone:
		return "The file of the store is gone, and its log beside it can hold the newest saves. Put the very file back that was there. An older copy or a backup does not fit this log, so if you have no more than that, move the log to another folder first, then take a backup back."
	case whyLogMissing:
		return "The log beside the store is gone with its newest saves. If you still have that very log, put it back beside the file. If you have opened the file with another SQLite program, stop the container and run " + command + "confirm seadex-scout --without-log`. Else take a backup back."
	case whyCopied:
		return "The store is a copy of a file that was in use. If you have moved or copied it here with its log, stop the container and run " + command + "confirm seadex-scout`. Else take a backup back."
	}
	return "`error_type` in the log says what it is. Right after an update, start the version from before again, since nothing was changed. Else stop the container and run " + command + "check`, which says what is wrong and what helps."
}

// Replaceable reports that a backup, or a new store, is among what helps for why. For the other
// reasons either would only lose what was saved since.
func Replaceable(why string) bool {
	return slices.Contains([]string{whyDamaged, whyMissing, whyLogAlone, whyLogMissing, whyCopied, whyOther}, why)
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
