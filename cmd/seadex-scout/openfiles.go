package main

import (
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/health/v2"
)

// openFiles are the files of key material that everybody on the machine can open. Nothing is said of
// a group or a user, which is somebody's choice, and nothing where the disk cannot show who can, as
// a share: sealed and httpserver write one line about that at each start.
type openFiles struct {
	found atomic.Pointer[[]health.Condition]
	busy  atomic.Bool
}

// The ids of data_reach_wide.
const (
	idKeyFile = "key_file:data"
	idTLS     = "tls:data"
)

// openLook bounds a look at a folder that does not answer. The one of before stands then.
const openLook = 10 * time.Second

// look judges the key file at keyPath and the private keys in the folder tls, at the time now.
func (o *openFiles) look(keyPath, tls string, now time.Time) {
	if !o.busy.CompareAndSwap(false, true) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer o.busy.Store(false)
		before, found := o.conditions(), []health.Condition{}
		for _, of := range []struct {
			id    string
			files []string
		}{{idKeyFile, []string{keyPath}}, {idTLS, []string{filepath.Join(tls, "root.pem"), filepath.Join(tls, "root.candidate.pem"), filepath.Join(tls, "leaf.pem")}}} {
			grant := openTo(of.files)
			if grant == "" {
				continue
			}
			c := health.Condition{Code: health.DataReachWide().Name, ID: of.id, Level: health.DataReachWide().Level, Since: now.UTC().Truncate(time.Second)}
			if i := slices.IndexFunc(before, func(b health.Condition) bool { return b.ID == of.id }); i >= 0 {
				c.Since = before[i].Since
			}
			c.Facts.SetText("path_kind", "data")
			c.Facts.SetText("grant", health.Text(grant))
			found = append(found, c)
		}
		o.found.Store(&found)
	}()
	select {
	case <-done:
	case <-time.After(openLook):
	}
}

// conditions are what the last look has found.
func (o *openFiles) conditions() []health.Condition {
	if all := o.found.Load(); all != nil {
		return *all
	}
	return nil
}

// openTo is the word of grantToAll for the first of files that lies open in an open folder, "" for
// none.
func openTo(files []string) string {
	for _, file := range files {
		if grantToAll(filepath.Dir(file)) == "" {
			continue
		}
		if grant := grantToAll(file); grant != "" {
			return grant
		}
	}
	return ""
}

// grantToAll is the word of data_reach_wide for what lets everybody on the machine into the file or
// the folder at path, "" where nothing is shown to.
func grantToAll(path string) string {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	r, err := filesafe.ReachOf(f)
	switch {
	case err != nil || r == nil || r.Kind == filesafe.ReachUnproven:
		return ""
	case r.Principals&filesafe.PrincipalEveryone != 0:
		return "acl_everyone"
	case r.Principals&filesafe.PrincipalOtherBits != 0:
		return "other"
	}
	return ""
}
