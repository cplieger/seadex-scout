package passes

import (
	"fmt"
	"net"
	"path/filepath"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/scheduler/trigger"
)

// ListenTrigger binds the owner-only trigger socket at path, in a directory
// filesafe.EnsurePrivateDir creates owner-only or proves owned; a directory
// open to others is only warned of, and the socket's own mode still keeps
// them out. A refused directory's error names no path. Call it during
// single-threaded boot: trigger.Listen swaps the process umask while it binds.
func ListenTrigger(path string) (net.Listener, error) {
	if _, err := filesafe.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("trigger socket directory: %w", err)
	}
	ln, err := trigger.Listen(path)
	if err != nil {
		return nil, fmt.Errorf("listen on trigger socket: %w", err)
	}
	return ln, nil
}
