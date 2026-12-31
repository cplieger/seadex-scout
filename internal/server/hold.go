package server

import (
	"io"
	"net/http"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// holdRetryAfter is the hold answer's Retry-After in seconds. It is a hint:
// the hold ends only when somebody runs a command and starts the container
// again, so a shorter value only adds requests.
const holdRetryAfter = "60"

// holdText is the hold state's one answer for class: the class, its remedy
// and the commands for a stopped container. It reads nothing from the request or the
// file, so it needs no sign-in and holds no store value.
func holdText(class store.Reason) string {
	return "seadex-scout's store cannot be opened (" + string(class) + "). " + holdRemedy(class) + "\n\n" +
		"Stop the container first, then run one of these and start it again:\n\n" +
		"docker compose run --rm seadex-scout store check\n    says what is wrong and what to do\n" +
		"docker compose run --rm seadex-scout store backups\n    lists the backups\n" +
		"docker compose run --rm seadex-scout store restore <backup>\n    takes a backup of the list back\n" +
		"docker compose run --rm seadex-scout store reset seadex-scout\n    begins with a new, empty store\n\n" +
		"You can also sign in while it runs and bring a backup back with POST " + wirespec.Prefix + "/backups/restore.\n"
}

// holdRefusal is what a call that needs the store answers in the hold state.
func holdRefusal(class store.Reason) *httpwire.Error {
	return &httpwire.Error{
		Code: wire.CodeStoreUnavailable, Reason: string(class),
		Message: "The store cannot be opened. " + holdRemedy(class) + " Stop the container and run `docker compose run --rm seadex-scout store check`, which says what is wrong and what helps.",
	}
}

func holdRemedy(class store.Reason) string {
	switch class {
	case store.ReasonFormat:
		return "Start the build of seadex-scout that wrote the file, or restore a backup of this build."
	case store.ReasonUpdateFailed:
		return "An update of the stored data did not go through, and nothing was changed. Free space in the data folder and restart; if the store still cannot open, start the build that wrote it, or restore a backup."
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
