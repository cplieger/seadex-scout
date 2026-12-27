package store_test

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

func TestCanonicalEncoding(t *testing.T) {
	t.Run("meta.store", func(t *testing.T) { storetest.CanonicalProperty[store.MetaStoreRow](t, nil) })
	t.Run("meta.seq", func(t *testing.T) { storetest.CanonicalProperty[store.MetaSeqRow](t, nil) })
}

type unsortedRow struct {
	Tags []string `json:"tags,omitempty"`
}

func (*unsortedRow) Canonicalize() {}

type keptEmptyRow struct {
	Tags []string `json:"tags"`
}

func (*keptEmptyRow) Canonicalize() {}

type nestedUnsortedRow struct {
	Parts []part `json:"parts,omitempty"`
}

type part struct {
	Groups []string `json:"groups,omitempty"`
	Name   string   `json:"name"`
}

func (*nestedUnsortedRow) Canonicalize() {}

func TestCanonicalCheckRefusesBrokenRows(t *testing.T) {
	t.Run("an unsorted slice", func(t *testing.T) {
		if err := storetest.Check(unsortedRow{Tags: []string{"b", "a"}}); err == nil {
			t.Error("Check accepted a slice whose order reaches the bytes")
		}
	})
	t.Run("a slice without omitempty", func(t *testing.T) {
		if err := storetest.Check(keptEmptyRow{Tags: []string{"a"}}); err == nil {
			t.Error("Check accepted a slice whose nil and empty values encode as null and []")
		}
	})
	t.Run("an unsorted slice inside a slice element", func(t *testing.T) {
		if err := storetest.Check(nestedUnsortedRow{Parts: []part{{Name: "x", Groups: []string{"b", "a"}}}}); err == nil {
			t.Error("Check accepted an unsorted slice nested in an element")
		}
	})
}
