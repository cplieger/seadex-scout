package wirespec

import (
	"fmt"

	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
)

// storeOwner is the store's code set as an httpwire.Owner, built here since
// internal/store imports only bolttable and slogx. Its sentinels are
// named by their place in the set.
var storeOwner = func() *httpwire.Owner {
	o := &httpwire.Owner{Name: "store", Sentinels: make(map[string]error, len(store.Codes))}
	for i, c := range store.Codes {
		o.Sentinels[fmt.Sprintf("store[%d]", i)] = c.Err
		o.Codes = append(o.Codes, httpwire.OwnerCode{Err: c.Err, Code: errcode.Code(c.Code)})
	}
	return o
}()
