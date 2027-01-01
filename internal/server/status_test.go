package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/status"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// seedHealth stores Sonarr's walk Failing on the leaky 500 since readsT0,
// after a walk that was OK, with one series unread, Radarr OK, and an
// indexer listener that is OK.
func seedHealth(t *testing.T, f *readsFixture) {
	t.Helper()
	ok := &healthstate.ArrFacts{Configured: true, Walk: healthstate.WalkComplete}
	f.write(t, func(tx *store.Tx) error {
		if err := f.rd.Health.ObserveArr(tx, "radarr", ok, nil, readsT0); err != nil {
			return err
		}
		return f.rd.Health.ObserveArr(tx, "sonarr", ok, nil, readsT0.Add(-time.Hour))
	})
	f.write(t, func(tx *store.Tx) error {
		return f.rd.Health.ObserveArr(tx, "sonarr", &healthstate.ArrFacts{
			Configured: true, Walk: healthstate.WalkFailed, UnreadMore: 4,
			Unread: []healthstate.SeriesFailure{{ArrID: 501, Failure: *leakyFailure()}},
		}, leakyFailure(), readsT0)
	})
	f.indexer(t, "http://prowlarr:9696/1/api", "")
	f.write(t, func(tx *store.Tx) error {
		return errors.Join(
			f.rd.Health.ObserveIndexer(tx, healthstate.IndexerFacts{}, readsT0),
			f.rd.Health.ObserveSeaDex(tx, healthstate.SeaDexFacts{Observed: true, Unreachable: true, Call: callfail.Of(context.DeadlineExceeded)}, readsT0),
			f.rd.Health.ObserveAniList(tx, healthstate.AniListFacts{Observed: true}, readsT0),
		)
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
	var got status.Status
	if w := f.get(t, "/api/status", &got); w.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d %s", w.Code, w.Body)
	}
	t.Run("every observed component and the store", func(t *testing.T) {
		for _, id := range []string{"arr:sonarr", "arr:radarr", "indexer", "store"} {
			if componentByID(got.Components, id) == nil {
				t.Errorf("no component %s in %+v", id, got.Components)
			}
		}
	})
	t.Run("a failing arr with its failure cut to the host", func(t *testing.T) {
		c := componentByID(got.Components, "arr:sonarr")
		if c == nil {
			t.Fatal("no arr:sonarr")
		}
		if c.Kind != wire.ComponentArr || c.Arr != wire.ArrSonarr || c.State != wire.HealthFailing || c.Reason != "arr_unavailable" {
			t.Errorf("component = %+v", c)
		}
		if c.Failure == nil || c.Failure.Detail != cutDetail {
			t.Errorf("failure = %+v, want detail %q", c.Failure, cutDetail)
		}
		if c.Since == nil || !c.Since.Equal(readsT0) {
			t.Errorf("since = %v, want %v", c.Since, readsT0)
		}
	})
	t.Run("an OK component has no failure", func(t *testing.T) {
		if c := componentByID(got.Components, "arr:radarr"); c == nil || c.State != wire.HealthOK || c.Failure != nil {
			t.Errorf("radarr = %+v", c)
		}
	})
	t.Run("why the last call to SeaDex failed, and nothing for AniList, which answers", func(t *testing.T) {
		c, want := componentByID(got.Components, "seadex"), wire.CallFailure{Cause: wire.CallTimeout, Sentence: "No answer came in time."}
		if c == nil || c.State != wire.HealthDegraded || c.Call == nil || *c.Call != want {
			t.Errorf("seadex = %+v, want a failed call %+v", c, want)
		}
		if c := componentByID(got.Components, "anilist"); c == nil || c.State != wire.HealthOK || c.Call != nil {
			t.Errorf("anilist = %+v, want ok and no failed call", c)
		}
	})
	t.Run("the store from its in-memory facts", func(t *testing.T) {
		if c := componentByID(got.Components, "store"); c == nil || c.Kind != wire.ComponentStore || c.State != wire.HealthOK {
			t.Errorf("store = %+v", c)
		}
	})
	t.Run("no passkey crosses", func(t *testing.T) {
		if w := f.get(t, "/api/status", nil); strings.Contains(w.Body.String(), passkeySentinel) {
			t.Errorf("the answer carries the passkey: %s", w.Body)
		}
	})
}

func (f *readsFixture) detail(t *testing.T, id string) wire.ComponentDetail {
	t.Helper()
	var d wire.ComponentDetail
	if w := f.get(t, "/api/status/components/"+url.PathEscape(id), &d); w.Code != http.StatusOK {
		t.Fatalf("GET /api/status/components/%s = %d %s", id, w.Code, w.Body)
	}
	return d
}

func TestHealthDetailRead(t *testing.T) {
	f := newReadsFixture(t)
	seedHealth(t, f)
	t.Run("an arr's unread series with their failures", func(t *testing.T) {
		d := f.detail(t, "arr:sonarr")
		if d.Walk == nil || d.Walk.UnreadMore != 4 || len(d.Walk.Unread) != 1 || d.Walk.Unread[0].ArrID != 501 {
			t.Fatalf("walk = %+v", d.Walk)
		}
		if fl := d.Walk.Unread[0].Failure; fl == nil || fl.Code != wire.ArrStatus || strings.Contains(fl.Detail, passkeySentinel) {
			t.Errorf("unread failure = %+v", fl)
		}
	})
	t.Run("the store component", func(t *testing.T) {
		if d := f.detail(t, "store"); d.Component.Kind != wire.ComponentStore || d.Component.State != wire.HealthOK {
			t.Errorf("store = %+v", d)
		}
	})
	t.Run("a configured tracker nothing has observed is unknown", func(t *testing.T) {
		d := f.detail(t, "prowlarr:nyaa")
		if c := d.Component; c.ID != "prowlarr:nyaa" || c.Kind != wire.ComponentProwlarr || c.State != wire.HealthUnknown || c.Since != nil {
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
	w := f.get(t, "/api/status/components/"+url.PathEscape(id), nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET /api/status/components/%s = %d %s, want 404", id, w.Code, w.Body)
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
		f.arrs(t, "http://sonarr:8989", "")
		f.indexer(t, "http://prowlarr:9696/1/api", "")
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
			if c := d.Component; c.ID != tc.id || c.Kind != tc.kind || c.Arr != tc.arr || c.State != wire.HealthUnknown {
				t.Errorf("%s: component = %+v", tc.id, c)
			}
		}
		for _, id := range []string{"arr:radarr", "arr_watch:radarr", "prowlarr:ab"} {
			assertHealthNotFound(t, f, id)
		}
	})
	t.Run("with Nyaa unset, its Prowlarr component is not found", func(t *testing.T) {
		f := newReadsFixture(t)
		f.indexer(t, "", "http://prowlarr:9696/2/api")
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
// secret by its section and its name there, set or not, with the verdict of
// the key its gates send, and the inbound signals.
func TestHealthDetailCredentials(t *testing.T) {
	sonarr, prowlarr := string(settings.SecretSonarrAPIKey), string(settings.SecretProwlarrKey)
	offAt, waitUntil := readsT0.Add(-2*time.Hour), readsT0.Add(5*time.Minute)
	set := settings.Secret{Value: masked.NewSecret(keySentinel), State: libsettings.Usable}
	t.Run("each outbound secret's state and verdict", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretSonarrAPIKey: set, settings.SecretProwlarrKey: set})
		f.rd.Requests = feedRequests{refused: 3, last: offAt}
		f.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			sonarr:   {Code: callgate.StateCredentialWait, Until: waitUntil, Upstream: "arr:sonarr"},
			prowlarr: {Code: callgate.StateCredentialDisabled, At: offAt, Upstream: "prowlarr:nyaa"},
		}})
		f.write(t, func(tx *store.Tx) error {
			return f.rd.Health.ObserveFeedRefusals(tx, true, readsT0)
		})
		d := f.detail(t, "credentials")
		if d.Component.State != wire.HealthFailing || d.Component.Reason != "credential_disabled" || d.Component.Since != nil || d.Credentials == nil {
			t.Fatalf("detail = %+v, want Failing credential_disabled from the gate, with no stored since, and its credentials facts", d)
		}
		c := d.Credentials
		if c.FeedRefused != 3 || c.FeedRefusedAt == nil || !c.FeedRefusedAt.Equal(offAt) {
			t.Errorf("refused feed requests = %d, last %v, want 3, last %v", c.FeedRefused, c.FeedRefusedAt, offAt)
		}
		var paths []string
		for i := range c.Secrets {
			paths = append(paths, c.Secrets[i].Section+"."+c.Secrets[i].Secret)
		}
		if want := []string{"sonarr.api_key", "radarr.api_key", "indexer.prowlarr_key", "indexer.ab_passkey"}; !slices.Equal(paths, want) {
			t.Fatalf("secrets = %v, want the outbound secrets %v", paths, want)
		}
		son, rad, pro, ab := c.Secrets[0], c.Secrets[1], c.Secrets[2], c.Secrets[3]
		if son.State != "usable" || son.DisabledAt != nil || son.Upstream != "arr:sonarr" ||
			son.Verdict != wire.KeyCredentialWait || son.Until == nil || !son.Until.Equal(waitUntil) {
			t.Errorf("sonarr = %+v, want set, waiting until %v", son, waitUntil)
		}
		if pro.State != "usable" || pro.Upstream != "prowlarr:nyaa" ||
			pro.Verdict != wire.KeyCredentialDisabled || pro.DisabledAt == nil || !pro.DisabledAt.Equal(offAt) || pro.Until != nil {
			t.Errorf("prowlarr key = %+v, want set and turned off at %v by prowlarr:nyaa's gate", pro, offAt)
		}
		for _, s := range []wire.CredentialSecret{rad, ab} {
			if s.State != "not_set" || s.Verdict != "" || s.DisabledAt != nil || s.Upstream != "" {
				t.Errorf("%s = %+v, want not set and nothing more: no gate sends it", s.Secret, s)
			}
		}
	})
	t.Run("an accepted key, a key no gate binds and an unreadable key", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{
			settings.SecretRadarrAPIKey: set, settings.SecretABPasskey: set, settings.SecretSonarrAPIKey: {State: libsettings.Again},
		})
		f.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			string(settings.SecretRadarrAPIKey): {Upstream: "arr:radarr"},
		}})
		d := f.detail(t, "credentials")
		if d.Credentials == nil || len(d.Credentials.Secrets) != 4 {
			t.Fatalf("detail = %+v", d)
		}
		if son := d.Credentials.Secrets[0]; son.State != "again" || son.Verdict != "" {
			t.Errorf("sonarr = %+v, want unreadable with no verdict: no key of it is sent", son)
		}
		if rad := d.Credentials.Secrets[1]; rad.State != "usable" || rad.Verdict != wire.KeyAccepted || rad.Upstream != "arr:radarr" {
			t.Errorf("radarr = %+v, want set and accepted at arr:radarr's gate", rad)
		}
		if ab := d.Credentials.Secrets[3]; ab.State != "usable" || ab.Verdict != "" || ab.Upstream != "" {
			t.Errorf("passkey = %+v, want set with no verdict: no gate sends it", ab)
		}
	})
	t.Run("a key cleared in Settings that its gates still send keeps its verdict", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretProwlarrKey: {State: libsettings.NotSet}})
		f.rd.Gates = gateReads(&healthstate.GateReads{Keys: map[string]healthstate.KeyRead{
			prowlarr: {Code: callgate.StateCredentialDisabled, At: offAt, Upstream: "prowlarr:nyaa"},
		}})
		d := f.detail(t, "credentials")
		if d.Credentials == nil || len(d.Credentials.Secrets) != 4 {
			t.Fatalf("detail = %+v", d)
		}
		if pro := d.Credentials.Secrets[2]; pro.State != "not_set" || pro.Verdict != wire.KeyCredentialDisabled || pro.DisabledAt == nil || !pro.DisabledAt.Equal(offAt) {
			t.Errorf("prowlarr key = %+v, want not set and turned off at %v: the key bound at start is still sent", pro, offAt)
		}
	})
	t.Run("with no gates, every outbound secret's state", func(t *testing.T) {
		f := newReadsFixture(t)
		f.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretRadarrAPIKey: set})
		d := f.detail(t, "credentials")
		if rad := d.Credentials.Secrets[1]; rad.State != "usable" || rad.Verdict != "" {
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
		if err := f.rd.Health.ObserveProwlarr(tx, "nyaa", &healthstate.ProwlarrFacts{Configured: true, Observed: true, Successes: 1}, readsT0); err != nil {
			return err
		}
		return f.rd.Health.ObserveSeaDex(tx, healthstate.SeaDexFacts{Observed: true}, readsT0)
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
	var h status.Status
	if w := f.get(t, "/api/status", &h); w.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d %s", w.Code, w.Body)
	}

	son := componentByID(h.Components, "arr:sonarr")
	if son == nil || son.Gate == nil || son.Gate.Health != wire.GateDegraded || son.Gate.Code != wire.GateSlowed ||
		son.Gate.Until == nil || !son.Gate.Until.Equal(until) || son.Gate.Pool != nil {
		t.Fatalf("arr:sonarr = %+v, want its gate slowed until %v", son, until)
	}
	if son.State != wire.HealthFailing || son.Reason != "arr_unavailable" {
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
		g.rd.Held = heldOf(map[settings.SecretName]settings.Secret{settings.SecretSonarrAPIKey: {Value: masked.NewSecret(keySentinel), State: libsettings.Usable}})
		g.rd.Gates = gateReads(&healthstate.GateReads{
			Gates: map[string]callgate.State{"seadex": {Health: callgate.HealthOK}, "anilist": held},
			Keys:  map[string]healthstate.KeyRead{string(settings.SecretSonarrAPIKey): {Code: callgate.StateCredentialDisabled, Upstream: "arr:sonarr"}},
		})
		var h status.Status
		if w := g.get(t, "/api/status", &h); w.Code != http.StatusOK {
			t.Fatalf("GET /api/status = %d %s", w.Code, w.Body)
		}
		var ids []string
		for i := range h.Components {
			ids = append(ids, h.Components[i].ID)
		}
		if want := []string{"anilist", "credentials", "store", "access"}; !slices.Equal(ids, want) {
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
	f.indexer(t, "http://prowlarr:9696/1/api", "http://prowlarr:9696/2/api")
	last := readsT0.Add(-30 * time.Minute)
	f.write(t, func(tx *store.Tx) error {
		if err := f.rd.Health.ObserveProwlarr(tx, "nyaa", &healthstate.ProwlarrFacts{
			LastAt: last, Failures: map[string]int{indexer.ClassUnavailable: 1, indexer.ClassCredentials: 2},
			LastClass: indexer.ClassCredentials, LastError: "401 Unauthorized", Successes: 5,
			Latency: 1500 * time.Millisecond, Configured: true, Observed: true,
		}, readsT0); err != nil {
			return err
		}
		return f.rd.Health.ObserveProwlarr(tx, "ab", &healthstate.ProwlarrFacts{
			LastAt: last, HarvestLatch: indexer.LatchNoProgress, Successes: 1, Configured: true, Observed: true,
		}, readsT0)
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
		var got status.Status
		if w := f.get(t, "/api/status", &got); w.Code != http.StatusOK {
			t.Fatalf("GET /api/status = %d %s", w.Code, w.Body)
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

// TestHealthAccess: what is wrong with how people reach the app is a component
// of its own, listed always; its detail names each refused entry of a list by
// its place, and the worst first.
func TestHealthAccess(t *testing.T) {
	f := newReadsFixture(t)
	facts := healthstate.AccessFacts{}
	f.rd.Access = func(context.Context) []health.Condition { return facts.Conditions() }
	component := func(t *testing.T) wire.Component {
		t.Helper()
		var got status.Status
		if w := f.get(t, "/api/status", &got); w.Code != http.StatusOK {
			t.Fatalf("GET /api/status = %d %s", w.Code, w.Body)
		}
		c := componentByID(got.Components, "access")
		if c == nil {
			t.Fatal("no component access")
		}
		return *c
	}
	if c := component(t); c.State != wire.HealthOK {
		t.Errorf("access with nothing wrong = %+v, want ok", c)
	}
	if d := f.detail(t, "access"); d.Access == nil || d.Access.Conditions == nil || len(d.Access.Conditions) != 0 {
		t.Errorf("its detail = %+v, want an empty list", d.Access)
	}
	facts = healthstate.AccessFacts{
		Names:   httpserver.AuthorityRefusals{Aliases: []int{1}, Since: readsT0},
		Proxies: httpserver.ProxyRefusals{Positions: []int{0}, RefusedSince: readsT0},
	}
	if c := component(t); c.State != wire.HealthFailing || c.Reason != "trusted_proxies_refused" {
		t.Errorf("access = %+v, want failing trusted_proxies_refused", c)
	}
	var said []string
	for _, c := range f.detail(t, "access").Access.Conditions {
		said = append(said, c.Code+" "+c.ID)
	}
	if want := []string{"trusted_proxies_refused 0", "host_list_refused alias.1"}; !slices.Equal(said, want) {
		t.Errorf("conditions = %q, want %q", said, want)
	}
}

// TestKeyTurnedOffSaysWhichAnswer: a key a gate turned off says why, since
// when and by which HTTP status, on its component and among the credentials
// (SXT-13.10c).
func TestKeyTurnedOffSaysWhichAnswer(t *testing.T) {
	f := newReadsFixture(t)
	f.rd.Gates = gateReads(&healthstate.GateReads{
		Gates: map[string]callgate.State{"arr:sonarr": {Health: callgate.HealthDisabled, Code: callgate.StateCredentialDisabled, Disable: callgate.DisableRepeated, Status: 403}},
		Keys: map[string]healthstate.KeyRead{string(settings.SecretSonarrAPIKey): {
			Code: callgate.StateCredentialDisabled, At: readsT0, Upstream: "arr:sonarr", Disable: callgate.DisableRepeated, Status: 401,
		}},
	})
	f.arrs(t, "http://sonarr:8989", "")
	if g := f.detail(t, "arr:sonarr").Component.Gate; g == nil || g.Disable != wire.DisableRepeated || g.Status != 403 {
		t.Errorf("arr:sonarr's gate = %+v, want repeated refusals with 403", g)
	}
	i := slices.IndexFunc(f.detail(t, "credentials").Credentials.Secrets, func(s wire.CredentialSecret) bool { return s.Section == "sonarr" })
	if s := f.detail(t, "credentials").Credentials.Secrets[i]; s.Disable != wire.DisableRepeated || s.Status != 401 || s.DisabledAt == nil || !s.DisabledAt.Equal(readsT0) {
		t.Errorf("sonarr's key = %+v, want refused with 401 since %v", s, readsT0)
	}
}
