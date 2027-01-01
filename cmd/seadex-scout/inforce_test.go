package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/healthstate"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// TestTheStartSaysTheSettingsInForce: one INFO line has every section with its values, says
// of each secret whether it is there and never what it is, and counts the own mappings.
func TestTheStartSaysTheSettingsInForce(t *testing.T) {
	up := newUpstreamFakes(t)
	keys := testSecrets{sonarrKey: "sentinel-sonarr", radarrKey: "sentinel-radarr", abPasskey: "sentinel-passkey"}
	p := newPassHarness(t, up, harnessOptions{feed: true, keys: &keys})
	p.saveSettings(t, &settings.Checks{QuickIntervalMinutes: 45})
	p.saveSettings(t, &settings.Display{Columns: []settings.Column{"title"}, IncludeAltUpgrades: true})
	p.saveOverride(t, 1001, movieOverride(1001, 5))

	var out bytes.Buffer
	capture.SwapDefault(t, slog.New(slog.NewJSONHandler(&out, nil)))
	p.c.sayInForce(t.Context())
	var line map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &line); err != nil || string(line["msg"]) != `"settings.values.in_force"` || string(line["level"]) != `"INFO"` {
		t.Fatalf("the start wrote %s (%v), want one INFO line", out.String(), err)
	}
	for _, name := range p.deps.schema.settings.All.Names() {
		if _, ok := line[name]; !ok {
			t.Errorf("the line has no section %s", name)
		}
	}
	for key, want := range map[string]string{
		"sonarr":       `{"url":"` + up.sonarr.URL + `","public_url":"","enabled":true}`,
		"checks":       `{"quick_interval_minutes":45,"keep_days":90,"trigger_only":false}`,
		"display":      `{"columns":["title"],"include_alt_upgrades":true,"shortcuts_off":false}`,
		"secrets":      `{"ab_passkey":"usable","prowlarr_key":"not_set","radarr_api_key":"usable","sonarr_api_key":"usable"}`,
		"own_mappings": "1",
	} {
		if got := string(line[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	if strings.Contains(out.String(), "sentinel") {
		t.Errorf("the line holds a secret: %s", out.String())
	}
}

// TestTheIndexersHints: what is set by half shows as the reason of an indexer that works,
// and a fault of the feed goes before it.
func TestTheIndexersHints(t *testing.T) {
	t.Parallel()
	const nyaa, ab = "http://prowlarr.test/1/api", "http://prowlarr.test/2/api"
	for name, tc := range map[string]struct {
		ix    settings.Indexer
		keys  testSecrets
		ab    bool
		state healthstate.State
		want  string
	}{
		"whole":                       {settings.Indexer{NyaaTorznabURL: nyaa, ABTorznabURL: ab}, testSecrets{prowlarrKey: "k", abPasskey: "p", feedKey: "f"}, true, healthstate.OK, ""},
		"no key for Prowlarr":         {settings.Indexer{NyaaTorznabURL: nyaa}, testSecrets{feedKey: "f"}, false, healthstate.OK, "no_prowlarr_key"},
		"a passkey and no address":    {settings.Indexer{NyaaTorznabURL: nyaa}, testSecrets{prowlarrKey: "k", abPasskey: "p", feedKey: "f"}, true, healthstate.OK, "passkey_unused"},
		"an address the filters drop": {settings.Indexer{ABTorznabURL: ab}, testSecrets{prowlarrKey: "k", abPasskey: "p", feedKey: "f"}, false, healthstate.OK, "animebytes_off"},
		"no feed key comes first":     {settings.Indexer{NyaaTorznabURL: nyaa}, testSecrets{}, false, healthstate.Failing, "no_feed_key"},
	} {
		t.Run(name, func(t *testing.T) {
			up := newUpstreamFakes(t)
			p := newPassHarness(t, up, harnessOptions{keys: &tc.keys})
			p.saveSettings(t, &tc.ix)
			p.saveSettings(t, &settings.Filters{AnimeBytes: tc.ab})
			if err := observeFeed(t.Context(), &p.c.schema, p.c.db.db, p.c.indexer.facts, p.c.fetch.calls, p.clock.now()); err != nil {
				t.Fatal(err)
			}
			c, found := p.component(t, healthstate.ComponentID(healthstate.KindIndexer, ""))
			if !found || c.Verdict.State != tc.state || c.Verdict.Reason != tc.want {
				t.Errorf("the indexer = %+v (found %t), want %v %q", c.Verdict, found, tc.state, tc.want)
			}
		})
	}
}
