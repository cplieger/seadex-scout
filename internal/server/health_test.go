package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/httpclient"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/inputs"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/telemetry"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// seedHealth stores Sonarr's walk Failing on the leaky 500 with one series
// unread, Radarr OK, an ended Sonarr episode from 100 days ago and one from
// 10 days ago, and an indexer listener with one expected caller.
func seedHealth(t *testing.T, f *readsFixture) {
	t.Helper()
	old, recent := readsT0.Add(-100*24*time.Hour), readsT0.Add(-10*24*time.Hour)
	for _, at := range []time.Time{old, recent} {
		f.write(t, func(tx *store.Tx) error {
			_, err := f.rd.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkFailed}, leakyFailure(), at)
			return err
		})
		f.write(t, func(tx *store.Tx) error {
			_, err := f.rd.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}, nil, at.Add(time.Hour))
			return err
		})
	}
	f.write(t, func(tx *store.Tx) error {
		facts := healthstate.ArrFacts{
			Configured: true, Walk: healthstate.WalkFailed, UnreadMore: 4,
			Unread: []healthstate.SeriesFailure{{ArrID: 501, Failure: *leakyFailure()}},
		}
		if _, err := f.rd.Health.ObserveArr(tx, "sonarr", facts, leakyFailure(), readsT0); err != nil {
			return err
		}
		_, err := f.rd.Health.ObserveArr(tx, "radarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}, nil, readsT0)
		return err
	})
	recorded := readsT0.Add(-2 * time.Hour)
	f.write(t, func(tx *store.Tx) error {
		ix := &settings.Indexer{
			NyaaTorznabURL:  "http://prowlarr:9696/1/api",
			ExpectedCallers: []settings.ExpectedCaller{{Arr: "sonarr", Route: settings.RouteProwlarr, EnvKey: true}},
		}
		_, err := f.rd.Settings.Apply(tx, ix, 0, recorded)
		return err
	})
	read := readsT0.Add(-time.Hour)
	f.write(t, func(tx *store.Tx) error {
		pair := healthstate.PairID{Class: "tv", EnvKey: true}
		_, err := f.rd.Health.ObserveIndexer(tx, &healthstate.IndexerFacts{
			Now: readsT0, Configured: true,
			Pairs:   []healthstate.ReadPair{{ID: pair, Reads: []time.Time{read}}},
			Callers: []healthstate.CallerFacts{{Arr: "sonarr", RecordedAt: recorded, Pair: pair, Reads: []time.Time{read}}},
		}, []string{"tv"})
		return err
	})
}

func componentByID(cs []wire.Component, id string) *wire.Component {
	for i := range cs {
		if cs[i].ID == id {
			return &cs[i]
		}
	}
	return nil
}

func TestHealthRead(t *testing.T) {
	f := newReadsFixture(t)
	seedHealth(t, f)
	var got wire.Health
	if w := f.get(t, "/api/v1/health", &got); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health = %d %s", w.Code, w.Body)
	}
	t.Run("every observed component and the store", func(t *testing.T) {
		for _, id := range []string{"arr:sonarr", "arr:radarr", "indexer", "store"} {
			if componentByID(got.Components, id) == nil {
				t.Errorf("no component %s in %+v", id, got.Components)
			}
		}
	})
	t.Run("a failing arr with its open episode and failure cut to the host", func(t *testing.T) {
		c := componentByID(got.Components, "arr:sonarr")
		if c == nil {
			t.Fatal("no arr:sonarr")
		}
		if c.Kind != wire.ComponentArr || c.Arr != wire.ArrSonarr || c.State != wire.HealthFailing || c.Reason != "walk_failed" {
			t.Errorf("component = %+v", c)
		}
		if c.Failure == nil || c.Failure.Detail != cutDetail {
			t.Errorf("failure = %+v, want detail %q", c.Failure, cutDetail)
		}
		if c.Episode == nil || c.Episode.Ended != nil || c.Episode.Failure == nil || c.Episode.Failure.Detail != cutDetail {
			t.Errorf("episode = %+v", c.Episode)
		}
		if c.Since == nil || !c.Since.Equal(readsT0) {
			t.Errorf("since = %v, want %v", c.Since, readsT0)
		}
	})
	t.Run("an OK component has no episode", func(t *testing.T) {
		if c := componentByID(got.Components, "arr:radarr"); c == nil || c.State != wire.HealthOK || c.Episode != nil || c.Failure != nil {
			t.Errorf("radarr = %+v", c)
		}
	})
	t.Run("the store from its in-memory facts", func(t *testing.T) {
		if c := componentByID(got.Components, "store"); c == nil || c.Kind != wire.ComponentStore || c.State != wire.HealthOK {
			t.Errorf("store = %+v", c)
		}
	})
	t.Run("no passkey crosses", func(t *testing.T) {
		if w := f.get(t, "/api/v1/health", nil); strings.Contains(w.Body.String(), passkeySentinel) {
			t.Errorf("the answer carries the passkey: %s", w.Body)
		}
	})
}

func (f *readsFixture) detail(t *testing.T, id string) wire.HealthDetail {
	t.Helper()
	var d wire.HealthDetail
	if w := f.get(t, "/api/v1/health/"+url.PathEscape(id), &d); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health/%s = %d %s", id, w.Code, w.Body)
	}
	return d
}

func TestHealthDetailRead(t *testing.T) {
	f := newReadsFixture(t)
	seedHealth(t, f)
	t.Run("an arr's episodes of the last 90 days, newest first", func(t *testing.T) {
		d := f.detail(t, "arr:sonarr")
		if len(d.Episodes) != 2 {
			t.Fatalf("episodes = %+v, want the open one and the one 10 days ago", d.Episodes)
		}
		if d.Episodes[0].Ended != nil || d.Episodes[1].Ended == nil {
			t.Errorf("order = %+v, want the open episode first", d.Episodes)
		}
		if want := readsT0.Add(-10 * 24 * time.Hour); !d.Episodes[1].Started.Equal(want) {
			t.Errorf("older episode started %v, want %v", d.Episodes[1].Started, want)
		}
		if d.Component.State != wire.HealthFailing || d.Indexer != nil {
			t.Errorf("component = %+v, indexer = %+v", d.Component, d.Indexer)
		}
	})
	t.Run("an arr's unread series with their failures", func(t *testing.T) {
		d := f.detail(t, "arr:sonarr")
		if d.Walk == nil || d.Walk.UnreadMore != 4 || len(d.Walk.Unread) != 1 || d.Walk.Unread[0].ArrID != 501 {
			t.Fatalf("walk = %+v", d.Walk)
		}
		if fl := d.Walk.Unread[0].Failure; fl == nil || fl.Code != wire.ArrStatus || strings.Contains(fl.Detail, passkeySentinel) {
			t.Errorf("unread failure = %+v", fl)
		}
	})
	t.Run("the indexer listener's callers and pairs", func(t *testing.T) {
		d := f.detail(t, "indexer")
		if d.Indexer == nil || len(d.Indexer.Callers) != 1 || len(d.Indexer.Pairs) != 1 {
			t.Fatalf("indexer = %+v", d.Indexer)
		}
		c, p := d.Indexer.Callers[0], d.Indexer.Pairs[0]
		read := readsT0.Add(-time.Hour)
		if c.Arr != wire.ArrSonarr || c.Route != settings.RouteProwlarr || c.Key != 0 || c.LastRead == nil || !c.LastRead.Equal(read) {
			t.Errorf("caller = %+v", c)
		}
		if c.State != string(healthstate.CallerReadOnce) {
			t.Errorf("caller state = %s, want %s", c.State, healthstate.CallerReadOnce)
		}
		if p.Class != "tv" || p.Key != 0 || !p.LastRead.Equal(read) {
			t.Errorf("pair = %+v", p)
		}
	})
	t.Run("the SeaDex component counts the tags the census left out", func(t *testing.T) {
		if d := f.detail(t, "seadex"); d.SeaDex == nil || d.SeaDex.TagsDropped != 0 {
			t.Fatalf("before a catalogue, seadex = %+v, want no tag dropped", d.SeaDex)
		}
		census := make([]inputs.TagCount, inputs.MaxTags+3)
		for i := range census {
			census[i] = inputs.TagCount{Tag: fmt.Sprintf("tag %03d", i), Label: "T", Torrents: len(census) - i}
		}
		f.write(t, func(tx *store.Tx) error {
			if err := f.rd.Inputs.ReplaceCatalogue(tx, nil, 0, readsT0); err != nil {
				return err
			}
			return f.rd.Inputs.ApplyCensus(tx, census, func(string) bool { return false }, readsT0)
		})
		if d := f.detail(t, "seadex"); d.SeaDex == nil || d.SeaDex.TagsDropped != 3 {
			t.Errorf("seadex = %+v, want 3 tags dropped", d.SeaDex)
		}
	})
	t.Run("the store component", func(t *testing.T) {
		if d := f.detail(t, "store"); d.Component.Kind != wire.ComponentStore || d.Episodes == nil {
			t.Errorf("store = %+v", d)
		}
	})
	t.Run("a configured tracker nothing has observed is unknown", func(t *testing.T) {
		d := f.detail(t, "prowlarr:nyaa")
		if c := d.Component; c.ID != "prowlarr:nyaa" || c.Kind != wire.ComponentProwlarr || c.State != wire.HealthUnknown || c.Episode != nil || c.Since != nil {
			t.Errorf("component = %+v", c)
		}
	})
	for _, id := range []string{"arr:lidarr", "prowlarr:ab", "nonsense", "scout:x"} {
		t.Run(id+" is not found", func(t *testing.T) {
			assertHealthNotFound(t, f, id)
		})
	}
}

func assertHealthNotFound(t *testing.T, f *readsFixture, id string) {
	t.Helper()
	w := f.get(t, "/api/v1/health/"+url.PathEscape(id), nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/health/%s = %d %s, want 404", id, w.Code, w.Body)
	}
	if env := decodeEnvelope(t, w.Body); env.Code != wire.CodeNotFound {
		t.Errorf("code = %s", env.Code)
	}
}

// TestHealthDetailUnobserved pins the 404 rule: an id the current
// configuration holds answers its state, Unknown before its first
// observation, and only an id outside it is not found.
func TestHealthDetailUnobserved(t *testing.T) {
	t.Run("a configured component answers unknown", func(t *testing.T) {
		f := newReadsFixture(t)
		f.write(t, func(tx *store.Tx) error {
			if _, err := f.rd.Settings.Apply(tx, &settings.Connections{Sonarr: settings.Arr{URL: "http://sonarr:8989", Enabled: true}}, 0, readsT0); err != nil {
				return err
			}
			_, err := f.rd.Settings.Apply(tx, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api"}, 0, readsT0)
			return err
		})
		for _, tc := range []struct {
			id   string
			kind wire.ComponentKind
			arr  wire.Arr
		}{
			{"arr:sonarr", wire.ComponentArr, wire.ArrSonarr},
			{"arr_watch:sonarr", wire.ComponentArrWatch, wire.ArrSonarr},
			{"prowlarr:nyaa", wire.ComponentProwlarr, ""},
			{"indexer", wire.ComponentIndexer, ""},
			{"scout", wire.ComponentScout, ""},
			{"credentials", wire.ComponentCredentials, ""},
		} {
			d := f.detail(t, tc.id)
			if c := d.Component; c.ID != tc.id || c.Kind != tc.kind || c.Arr != tc.arr || c.State != wire.HealthUnknown || c.Episode != nil {
				t.Errorf("%s: component = %+v", tc.id, c)
			}
		}
		for _, id := range []string{"arr:radarr", "arr_watch:radarr", "prowlarr:ab"} {
			assertHealthNotFound(t, f, id)
		}
	})
	t.Run("with Nyaa unset, its Prowlarr component is not found", func(t *testing.T) {
		f := newReadsFixture(t)
		f.write(t, func(tx *store.Tx) error {
			_, err := f.rd.Settings.Apply(tx, &settings.Indexer{ABTorznabURL: "http://prowlarr:9696/2/api"}, 0, readsT0)
			return err
		})
		assertHealthNotFound(t, f, "prowlarr:nyaa")
		if d := f.detail(t, "prowlarr:ab"); d.Component.State != wire.HealthUnknown {
			t.Errorf("prowlarr:ab = %+v", d.Component)
		}
	})
}

// gateReads is a Reads.Gates answering g.
func gateReads(g *healthstate.GateReads) func(context.Context) *healthstate.GateReads {
	return func(context.Context) *healthstate.GateReads { return g }
}

// TestHealthDetailCredentials: the credentials detail lists each outbound
// secret by the part and path that set it, set or not, with the verdict of
// the key its gates send, and the inbound signals.
func TestHealthDetailCredentials(t *testing.T) {
	sonarr, prowlarr := string(settings.SecretSonarrAPIKey), string(settings.SecretProwlarrKey)
	offAt, waitUntil := readsT0.Add(-2*time.Hour), readsT0.Add(5*time.Minute)
	set := settings.Secret{Value: masked.NewSecret(keySentinel), State: settings.SecretSet}
	t.Run("each outbound secret's state and verdict", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretSonarrAPIKey: set, settings.SecretProwlarrKey: set})
		f.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			sonarr:   {Code: callgate.StateCredentialWait, Until: waitUntil, Upstream: "arr:sonarr"},
			prowlarr: {Code: callgate.StateCredentialDisabled, At: offAt, Upstream: "prowlarr:nyaa"},
		}})
		f.write(t, func(tx *store.Tx) error {
			_, err := f.rd.Health.ObserveFeedRejections(tx, 3, readsT0)
			return err
		})
		d := f.detail(t, "credentials")
		if d.Component.State != wire.HealthFailing || d.Component.Reason != "credential_disabled" || d.Component.Since != nil || d.Credentials == nil {
			t.Fatalf("detail = %+v, want Failing credential_disabled from the gate, with no stored since, and its credentials facts", d)
		}
		c := d.Credentials
		if c.FeedRejected24h != 3 {
			t.Errorf("feed rejections = %d, want 3", c.FeedRejected24h)
		}
		var paths []string
		for i := range c.Secrets {
			paths = append(paths, c.Secrets[i].Part+"."+c.Secrets[i].Path)
		}
		if want := []string{"connections.sonarr.api_key", "connections.radarr.api_key", "indexer.prowlarr_key", "indexer.ab_passkey"}; !slices.Equal(paths, want) {
			t.Fatalf("secrets = %v, want the outbound secrets %v", paths, want)
		}
		son, rad, pro, ab := c.Secrets[0], c.Secrets[1], c.Secrets[2], c.Secrets[3]
		if son.State != wire.SecretSet || son.DisabledAt != nil || son.Upstream != "arr:sonarr" ||
			son.Verdict != wire.KeyCredentialWait || son.Until == nil || !son.Until.Equal(waitUntil) {
			t.Errorf("sonarr = %+v, want set, waiting until %v", son, waitUntil)
		}
		if pro.State != wire.SecretSet || pro.Upstream != "prowlarr:nyaa" ||
			pro.Verdict != wire.KeyCredentialDisabled || pro.DisabledAt == nil || !pro.DisabledAt.Equal(offAt) || pro.Until != nil {
			t.Errorf("prowlarr key = %+v, want set and turned off at %v by prowlarr:nyaa's gate", pro, offAt)
		}
		for _, s := range []wire.CredentialSecret{rad, ab} {
			if s.State != wire.SecretNotSet || s.Verdict != "" || s.DisabledAt != nil || s.Upstream != "" {
				t.Errorf("%s = %+v, want not set and nothing more: no gate sends it", s.Path, s)
			}
		}
	})
	t.Run("an accepted key, a key no gate binds and an unreadable key", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{
			settings.SecretRadarrAPIKey: set, settings.SecretABPasskey: set, settings.SecretSonarrAPIKey: {State: settings.SecretUnreadable},
		})
		f.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			string(settings.SecretRadarrAPIKey): {Upstream: "arr:radarr"},
		}})
		d := f.detail(t, "credentials")
		if d.Credentials == nil || len(d.Credentials.Secrets) != 4 {
			t.Fatalf("detail = %+v", d)
		}
		if son := d.Credentials.Secrets[0]; son.State != wire.SecretUnreadable || son.Verdict != "" {
			t.Errorf("sonarr = %+v, want unreadable with no verdict: no key of it is sent", son)
		}
		if rad := d.Credentials.Secrets[1]; rad.State != wire.SecretSet || rad.Verdict != wire.KeyAccepted || rad.Upstream != "arr:radarr" {
			t.Errorf("radarr = %+v, want set and accepted at arr:radarr's gate", rad)
		}
		if ab := d.Credentials.Secrets[3]; ab.State != wire.SecretSet || ab.Verdict != "" || ab.Upstream != "" {
			t.Errorf("passkey = %+v, want set with no verdict: no gate sends it", ab)
		}
	})
	t.Run("a key cleared in Settings that its gates still send keeps its verdict", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretProwlarrKey: {State: settings.SecretNotSet}})
		f.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			prowlarr: {Code: callgate.StateCredentialDisabled, At: offAt, Upstream: "prowlarr:nyaa"},
		}})
		d := f.detail(t, "credentials")
		if d.Credentials == nil || len(d.Credentials.Secrets) != 4 {
			t.Fatalf("detail = %+v", d)
		}
		if pro := d.Credentials.Secrets[2]; pro.State != wire.SecretNotSet || pro.Verdict != wire.KeyCredentialDisabled || pro.DisabledAt == nil || !pro.DisabledAt.Equal(offAt) {
			t.Errorf("prowlarr key = %+v, want not set and turned off at %v: the key bound at start is still sent", pro, offAt)
		}
	})
	t.Run("with no gates, every outbound secret's state", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretRadarrAPIKey: set})
		d := f.detail(t, "credentials")
		if rad := d.Credentials.Secrets[1]; rad.State != wire.SecretSet || rad.Verdict != "" {
			t.Errorf("radarr = %+v, want set with no verdict", rad)
		}
	})
}

// TestHealthGates: each upstream component carries its gate's state read
// when the answer is built, AniList's with its pool, and a Prowlarr scope,
// SeaDex and AniList are judged by it.
func TestHealthGates(t *testing.T) {
	until, reset := readsT0.Add(2*time.Minute), readsT0.Add(10*time.Minute)
	f := newReadsFixture(t)
	seedHealth(t, f)
	f.write(t, func(tx *store.Tx) error {
		if _, err := f.rd.Health.ObserveProwlarr(tx, "nyaa", &healthstate.ProwlarrFacts{Configured: true, Observed: true, Successes: 1}, readsT0); err != nil {
			return err
		}
		_, err := f.rd.Health.ObserveSeaDex(tx, healthstate.SeaDexFacts{Observed: true}, readsT0)
		return err
	})
	held := callgate.State{Health: callgate.HealthDegraded, Code: callgate.StateSlowed, Until: until}
	f.rd.Gates = gateReads(&healthstate.GateReads{Gates: map[string]callgate.State{
		"arr:sonarr": held, "arr_watch:sonarr": held, "arr:radarr": {Health: callgate.HealthOK},
		"prowlarr:nyaa": {Health: callgate.HealthDisabled, Code: callgate.StateCredentialDisabled},
		"seadex":        {Health: callgate.HealthOK},
		"anilist": {Health: callgate.HealthDegraded, Code: callgate.StateUnreachable, Until: until, Pools: []callgate.PoolState{
			{Name: "anilist", Health: callgate.HealthOK, Reset: reset, Remaining: 84, Limit: 90, Reported: true},
		}},
		"mapping": {Health: callgate.HealthOK},
	}})
	var h wire.Health
	if w := f.get(t, "/api/v1/health", &h); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health = %d %s", w.Code, w.Body)
	}

	son := componentByID(h.Components, "arr:sonarr")
	if son == nil || son.Gate == nil || son.Gate.Health != wire.GateDegraded || son.Gate.Code != wire.GateSlowed ||
		son.Gate.Until == nil || !son.Gate.Until.Equal(until) || son.Gate.Pool != nil {
		t.Fatalf("arr:sonarr = %+v, want its gate slowed until %v", son, until)
	}
	if son.State != wire.HealthFailing || son.Reason != "walk_failed" {
		t.Errorf("arr:sonarr = %s %s, want its walk's verdict: the gate never judges an arr", son.State, son.Reason)
	}
	if rad := componentByID(h.Components, "arr:radarr"); rad == nil || rad.Gate == nil || rad.Gate.Health != wire.GateOK || rad.Gate.Until != nil || rad.Gate.Code != "" {
		t.Errorf("arr:radarr = %+v, want an ok gate with nothing more", rad)
	}
	if pro := componentByID(h.Components, "prowlarr:nyaa"); pro == nil || pro.State != wire.HealthFailing || pro.Reason != "credential_disabled" ||
		pro.Since != nil || pro.Gate == nil || pro.Gate.Code != wire.GateCredentialDisabled {
		t.Errorf("prowlarr:nyaa = %+v, want Failing credential_disabled from its gate", pro)
	}
	if sd := componentByID(h.Components, "seadex"); sd == nil || sd.State != wire.HealthOK || sd.Gate == nil || sd.Gate.Health != wire.GateOK || sd.Gate.Pool != nil {
		t.Errorf("seadex = %+v, want OK with an ok gate and no pool", sd)
	}
	if ix := componentByID(h.Components, "indexer"); ix == nil || ix.Gate != nil {
		t.Errorf("indexer = %+v, want no gate: no upstream call goes through one", ix)
	}

	d := f.detail(t, "anilist")
	al := d.Component
	if al.State != wire.HealthDegraded || al.Reason != "cooling" || al.Gate == nil || al.Gate.Code != wire.GateUnreachable {
		t.Fatalf("anilist = %+v, want Degraded while its gate cools", al)
	}
	if p := al.Gate.Pool; p == nil || !p.Reported || p.Remaining != 84 || p.Limit != 90 || p.Reset == nil || !p.Reset.Equal(reset) {
		t.Errorf("anilist pool = %+v, want 84 of 90 left, resetting at %v", p, reset)
	}
	if m := f.detail(t, "mapping").Component; m.Gate == nil || m.Gate.Health != wire.GateOK {
		t.Errorf("mapping = %+v, want the github gate's state", m)
	}

	t.Run("AniList before its first answer reports no figures", func(t *testing.T) {
		f.rd.Gates = gateReads(&healthstate.GateReads{Gates: map[string]callgate.State{"anilist": {Health: callgate.HealthOK}}})
		if p := f.detail(t, "anilist").Component.Gate.Pool; p == nil || p.Reported || p.Remaining != 0 || p.Limit != 0 || p.Reset != nil {
			t.Errorf("pool = %+v, want reported false and no figures", p)
		}
	})
	t.Run("a component nothing stored is listed once its gate judges it", func(t *testing.T) {
		g := newReadsFixture(t)
		g.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretSonarrAPIKey: {Value: masked.NewSecret(keySentinel), State: settings.SecretSet}})
		g.rd.Gates = gateReads(&healthstate.GateReads{
			Gates: map[string]callgate.State{"seadex": {Health: callgate.HealthOK}, "anilist": held},
			Keys:  map[string]healthstate.KeyRead{string(settings.SecretSonarrAPIKey): {Code: callgate.StateCredentialDisabled, Upstream: "arr:sonarr"}},
		})
		var h wire.Health
		if w := g.get(t, "/api/v1/health", &h); w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/health = %d %s", w.Code, w.Body)
		}
		var ids []string
		for i := range h.Components {
			ids = append(ids, h.Components[i].ID)
		}
		if want := []string{"anilist", "credentials", "store"}; !slices.Equal(ids, want) {
			t.Errorf("components = %v, want %v: an unstored component its gate leaves unknown is not listed", ids, want)
		}
		if c := componentByID(h.Components, "credentials"); c == nil || c.State != wire.HealthFailing || c.Reason != "credential_disabled" {
			t.Errorf("credentials = %+v, want Failing credential_disabled before any credentials observation", c)
		}
	})
	t.Run("with no gates no component carries one", func(t *testing.T) {
		f.rd.Gates = nil
		if c := f.detail(t, "arr:sonarr").Component; c.Gate != nil {
			t.Errorf("arr:sonarr = %+v, want no gate", c)
		}
	})
}

// TestHealthDetailProwlarr: a Prowlarr scope's detail carries its stored
// call facts.
func TestHealthDetailProwlarr(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Settings.Apply(tx, &settings.Indexer{NyaaTorznabURL: "http://prowlarr:9696/1/api", ABTorznabURL: "http://prowlarr:9696/2/api"}, 0, readsT0)
		return err
	})
	last := readsT0.Add(-30 * time.Minute)
	f.write(t, func(tx *store.Tx) error {
		if _, err := f.rd.Health.ObserveProwlarr(tx, "nyaa", &healthstate.ProwlarrFacts{
			LastAt: last, Failures: map[string]int{indexer.ClassUnavailable: 1, indexer.ClassCredentials: 2},
			LastClass: indexer.ClassCredentials, LastError: "401 Unauthorized", Successes: 5,
			Latency: 1500 * time.Millisecond, Configured: true, Observed: true,
		}, readsT0); err != nil {
			return err
		}
		_, err := f.rd.Health.ObserveProwlarr(tx, "ab", &healthstate.ProwlarrFacts{
			LastAt: last, HarvestLatch: indexer.LatchNoProgress, Successes: 1, Configured: true, Observed: true,
		}, readsT0)
		return err
	})
	t.Run("a refused key's facts", func(t *testing.T) {
		d := f.detail(t, "prowlarr:nyaa")
		p := d.Prowlarr
		if d.Component.State != wire.HealthDegraded || p == nil {
			t.Fatalf("detail = %+v, want Degraded with its Prowlarr facts", d)
		}
		want := []wire.ProwlarrFailures{{Class: wire.ProwlarrCredentials, Count: 2}, {Class: wire.ProwlarrUnavailable, Count: 1}}
		if !slices.Equal(p.Failures, want) {
			t.Errorf("failures = %+v, want %+v by class", p.Failures, want)
		}
		if p.LastAt == nil || !p.LastAt.Equal(last) || p.LastClass != wire.ProwlarrCredentials || p.LastError != "401 Unauthorized" ||
			p.Successes != 5 || p.LatencyMS != 1500 || p.HarvestLatch != "" {
			t.Errorf("prowlarr = %+v", p)
		}
	})
	t.Run("a harvest latch", func(t *testing.T) {
		d := f.detail(t, "prowlarr:ab")
		if p := d.Prowlarr; d.Component.State != wire.HealthDegraded || p == nil || p.HarvestLatch != wire.HarvestNoProgress ||
			p.LastClass != "" || len(p.Failures) != 0 || p.Failures == nil {
			t.Errorf("detail = %+v, prowlarr = %+v", d.Component, p)
		}
	})
}

func TestHealthWork(t *testing.T) {
	work := func(t *testing.T, f *readsFixture) wire.Work {
		t.Helper()
		var got wire.Health
		if w := f.get(t, "/api/v1/health", &got); w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/health = %d %s", w.Code, w.Body)
		}
		return got.Work
	}
	t.Run("with no executor, nothing runs and nothing waits", func(t *testing.T) {
		if got := work(t, newReadsFixture(t)); got.Running != nil || got.Queued == nil || len(got.Queued) != 0 {
			t.Errorf("work = %+v, want no running pass and an empty queue", got)
		}
	})
	t.Run("the executor's running and queued passes", func(t *testing.T) {
		f := newReadsFixture(t)
		started := readsT0.Add(-time.Minute)
		f.rd.Work = func() passes.Work {
			return passes.Work{
				Running: &passes.Running{Started: started, Kind: passes.KindFull, Phase: passes.PhaseWalkingRadarr, Step: passes.Step{N: 3, Of: 8}, ID: 7},
				Queued:  []passes.Queued{{Kind: passes.KindQuick, ID: 8}, {Kind: passes.KindEntry, ID: 9}},
			}
		}
		got := work(t, f)
		wantRunning := wire.RunningPass{Started: started, Kind: wire.PassReconcile, Phase: wire.PhaseWalkingRadarr, ID: 7, Step: 3, Steps: 8}
		if got.Running == nil || *got.Running != wantRunning {
			t.Errorf("running = %+v, want %+v", got.Running, wantRunning)
		}
		if want := []wire.QueuedPass{{Kind: wire.PassTick, ID: 8}, {Kind: wire.PassEntry, ID: 9}}; !slices.Equal(got.Queued, want) {
			t.Errorf("queued = %+v, want %+v", got.Queued, want)
		}
	})
}

// TestSeedRouteGone: the v2 seed keeps no record, so no route reads one.
func TestSeedRouteGone(t *testing.T) {
	if w := newReadsFixture(t).get(t, "/api/v1/seed", nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /api/v1/seed = %d %s, want 404", w.Code, w.Body)
	}
}

// TestHealthHostSettingRefused: an allowed-hosts entry start refused is no
// notice: it turns Credentials Degraded host_setting_refused, and the
// credentials detail lists each refused entry's position from 1. Neither
// answer carries the entry's text, and a key turned off still outranks it.
func TestHealthHostSettingRefused(t *testing.T) {
	quiet := slog.New(slog.DiscardHandler)
	credentials := healthstate.ComponentID(healthstate.KindCredentials, "")
	fixture := func(t *testing.T, allowed []string, g *healthstate.GateReads) *readsFixture {
		t.Helper()
		f := newReadsFixture(t)
		f.rd.Hosts = NewHosts(HostsConfig{Log: quiet, Allowed: allowed})
		f.rd.Gates = func(context.Context) *healthstate.GateReads { return g }
		return f
	}
	list := func(t *testing.T, f *readsFixture) (wire.Health, string) {
		t.Helper()
		var got wire.Health
		w := f.get(t, "/api/v1/health", &got)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/health = %d %s", w.Code, w.Body)
		}
		return got, w.Body.String()
	}
	credentialsOf := func(h wire.Health) (wire.Component, bool) {
		i := slices.IndexFunc(h.Components, func(c wire.Component) bool { return c.ID == credentials })
		if i < 0 {
			return wire.Component{}, false
		}
		return h.Components[i], true
	}
	bad := []string{"nas.lan", "bad host!", "", "also bad!"}
	t.Run("a refused entry turns Credentials Degraded, with no notice", func(t *testing.T) {
		got, body := list(t, fixture(t, bad, &healthstate.GateReads{}))
		if len(got.Notices) != 0 {
			t.Errorf("notices = %+v, want none", got.Notices)
		}
		if c, ok := credentialsOf(got); !ok || c.State != wire.HealthDegraded || c.Reason != "host_setting_refused" {
			t.Errorf("credentials = %+v (listed %v), want degraded host_setting_refused", c, ok)
		}
		if strings.Contains(body, "bad!") || strings.Contains(body, "bad host") {
			t.Errorf("the health answer carries a refused entry's text: %s", body)
		}
	})
	t.Run("the detail lists each refused position from 1", func(t *testing.T) {
		w := fixture(t, bad, &healthstate.GateReads{}).get(t, "/api/v1/health/credentials", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/health/credentials = %d %s", w.Code, w.Body)
		}
		var got struct {
			Component   wire.Component `json:"component"`
			Credentials struct {
				AllowedHostsRefused []int `json:"allowed_hosts_refused"`
			} `json:"credentials"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Component.Reason != "host_setting_refused" || !slices.Equal(got.Credentials.AllowedHostsRefused, []int{2, 4}) {
			t.Errorf("credentials detail = %+v, want host_setting_refused with positions [2 4]", got)
		}
		if strings.Contains(w.Body.String(), "bad!") || strings.Contains(w.Body.String(), "bad host") {
			t.Errorf("the detail carries a refused entry's text: %s", w.Body)
		}
	})
	t.Run("a key turned off outranks it", func(t *testing.T) {
		off := &healthstate.GateReads{Keys: map[string]healthstate.KeyRead{"SONARR_API_KEY": {Code: callgate.StateCredentialDisabled}}}
		got, _ := list(t, fixture(t, bad, off))
		if c, _ := credentialsOf(got); c.State != wire.HealthFailing || c.Reason != string(callgate.StateCredentialDisabled) {
			t.Errorf("credentials = %+v, want failing credential_disabled", c)
		}
	})
	t.Run("no refused entry leaves Credentials as its gates judge it", func(t *testing.T) {
		got, _ := list(t, fixture(t, []string{"good.lan", ""}, &healthstate.GateReads{}))
		if c, ok := credentialsOf(got); ok {
			t.Errorf("credentials = %+v, want none listed while nothing judges it", c)
		}
		if len(got.Notices) != 0 {
			t.Errorf("notices = %+v", got.Notices)
		}
	})
}

// TestHealthDetailCalls: an upstream's detail carries its call buckets of
// the kept 14 days with the latency bounds they count by; a component
// that is no upstream carries none.
func TestHealthDetailCalls(t *testing.T) {
	f := newReadsFixture(t)
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Health.ObserveArr(tx, "sonarr", healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}, nil, readsT0)
		return err
	})
	at := readsT0
	folder := telemetry.NewFolder(f.st, f.rd.Telemetry, func() time.Time { return at })
	seadex := folder.Calls("seadex")
	call := func(obs httpclient.Observer, err error, tries ...httpclient.Attempt) {
		for _, a := range tries {
			obs.Attempt(a)
		}
		obs.Outcome(httpclient.Outcome{Err: err, Attempts: len(tries)})
	}
	hour := readsT0.Add(-3 * time.Hour)
	at = hour.Add(10 * time.Minute)
	call(seadex, nil,
		httpclient.Attempt{Duration: 50 * time.Millisecond, Status: http.StatusTooManyRequests, Wait: time.Second},
		httpclient.Attempt{Duration: 2 * time.Second, Status: http.StatusOK})
	call(seadex, httpclient.ErrUnauthorized, httpclient.Attempt{Duration: 100 * time.Millisecond, Status: http.StatusUnauthorized})
	call(seadex, httpclient.ErrRateLimited, httpclient.Attempt{Duration: 40 * time.Second, Status: http.StatusTooManyRequests})
	at = readsT0.Add(-telemetry.Kept - time.Minute)
	call(seadex, nil, httpclient.Attempt{Duration: time.Millisecond})
	at = readsT0
	call(folder.Calls("arr:sonarr"), nil, httpclient.Attempt{Duration: time.Millisecond})
	if err := folder.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	bounds := []wire.Millis{100, 300, 1000, 3000, 10000, 30000}
	t.Run("an upstream's hours inside the kept window", func(t *testing.T) {
		d := f.detail(t, "seadex")
		if d.Calls == nil {
			t.Fatalf("seadex's detail carries no calls: %+v", d)
		}
		if !slices.Equal(d.Calls.LatencyBoundsMS, bounds) {
			t.Errorf("latency bounds = %v, want %v", d.Calls.LatencyBoundsMS, bounds)
		}
		if len(d.Calls.Buckets) != 1 {
			t.Fatalf("buckets = %+v, want the hour of %v only (the hour started before the cutoff left out)", d.Calls.Buckets, hour)
		}
		b := d.Calls.Buckets[0]
		if !b.Hour.Equal(hour) || b.Calls != 3 || b.Attempts != 4 || b.Retries != 1 || b.Waits != 1 {
			t.Errorf("bucket = %+v, want the hour %v: 3 calls, 4 tries, 1 retry, 1 wait", b, hour)
		}
		if want := []wire.Count{2, 0, 0, 1, 0, 0, 1}; !slices.Equal(b.Latency, want) {
			t.Errorf("latency = %v, want %v (50 ms and 100 ms, 2 s, 40 s)", b.Latency, want)
		}
		if want := []wire.CallFailures{{Class: wire.CallAuth, Count: 1}, {Class: wire.CallRateLimit, Count: 1}}; !slices.Equal(b.Failures, want) {
			t.Errorf("failures = %+v, want %+v", b.Failures, want)
		}
	})
	t.Run("an arr's own calls", func(t *testing.T) {
		d := f.detail(t, "arr:sonarr")
		if d.Calls == nil || len(d.Calls.Buckets) != 1 || d.Calls.Buckets[0].Calls != 1 || !d.Calls.Buckets[0].Hour.Equal(readsT0) {
			t.Errorf("sonarr's calls = %+v, want its one call at %v", d.Calls, readsT0)
		}
		if b := d.Calls; b != nil && len(b.Buckets) == 1 && b.Buckets[0].Failures == nil {
			t.Error("a bucket with no failure answers no failures list")
		}
	})
	t.Run("an upstream with no call", func(t *testing.T) {
		d := f.detail(t, "anilist")
		if d.Calls == nil || d.Calls.Buckets == nil || len(d.Calls.Buckets) != 0 || !slices.Equal(d.Calls.LatencyBoundsMS, bounds) {
			t.Errorf("anilist's calls = %+v, want the bounds and no bucket", d.Calls)
		}
	})
	for _, id := range []string{"scout", "credentials", "store"} {
		t.Run("no calls on "+id, func(t *testing.T) {
			if d := f.detail(t, id); d.Calls != nil {
				t.Errorf("%s's detail carries calls %+v", id, d.Calls)
			}
		})
	}
}
