package passes

import (
	"fmt"
	"net"

	"github.com/cplieger/go/ownersock"
)

// ListenTrigger binds the trigger socket at path, which only the app's own user
// reaches, in a folder it makes or takes only while nobody else can change it.
func ListenTrigger(path string) (net.Listener, error) {
	ln, err := ownersock.Listen(ownersock.Config{Path: path})
	if err != nil {
		return nil, fmt.Errorf("listen on trigger socket: %w", err)
	}
	return ln, nil
}
