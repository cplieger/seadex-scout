// Temporary: removed in the first release one to two months after stable
// v3.0.0 (seadex-scout decisions `v2-seed-removal`).

package seedv2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The v2 files the seed reads, in the config directory.
const (
	ConfigFile    = "config.yaml"
	OverridesFile = "overrides.json"
)

// FeedKeyName names the feed key seeded from v2's indexer.feed_api_key.
const FeedKeyName = "from config.yaml"

// What became of v2's indexer.feed_api_key, as the seed's line names it.
const (
	// feedKeyStored: its hash is a feed key named FeedKeyName.
	feedKeyStored = "stored"
	// feedKeyEnv: it equals SEADEX_SCOUT_FEED_KEY, so nothing is stored.
	feedKeyEnv = "env"
)

// The variables an arr URL is seeded from when config.yaml sets none.
const (
	EnvSonarrURL = "SONARR_URL"
	EnvRadarrURL = "RADARR_URL"
)

// Deps is what Run seeds from and writes to.
type Deps struct {
	Store     *store.Store
	Settings  *settings.Tables
	Overrides *overrides.Tables
	FeedKeys  *feedkeys.Tables
	// LookupEnv reads the environment: config.yaml's ${VAR} references,
	// SONARR_URL and RADARR_URL.
	LookupEnv func(string) (string, bool)
	Now       func() time.Time
	// Dir is the directory v2 kept config.yaml and overrides.json in.
	Dir string
	// EnvFeedKey is SEADEX_SCOUT_FEED_KEY's value, "" while it is unset.
	EnvFeedKey string
}

// Run seeds the store once from the v2 files and the arr URL variables, when
// the file was created fresh and never restored, and holds no settings. It
// writes every part (one v2 did not set at its default), each override and
// the feed key through the same write functions the UI's saves call, in one
// seed.v2 write that logs what it did; a value v3 refuses stays at its
// default and is named in that line. ran is false when no seed was due. A
// failed write commits nothing, so the next start seeds again.
func Run(ctx context.Context, d *Deps) (ran bool, err error) {
	due, err := seedDue(ctx, d)
	if err != nil || !due {
		return false, err
	}
	p := gather(ctx, d)
	err = d.Store.Write(store.WithActor(ctx, store.ActorSeed), store.OpSeed, func(tx *store.Tx) error { return p.write(tx, d) })
	return err == nil, err
}

func seedDue(ctx context.Context, d *Deps) (bool, error) {
	var due bool
	err := d.Store.View(ctx, func(r *store.ReadTx) error {
		var err error
		if due, err = d.Store.SeedDue(r); err != nil || !due {
			return err
		}
		for _, name := range settings.Parts() {
			m, merr := d.Settings.Meta(r, name)
			if merr != nil {
				return merr
			}
			if m.Version != 0 {
				due = false
				return nil
			}
		}
		return nil
	})
	return due && err == nil, err
}

// partOverrides is the part a refused override record is named under.
const partOverrides = "overrides"

// What became of a v2 file the seed found.
const (
	fileRead       = "read"
	fileUnreadable = "unreadable"
)

// v2File is one v2 file the seed found and its state.
type v2File struct {
	name, state string
}

// refusal is one v2 value a v3 validator refused, left at its default: its
// path, led by its part ("overrides" for an override record), and the
// validator's code.
type refusal struct {
	field, code string
}

// plan is what the seed writes and logs, decided before its transaction
// opens.
type plan struct {
	feedKey   string
	feedHash  []byte
	files     []v2File
	parts     []settings.Part
	overrides []mapping.Record
	refused   []refusal
	envURLs   []string
	secrets   []string
}

func gather(ctx context.Context, d *Deps) *plan {
	p := &plan{}
	var raw, rawOverrides []byte
	if root, err := os.OpenRoot(d.Dir); err != nil {
		slog.Warn("v2 config directory unreadable; nothing from its files is seeded", "dir", d.Dir, "error", err)
	} else {
		raw = p.readFile(ctx, root, ConfigFile, maxConfigBytes)
		rawOverrides = p.readFile(ctx, root, OverridesFile, overrides.MaxFileBytes)
		_ = root.Close()
	}
	p.decide(raw, rawOverrides, d.LookupEnv, d.EnvFeedKey)
	return p
}

// decide plans the seed from the v2 files' bytes, nil for a file not read.
func (p *plan) decide(raw, rawOverrides []byte, lookup func(string) (string, bool), envFeedKey string) {
	var cfg *v2Config
	if raw != nil {
		c, err := decodeConfig(raw, lookup)
		if err != nil {
			p.unreadable(ConfigFile, err)
		} else {
			cfg = &c
		}
	}
	if rawOverrides != nil {
		p.planOverrides(rawOverrides)
	}
	p.planParts(cfg, lookup)
	if cfg != nil {
		for _, s := range cfg.secrets {
			p.secrets = append(p.secrets, string(s.fixed))
		}
		p.planFeedKey(cfg.file.Indexer.FeedAPIKey, envFeedKey)
	}
}

// planOverrides plans overrides.json's records, naming each refused one as
// overrides[i].field.
func (p *plan) planOverrides(raw []byte) {
	recs, refused, err := splitV2Overrides(raw)
	if err != nil {
		p.unreadable(OverridesFile, err)
		return
	}
	p.overrides = recs
	for _, r := range refused {
		field := partOverrides + "[" + strconv.Itoa(r.index) + "]"
		if r.field != "" {
			field += "." + r.field
		}
		p.refused = append(p.refused, refusal{field: field, code: r.code})
	}
}

// readFile reads one v2 file through filesafe.ReadBoundedInRoot and lists
// it as read; nil when it is missing or unreadable.
func (p *plan) readFile(ctx context.Context, root *os.Root, name string, limit int) []byte {
	data, err := filesafe.ReadBoundedInRoot(ctx, root, name, int64(limit))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		p.unreadable(name, err)
		return nil
	}
	p.files = append(p.files, v2File{name: name, state: fileRead})
	return data
}

// unreadable marks name unreadable. err carries no value from the file:
// decodeConfig's errors are yamlenv's sanitized ones, and
// splitV2Overrides' quote at most the one character the JSON decoder
// refused.
func (p *plan) unreadable(name string, err error) {
	slog.Warn("v2 file unreadable; nothing from it is seeded", "file", name, "error", err)
	i := slices.IndexFunc(p.files, func(f v2File) bool { return f.name == name })
	if i < 0 {
		p.files = append(p.files, v2File{name: name, state: fileUnreadable})
		return
	}
	p.files[i].state = fileUnreadable
}

// planFeedKey decides v2's inbound feed key: stored as its hash, or nothing
// when it is SEADEX_SCOUT_FEED_KEY's value, which the feed accepts already.
// An unexpanded reference is no key v2 served either.
func (p *plan) planFeedKey(key, envKey string) {
	switch {
	case key == "", key == "${"+string(settings.SecretFeedKey)+"}":
	case key == envKey:
		p.feedKey = feedKeyEnv
	case strings.Contains(key, "${"):
		p.refused = append(p.refused, refusal{field: "indexer.feed_api_key", code: settings.CodeInvalid})
	default:
		p.feedHash = feedKeyHash(key)
		p.feedKey = feedKeyStored
	}
}

// feedKeyHash is the hex SHA-256 of key, access.APIKeyHash's form: the feed
// key verifier compares a presented key's hash in that form.
func feedKeyHash(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return []byte(hex.EncodeToString(sum[:]))
}

func (p *plan) write(tx *store.Tx, d *Deps) error {
	now := d.Now()
	parts := make([]string, 0, len(p.parts))
	for _, part := range p.parts {
		if _, err := d.Settings.Apply(tx, part, 0, now); err != nil {
			return err
		}
		parts = append(parts, string(part.PartName()))
	}
	ids := make([]int, 0, len(p.overrides))
	for i := range p.overrides {
		o := &p.overrides[i]
		if _, err := d.Overrides.Apply(tx, &overrides.Save{Now: now, Body: mapping.RenderOverride(o), AniListID: o.AniListID}); err != nil {
			return err
		}
		ids = append(ids, o.AniListID)
	}
	if p.feedHash != nil {
		if _, err := d.FeedKeys.Create(tx, &feedkeys.New{Name: FeedKeyName, Hash: p.feedHash}, now); err != nil {
			return err
		}
	}
	level := slog.LevelInfo
	if len(p.refused) > 0 || len(p.secrets) > 0 {
		level = slog.LevelWarn
	}
	tx.Line(level, "v2 seed applied", p.attrs(parts, ids)...)
	return nil
}

// attrs names what the seed did, never a value.
func (p *plan) attrs(parts []string, overrideIDs []int) []any {
	files := make([]string, 0, len(p.files))
	for _, f := range p.files {
		files = append(files, f.name+":"+f.state)
	}
	refused := make([]string, 0, len(p.refused))
	for _, r := range p.refused {
		refused = append(refused, r.field+":"+r.code)
	}
	return []any{
		"files", files, "parts", parts, "overrides", overrideIDs, "refused", refused,
		"feed_key", p.feedKey, "env_urls", p.envURLs, "secrets_to_set", p.secrets,
	}
}
