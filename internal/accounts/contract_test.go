package accounts_test

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/access/accesstest"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// files maps each store the contract was handed to its open file, so Reopen
// can close that file and open the same path again.
type files struct {
	byStore map[account.Store]*opened
	mu      sync.Mutex
}

func (f *files) add(o *opened) account.Store {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byStore[o.s] = o
	return o.s
}

func (f *files) of(t *testing.T, s account.Store) *opened {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.byStore[s]
	if !ok {
		t.Fatalf("Reopen got a store this test did not open: %T", s)
	}
	return o
}

// restarting is a faulty store run as the daemon runs it: after an unknown
// commit the store refuses every write and the process restarts, so the
// next Update runs on the file reopened. The contract's Tx variant reads
// through Update, and reads a failed write's absence there.
type restarting struct {
	*accounts.Store
	t       *testing.T
	o       *opened
	stopped atomic.Bool
}

func (r *restarting) Update(ctx context.Context, fn func(account.Tx) error) error {
	if r.stopped.CompareAndSwap(true, false) {
		r.o.close(r.t)
		r.o = openAt(r.t, r.o.path, store.Options{})
		r.Store = r.o.s
	}
	return r.Store.Update(ctx, fn)
}

func contractConfig(f *files) accesstest.ContractConfig {
	return accesstest.ContractConfig{
		NewFaulty: func(t *testing.T) (account.Store, accesstest.DurabilityFaults) {
			path := filepath.Join(t.TempDir(), "accounts.db")
			r := &restarting{t: t}
			o := openAt(t, path, store.Options{CommitFault: accounts.ArmedFault, OnCommitUnknown: func() { r.stopped.Store(true) }})
			r.o, r.Store = o, o.s
			arm := accounts.Arm(o.s)
			return r, accesstest.DurabilityFaults{
				BeforePublish: arm,
				Publishes: func() int {
					n, err := r.o.st.Commits(t.Context())
					if err != nil {
						t.Errorf("Commits: %v", err)
					}
					return int(n)
				},
			}
		},
		Reopen: func(t *testing.T, old account.Store) account.Store {
			o := f.of(t, old)
			o.close(t)
			return f.add(openAt(t, o.path, store.Options{}))
		},
	}
}

func TestStoreContract(t *testing.T) {
	f := &files{byStore: map[account.Store]*opened{}}
	accesstest.StoreContract(t, func(t *testing.T) account.Store { return f.add(openFresh(t)) }, contractConfig(f))
}
