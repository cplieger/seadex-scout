package store_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/store"
)

// setClock is a clock a test moves by hand.
type setClock struct {
	at time.Time
	mu sync.Mutex
}

func (c *setClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *setClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = at
}

// A reset's moved-aside name is stamped on Options.Now.
func TestResetStampsOnItsClock(t *testing.T) {
	t0 := time.Date(2031, 6, 1, 9, 30, 0, 0, time.UTC)
	p := newPolicySchema(t, 1, 1, false)
	path := filepath.Join(t.TempDir(), "seadex-scout.db")
	st, err := store.Open(path, p.s, store.Options{Build: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	aside, err := store.Reset(path, p.s, store.Options{Build: "test", Now: func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filepath.Base(aside), ".corrupt-20310601T093000") {
		t.Errorf("Reset moved the file to %s, want a name stamped %v", aside, t0)
	}
}
