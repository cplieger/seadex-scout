package healthstate

import "github.com/cplieger/seadex-scout/internal/store"

// StoreFactsOf reads st's in-memory state: the store component is never a
// row, because a damaged file cannot be trusted to record its own fault.
func StoreFactsOf(st interface {
	Damaged() bool
	BackupHealth() store.BackupHealth
},
) StoreFacts {
	return StoreFacts{Damaged: st.Damaged(), BackupFailed: st.BackupHealth().Err != nil}
}
