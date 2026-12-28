package server

import (
	"io"
	"net/http"

	"github.com/cplieger/seadex-scout/internal/store"
)

// holdRetryAfter is the hold answer's Retry-After in seconds. It is a hint:
// the hold ends only when the owner runs a command and starts the container
// again, so a shorter value only adds requests.
const holdRetryAfter = "60"

// holdText is the hold state's one answer for class: the class, its remedy
// and the two offline commands. It reads nothing from the request or the
// file, so it needs no sign-in and holds no store value.
func holdText(class store.Reason) string {
	return "seadex-scout's store cannot be opened (" + string(class) + "). " + holdRemedy(class) + "\n\n" +
		"Stop the container first, then run seadex-scout store restore <backup> or seadex-scout store reset " +
		"in a one-off container (docker compose run --rm seadex-scout store ...), and start it again.\n"
}

func holdRemedy(class store.Reason) string {
	switch class {
	case store.ReasonFormat:
		return "Start the build of seadex-scout that wrote the file, or restore a backup of this build."
	case store.ReasonUpdateFailed:
		return "An update of the stored data did not go through, and nothing was changed. Free space on /config and restart; if the store still cannot open, start the build that wrote it, or restore a backup."
	default:
		return "Restore a backup or reset the store."
	}
}

// holdHandler answers every request with class's fixed plain-text 503.
func holdHandler(class store.Reason) http.Handler {
	text := holdText(class)
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Retry-After", holdRetryAfter)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, text)
	})
}
