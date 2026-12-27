package healthstate

import "github.com/cplieger/seadex-scout/internal/store"

// StoreFactsOf reads st's in-memory corrupt set and backup outcome: the
// store component is never a row, because a corrupt table cannot be trusted
// to record its own fault.
func StoreFactsOf(st *store.Reader) StoreFacts {
	return StoreFacts{
		Corrupt:      st.Corrupt(),
		BackupFailed: st.BackupHealth().Err != nil,
	}
}
