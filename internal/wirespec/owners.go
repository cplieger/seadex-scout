package wirespec

import (
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/store"
)

// storeOwner is the store's code set as an httpwire.Owner, built here since
// internal/store imports no httpwire.
var storeOwner = func() *httpwire.Owner {
	o := &httpwire.Owner{Name: "store", Sentinels: make(map[string]error, len(store.Codes))}
	for _, c := range store.Codes {
		o.Sentinels[c.Name] = c.Err
		o.Codes = append(o.Codes, httpwire.OwnerCode{Err: c.Err, Code: errcode.Code(c.Code)})
	}
	return o
}()
