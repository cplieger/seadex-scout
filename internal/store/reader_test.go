package store_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
)

// TestReaderCannotWrite holds the read-only handle's method set: no method
// named Write*, none returning the *store.Store.
func TestReaderCannotWrite(t *testing.T) {
	typ := reflect.TypeFor[*store.Reader]()
	storeType := reflect.TypeFor[*store.Store]()
	if typ.NumMethod() == 0 {
		t.Fatal("*store.Reader has no methods")
	}
	for m := range typ.Methods() {
		if strings.HasPrefix(m.Name, "Write") {
			t.Errorf("(*store.Reader).%s writes", m.Name)
		}
		for out := range m.Type.Outs() {
			if out == storeType {
				t.Errorf("(*store.Reader).%s returns the *store.Store", m.Name)
			}
		}
	}
}
