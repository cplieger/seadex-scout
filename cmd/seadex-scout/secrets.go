package main

import (
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// heldSecrets is the composition root's one in-memory copy of the stored
// secrets as Settings holds them: opened at start and again after each save; the reads answer from it. Which key goes
// to which destination now is not its: the fetch configuration holds each
// key with its URLs (the arr keys, and the Indexer configuration's).
// Its Redactor holds every value this process has held, a replaced one
// included, since a call made with it may still be answering.
type heldSecrets struct {
	secrets map[settings.SecretName]settings.Secret
	red     *arrtext.Redactor
	values  []string
	mu      sync.Mutex
}

func newHeldSecrets(stored map[settings.SecretName]settings.Secret) *heldSecrets {
	h := &heldSecrets{red: arrtext.New()}
	h.take(stored)
	return h
}

// held is what the reads answer from now.
func (h *heldSecrets) held() server.Held {
	h.mu.Lock()
	defer h.mu.Unlock()
	return server.Held{Secrets: maps.Clone(h.secrets), Redactor: h.red}
}

// text is s through the Redactor held now, extra replaced too: the arr text
// rule (arrTextRule) every table stores arr-written text through, and the
// rule the indexer logs and stores Prowlarr text through, with an upstream's
// own wire credentials as extra (indexer.Upstreams.Redact). A save that
// replaces a secret swaps the Redactor before the fetch configuration sends
// the new value, so a reply that quotes it is stored redacted.
func (h *heldSecrets) text(s string, extra ...string) string {
	h.mu.Lock()
	red := h.red
	h.mu.Unlock()
	return red.Text(s, extra...)
}

// arrTextRule is the one rule arr-written text is stored through. The
// schema's tables take its redact before the store opens; compose binds it
// to the held secrets right after it reads them from the opened store.
// Before that, as in the start transaction's close of an interrupted grab
// and in a store command, no secret is held, so it is Text over none: URLs
// are still cut, and text already stored is kept.
type arrTextRule struct {
	held atomic.Pointer[heldSecrets]
}

func (a *arrTextRule) bind(h *heldSecrets) { a.held.Store(h) }

// redact is s as a table stores it (arrwalk.Redact): arrtext's Text over
// every secret the process has held.
func (a *arrTextRule) redact(s string) string {
	h := a.held.Load()
	if h == nil {
		var none arrtext.Redactor
		return none.Text(s)
	}
	return h.text(s)
}

// take takes in the secrets as they are after a save.
func (h *heldSecrets) take(secrets map[settings.SecretName]settings.Secret) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.secrets = maps.Clone(secrets)
	had := len(h.values)
	for _, name := range settings.SecretNames() {
		if v := h.secrets[name].Value; !v.IsZero() && !slices.Contains(h.values, v.Reveal()) {
			h.values = append(h.values, v.Reveal())
		}
	}
	if len(h.values) > had {
		h.red = arrtext.New(h.values...)
	}
}
