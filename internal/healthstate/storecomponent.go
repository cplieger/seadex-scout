package healthstate

// StoreFactsOf reads st's in-memory state: the store component is never a
// row, because a damaged file cannot be trusted to record its own fault.
func StoreFactsOf(st interface {
	Damaged() bool
	BackupFault() string
},
) StoreFacts {
	return StoreFacts{Damaged: st.Damaged(), Backup: st.BackupFault()}
}
