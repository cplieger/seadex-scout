package server

import (
	"context"
	"sync"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// verifyStore is the check of the whole store, one at a time.
type verifyStore struct {
	rd  *Reads
	one sync.Mutex
}

func (v *verifyStore) run(ctx context.Context, _ httpwire.Call[none, none, none, none]) (wire.StoreVerify, error) {
	if !v.one.TryLock() {
		return wire.StoreVerify{}, &httpwire.Error{Code: wire.CodeJobRunning, Message: "the store is being verified"}
	}
	defer v.one.Unlock()
	faults, err := v.rd.Store.Check(ctx)
	return wire.StoreVerify{Faults: append([]string{}, faults...)}, err
}
