package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/gates"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// TestASaveAnswersWhileAGateWaitsForTheStore: a gate holds its records lock
// while it waits for the store's turn, which a save of that gate's key
// holds. The save has to give the turn back before it takes the lock, or
// neither ever ends.
func TestASaveAnswersWhileAGateWaitsForTheStore(t *testing.T) {
	const limit = 20 * time.Second
	for name, tc := range map[string]struct {
		gate   string
		path   string
		secret settings.SecretName
		part   func(up *upstreamFakes) settings.Part
	}{
		"an arr's gate": {
			gate: gates.Sonarr, path: "sonarr.api_key", secret: settings.SecretSonarrAPIKey,
			part: func(up *upstreamFakes) settings.Part {
				return &settings.Connections{Sonarr: settings.Arr{Enabled: true, URL: up.sonarr.URL}}
			},
		},
		"Prowlarr's gate": {
			gate: gates.Prowlarr(feedscope.Nyaa), path: "prowlarr_key", secret: settings.SecretProwlarrKey,
			part: func(up *upstreamFakes) settings.Part {
				return &settings.Indexer{NyaaTorznabURL: up.prowlarr.URL + "/1/api"}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{feed: true})
			gate, gone, fresh := p.c.gates.Gate(tc.gate), masked.NewSecret("gone-key"), masked.NewSecret("saved-key")
			sum := sha256.Sum256([]byte(gone.Reveal()))
			p.write(t, func(tx *store.Tx) error {
				_, err := tx.Exec("insert into gate_disables (gate, fingerprint, reason, at) values (?, ?, 'refused', 0)", tc.gate, hex.EncodeToString(sum[:]))
				return err
			})

			ctx, cancel := context.WithCancel(t.Context())
			var forgets sync.WaitGroup
			defer forgets.Wait()
			defer cancel()
			var once sync.Once
			p.armed.atEnd = func(op string) {
				if op != settings.OpSave.Name {
					return
				}
				once.Do(func() {
					forgets.Go(func() { _ = gate.Forget(ctx, gone) })
					for !recordsLocked(ctx, gate) {
					}
				})
			}
			part, version := tc.part(up), p.settingsMeta(t, tc.part(up).PartName()).Version
			saved := make(chan error, 1)
			go func() {
				_, err := p.c.saveSettings(t.Context(), part, settings.SecretEdit{Set: map[string]masked.Secret{tc.path: fresh}}, version, &saveBy{})
				saved <- err
			}()
			select {
			case err := <-saved:
				if err != nil {
					t.Fatalf("the save = %v, want it saved", err)
				}
			case <-time.After(limit):
				t.Errorf("the save has not answered after %v, with the gate waiting for the store", limit)
				cancel()
				<-saved
				return
			}
			if !p.c.fetch.key(tc.secret).Equal(fresh) {
				t.Error("the save answered before its key was in force")
			}
			forgets.Wait()
			if at, err := p.c.gates.DisabledAt(t.Context(), tc.gate, gone); err != nil || !at.IsZero() {
				t.Errorf("the key the gate forgot = %v, %v, want no record left", at, err)
			}
		})
	}
}

// recordsLocked reports whether gate's records lock is held by another: a
// Forget that ends before it had the lock answers its context's own error,
// and one that had it wraps the store's.
func recordsLocked(ctx context.Context, gate interface {
	Forget(ctx context.Context, credential masked.Secret) error
},
) bool {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err := gate.Forget(ctx, masked.NewSecret("no-record"))
	return errors.Is(err, context.DeadlineExceeded) && errors.Unwrap(err) == nil
}
