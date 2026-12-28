package arrcmd

import (
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
)

// SeedEnded writes a batch of one line that started at started and ended
// at ended, as a finished goroutine leaves it, and returns its id.
func (t *Tables) SeedEnded(tx *store.Tx, started, ended time.Time) (uint64, error) {
	return t.putBatch(tx, 0, &batchRow{
		State: string(BatchDone), CredentialKind: string(CredentialSession), CredentialID: "s",
		Lines:   map[int]lineRow{0: {Arr: "sonarr", AniListID: 1, State: string(LineGrabbed)}},
		Started: store.MillisOf(started), Ended: store.MillisOf(ended),
	})
}
