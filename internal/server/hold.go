package server

import (
	"io"
	"net/http"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// holdRetryAfter is the hold answer's Retry-After in seconds. It is a hint:
// the hold ends at the earliest with a look each minute, so a shorter value
// only adds requests.
const holdRetryAfter = "60"

// holdText is the hold state's one answer for why: what it is, what helps and the commands that do.
// It reads nothing from the request or the file, so it needs no sign-in and holds no store value.
func holdText(why string) string {
	head := "seadex-scout's store cannot be opened (" + sqlitestore.CondUnreadable + ", " + why + "). " + store.Helps(why) + "\n\n"
	const look = "docker compose run --rm seadex-scout store check\n    says what is wrong and what to do\n"
	if !store.Replaceable(why) {
		return head + "The log says how. To look at the store with the container stopped:\n\n" + look
	}
	return head + "Stop the container first, then run one of these and start it again:\n\n" + look +
		"docker compose run --rm seadex-scout store backups\n    lists the backups\n" +
		"docker compose run --rm seadex-scout store restore <backup>\n    takes a backup of the list back\n" +
		"docker compose run --rm seadex-scout store reset seadex-scout\n    begins with a new, empty store\n\n" +
		"You can also sign in while it runs and bring a backup back with POST " + wirespec.Prefix + "/backups/restore.\n"
}

// holdRefusal is what a call that needs the store answers in the hold state.
func holdRefusal(why string) *httpwire.Error {
	return &httpwire.Error{Code: wire.CodeStoreUnavailable, Reason: why, Message: "The store cannot be opened. " + store.Helps(why)}
}

// holdHandler answers every request with the fixed plain-text 503 of why.
func holdHandler(why string) http.Handler {
	text := holdText(why)
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Retry-After", holdRetryAfter)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, text)
	})
}
