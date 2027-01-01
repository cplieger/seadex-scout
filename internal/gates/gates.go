// Package gates owns the upstream gates, one callgate gate per rate unit
// built once for the process, and the gate_disables table their one
// DisableStore keeps.
package gates

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/feedscope"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The gate names, each its gate's Service.
const (
	Sonarr       = "sonarr"
	Radarr       = "radarr"
	ProwlarrNyaa = prowlarrPrefix + feedscope.Nyaa
	ProwlarrAB   = prowlarrPrefix + feedscope.AB
	SeaDex       = "seadex"
	AniList      = "anilist"
	GitHub       = "github"
)

const prowlarrPrefix = "prowlarr_"

// Prowlarr is the name of a Prowlarr feed scope's gate.
func Prowlarr(scope string) string { return prowlarrPrefix + scope }

var names = []string{Sonarr, Radarr, ProwlarrNyaa, ProwlarrAB, SeaDex, AniList, GitHub}

// fixed are the gates whose base is this program's own, so nobody can enter it again.
var fixed = []string{SeaDex, AniList, GitHub}

// assetHosts serve the animap release's assets after github.com redirects a
// download (mapread's own redirect allow list).
var assetHosts = []string{"https://release-assets.githubusercontent.com/", "https://objects.githubusercontent.com/"}

// arrWrites are the arr paths, under its base, whose POST is a write: a
// rescan or search command, and a grab.
var arrWrites = []string{"api/v3/command", "api/v5/command", "api/v3/release", "api/v5/release"}

// URLs are the entered URLs a gate's destinations follow; "" is a
// connection not set up, whose gate sends nowhere.
type URLs struct {
	Sonarr, Radarr         string
	NyaaTorznab, ABTorznab string
}

// Bases are the fixed upstreams' bases: their clients' own constants, or a
// test build's fakes.
type Bases struct {
	SeaDex, AniList string
	// AnimapReleases is the animap repository's releases subtree.
	AnimapReleases string
	// AnimapRecords is the API subtree mapread reads the repository's
	// release records from.
	AnimapRecords string
}

// Options builds the gates.
type Options struct {
	Store  *store.Store
	Logger *slog.Logger
	// OnState hears each gate's State change, a hold's end included.
	OnState func(gate string, s callgate.State)
	// AniListBudget is AniList's last reported figures, its one pool.
	AniListBudget func() []callgate.Pool
	Bases         Bases
	URLs          URLs
	// SeaDexSpacing and AniListSpacing space each gate's background starts;
	// zero spaces none.
	SeaDexSpacing  time.Duration
	AniListSpacing time.Duration
}

// Gates is the seven gates.
type Gates struct {
	gates    map[string]*callgate.Gate
	disables *disableStore
	opts     Options
}

// New builds the seven gates from o. A URL callgate refuses as a
// destination fails nothing: its gate sends nowhere, and one line says so.
func New(o *Options) (*Gates, error) {
	gs := &Gates{opts: *o, disables: &disableStore{st: o.Store}, gates: make(map[string]*callgate.Gate, len(names))}
	cfgs, refused := gs.configs(&o.URLs)
	for _, name := range names {
		g, err := callgate.New(cfgs[name])
		if err != nil {
			return nil, fmt.Errorf("gates: %s: %w", name, err)
		}
		gs.gates[name] = g
	}
	gs.tell(refused)
	return gs, nil
}

// Gate is name's gate, nil for a name that has none.
func (gs *Gates) Gate(name string) *callgate.Gate { return gs.gates[name] }

// State is name's gate's State, zero for a name that has none.
func (gs *Gates) State(name string) callgate.State {
	if g := gs.gates[name]; g != nil {
		return g.State()
	}
	return callgate.State{}
}

// DisabledAt is when name's gate turned key off, from its stored record;
// zero when no record names key.
func (gs *Gates) DisabledAt(ctx context.Context, name string, key masked.Secret) (time.Time, error) {
	recs, err := gs.disables.Disables(ctx, name)
	if err != nil {
		return time.Time{}, err
	}
	for _, r := range recs {
		ok, err := gs.disables.Verify(ctx, r.Fingerprint, key)
		if err != nil {
			return time.Time{}, err
		}
		if ok {
			return r.At, nil
		}
	}
	return time.Time{}, nil
}

// OfAddress is the gate each address in the settings is the destination of. What refused
// a key at the old address says nothing of it at the new one, also when the process ends
// before the save is in force.
var OfAddress = map[string]string{
	settings.SectionSonarr + ".url": Sonarr, settings.SectionRadarr + ".url": Radarr,
	settings.SectionIndexer + ".nyaa_torznab_url": ProwlarrNyaa, settings.SectionIndexer + ".ab_torznab_url": ProwlarrAB,
}

// tell names the addresses that a gate refuses. TestTheGateTakesWhatASaveTakes keeps
// that from happening.
func (gs *Gates) tell(refused []string) {
	for setting, gate := range OfAddress {
		if !slices.Contains(refused, gate) {
			continue
		}
		gs.opts.Logger.Error("settings.value.refused", "setting", setting, "detail", "an address in the settings cannot be used, so nothing is sent there; enter it again")
	}
}

// Reconfigure moves the gates onto urls, keeping their holds and pacing; a
// call already admitted keeps the destinations it was admitted under.
func (gs *Gates) Reconfigure(urls URLs) error {
	cfgs, refused := gs.configs(&urls)
	var errs []error
	for _, name := range names {
		if err := gs.gates[name].Reconfigure(cfgs[name]); err != nil {
			errs = append(errs, fmt.Errorf("gates: %s: %w", name, err))
		}
	}
	gs.tell(refused)
	return errors.Join(errs...)
}

// Candidate is a gate configured as gate name is, over the entered URL raw
// alone: a connection test of an address that is not saved runs on it, so
// every attempt and redirect hop stays inside raw. It shares no hold, count or
// record with name's gate and tells no observer.
func (gs *Gates) Candidate(name, raw string) (*callgate.Gate, error) {
	cfgs, _ := gs.configs(&URLs{Sonarr: raw, Radarr: raw, NyaaTorznab: raw, ABTorznab: raw})
	c := cfgs[name]
	// Its own service, so a passing Probe deletes no record of name's gate.
	c.Service, c.Observer = name+"_candidate", callgate.Observer{}
	return callgate.New(c)
}

// configs are the gates' configurations over u, and the gates that refuse their URL in it.
func (gs *Gates) configs(u *URLs) (cfgs map[string]callgate.Config, refused []string) {
	base := callgate.Config{Disables: gs.disables, Logger: gs.opts.Logger, Observer: callgate.Observer{State: gs.opts.OnState}}
	b := &gs.opts.Bases
	cfgs = make(map[string]callgate.Config, len(names))
	set := func(name string, classify func(error) callgate.Answer, entries []string) callgate.Config {
		c := base
		c.Service, c.Classify = name, classify
		var bad []int
		c.Destinations, bad = callgate.ParseDestinations(entries)
		if len(bad) > 0 && !slices.Contains(fixed, name) {
			refused = append(refused, name)
		}
		return c
	}
	for _, arr := range []struct{ name, url string }{{Sonarr, u.Sonarr}, {Radarr, u.Radarr}} {
		c := set(arr.name, arrwalk.GateAnswer, entered(arr.url))
		c.WriteOf = arrWriteOf(arr.url)
		cfgs[arr.name] = c
	}
	cfgs[ProwlarrNyaa] = set(ProwlarrNyaa, indexer.GateAnswer, entered(u.NyaaTorznab))
	cfgs[ProwlarrAB] = set(ProwlarrAB, indexer.GateAnswer, entered(u.ABTorznab))

	sd := set(SeaDex, httpAnswer, []string{subtree(strings.TrimSuffix(b.SeaDex, "/") + "/api")})
	sd.Spacing = gs.opts.SeaDexSpacing
	cfgs[SeaDex] = sd
	al := set(AniList, aniListAnswer(gs.opts.AniListBudget), []string{subtree(b.AniList)})
	al.Spacing, al.Budget, al.WriteOf = gs.opts.AniListSpacing, gs.opts.AniListBudget, aniListWriteOf
	cfgs[AniList] = al
	cfgs[GitHub] = set(GitHub, httpAnswer, append([]string{subtree(b.AnimapReleases), subtree(b.AnimapRecords)}, assetHosts...))
	return cfgs, refused
}

// entered is an entered URL's destination: its subtree with no query, none
// for a URL not set.
func entered(raw string) []string {
	if raw == "" {
		return nil
	}
	raw, _, _ = strings.Cut(raw, "?")
	return []string{subtree(raw)}
}

// subtree is raw with a "/" appended when its path has none, so a base
// "http://host/sonarr" admits /sonarr/ping and never /sonarrx.
func subtree(raw string) string {
	if strings.HasSuffix(raw, "/") {
		return raw
	}
	return raw + "/"
}

// arrWriteOf is an arr gate's WriteOf over the base raw names: a POST to one
// of arrWrites is a write, and every other unsafe attempt is unknown, which
// Act refuses before it is sent.
func arrWriteOf(raw string) func(*http.Request) (write, known bool) {
	var base string
	if u, err := url.Parse(subtree(raw)); err == nil {
		base = u.EscapedPath()
	}
	return func(r *http.Request) (write, known bool) {
		if r.Method != http.MethodPost || base == "" {
			return false, false
		}
		p := r.URL.EscapedPath()
		for _, w := range arrWrites {
			if p == base+w {
				return true, true
			}
		}
		return false, false
	}
}

// aniListWriteOf answers AniList's GraphQL POST, its every call, a read.
func aniListWriteOf(r *http.Request) (write, known bool) {
	return false, r.Method == http.MethodPost
}
