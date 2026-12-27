package main

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/envx"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/server"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// feedKeyEnv is SEADEX_SCOUT_FEED_KEY, read once at start and held in
// memory only.
type feedKeyEnv struct {
	value  string
	source envx.SecretSource
}

// readFeedKey reads SEADEX_SCOUT_FEED_KEY. An unreadable _FILE is logged by
// name and reads as unset, so it never fails boot.
func readFeedKey() feedKeyEnv {
	v, src, err := settings.SecretWithSource(settings.SecretFeedKey)
	if err != nil {
		slog.Error("secret unreadable; it reads as unset", "name", string(settings.SecretFeedKey), "reason", settings.SecretReadReason(err))
		return feedKeyEnv{source: envx.SecretSourceNone}
	}
	return feedKeyEnv{value: v, source: src}
}

// heldSecrets is the composition root's one in-memory copy of the stored
// secrets as Settings holds them: opened at start and swapped by each
// committed save that wrote one; the reads answer from it. Which key goes
// to which destination now is not its: the fetch configuration holds each
// key with its URLs (the arr keys, and the Indexer configuration's).
// Its Redactor holds every value this process has held, a replaced one
// included, since a call made with it may still be answering.
type heldSecrets struct {
	secrets map[settings.SecretName]settings.Secret
	red     *arrtext.Redactor
	feed    feedKeyEnv
	values  []string
	mu      sync.Mutex
}

func newHeldSecrets(stored map[settings.SecretName]settings.Secret, feed feedKeyEnv) *heldSecrets {
	h := &heldSecrets{secrets: maps.Clone(stored), feed: feed}
	if feed.value != "" {
		h.values = append(h.values, feed.value)
	}
	for _, name := range settings.StoredSecrets() {
		if v := h.secrets[name].Value; !v.IsZero() {
			h.values = append(h.values, v.Reveal())
		}
	}
	h.red = arrtext.New(h.values...)
	return h
}

// get is name's value now, zero while it is not set or unreadable.
func (h *heldSecrets) get(name settings.SecretName) masked.Secret {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.secrets[name].Value
}

// held is what the reads answer from now.
func (h *heldSecrets) held() server.Held {
	h.mu.Lock()
	defer h.mu.Unlock()
	return server.Held{Secrets: maps.Clone(h.secrets), Redactor: h.red}
}

// holds reports whether s carries a value this process has held.
func (h *heldSecrets) holds(s string) bool {
	h.mu.Lock()
	red := h.red
	h.mu.Unlock()
	return red.Holds(s)
}

// text is s through the Redactor held now, extra replaced too: the arr text
// rule (arrTextRule) every table stores arr-written text through, and the
// rule the indexer logs and stores Prowlarr text through, with an upstream's
// own wire credentials as extra (indexer.Upstreams.Redact). A commit that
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

// commit takes in a committed save's secrets.
func (h *heldSecrets) commit(outcomes []settings.SecretOutcome) {
	h.mu.Lock()
	defer h.mu.Unlock()
	grew := false
	for _, o := range outcomes {
		h.secrets[o.Name] = o.Secret
		if o.Change == settings.SecretReplaced {
			h.values, grew = append(h.values, o.Secret.Value.Reveal()), true
		}
	}
	if grew {
		h.red = arrtext.New(h.values...)
	}
}

// seedSecrets runs the start's secrets seed (settings.SeedSecrets) over
// vars, when set, and reads every stored secret. A failed seed is an ERROR
// and the start goes on with what the store holds; a store that cannot be
// read holds none.
func seedSecrets(ctx context.Context, db *store.Store, t *settings.Tables, vars settings.SecretVars, now func() time.Time) map[settings.SecretName]settings.Secret {
	var err error
	if vars != nil {
		err = db.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
			return t.SeedSecrets(tx, vars, now())
		})
	}
	switch {
	case err == nil, errors.Is(err, bolttable.ErrCommit), errors.Is(err, store.ErrStopping):
	default:
		slog.Error("the secrets seed failed; the start continues and the next start seeds again", "error", err)
	}
	var stored map[settings.SecretName]settings.Secret
	err = db.View(ctx, func(r *bolttable.ReadTx) (rerr error) {
		stored, rerr = t.Secrets(r)
		return rerr
	})
	if err != nil {
		slog.Error("the stored secrets could not be read; every secret reads as not set until a restart", "error", err)
		return map[settings.SecretName]settings.Secret{}
	}
	return stored
}
