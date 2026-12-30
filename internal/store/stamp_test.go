package store_test

import (
	"testing"

	"github.com/cplieger/seadex-scout/internal/store"
)

func TestStamp(t *testing.T) {
	first := store.Against{Tag: store.Unsaved, Attempt: "one"}
	s := store.Next(first)
	for name, c := range map[string]struct {
		a           store.Against
		here, stale bool
	}{
		"a save over the newest state":              {store.Against{Tag: s.Tag, Attempt: "two"}, false, false},
		"the same save sent again":                  {first, true, false},
		"another save over the state before":        {store.Against{Tag: store.Unsaved, Attempt: "two"}, false, true},
		"a save with no mark is never taken for it": {store.Against{Tag: store.Unsaved}, false, true},
		"the same mark over another state":          {store.Against{Tag: "other", Attempt: "one"}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			if here, stale := s.Judge(c.a); here != c.here || stale != c.stale {
				t.Errorf("Judge = here %v, stale %v, want %v, %v", here, stale, c.here, c.stale)
			}
		})
	}
	if again := store.Next(first); again.Tag == s.Tag {
		t.Error("two saves share a tag")
	}
	unmarked := store.Next(store.Against{Tag: "a"})
	if here, _ := unmarked.Judge(store.Against{Tag: "a"}); here {
		t.Error("a save with no mark passes for the one before it, which had none either")
	}
}
