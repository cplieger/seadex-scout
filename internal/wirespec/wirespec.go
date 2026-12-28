// Package wirespec is the HTTP and event-stream contract: the product table
// in httpwire's form, the one error catalog, the owner code sets each row
// reaches and the guard's codes. It is plain data that imports no generator:
// the server binds the table at run time, and ./gen renders the committed
// document and the TS client from it.
package wirespec

//go:generate go run ./gen

import (
	_ "embed"
	"reflect"
	"slices"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// productDocument is the committed document ./gen renders, the product
// table's WithSchema.
//
//go:embed openapi.gen.json
var productDocument []byte

// ProductDocument is the product table's committed OpenAPI document.
func ProductDocument() []byte { return slices.Clone(productDocument) }

// referencePage is the page people read, which ./gen renders from the same
// table.
//
//go:embed reference.gen.html
var referencePage []byte

// ReferencePage is the product table's committed reference page.
func ReferencePage() []byte { return slices.Clone(referencePage) }

// EventChanged is the stream's one event.
const EventChanged = "changed"

// events are the events.stream row's. The sse library's hello and keepalive
// are protocol, not events.
func events() []httpwire.Event {
	return []httpwire.Event{{Name: EventChanged, Data: reflect.TypeFor[wire.Changed]()}}
}
