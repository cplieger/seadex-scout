package wire

// StoreVerify answers POST /api/store/verify: each fault a read of the
// whole store found, none in a sound one. The check repairs nothing.
type StoreVerify struct {
	Faults []string `json:"faults"`
}
