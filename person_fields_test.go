package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// gatedPart is GET /api/v1/settings/{name} as c through the listener.
func (p *passHarness) gatedPart(t *testing.T, c credential, name settings.PartName) wire.Settings {
	t.Helper()
	w := p.gated(t, c, http.MethodGet, "/api/v1/settings/"+string(name), nil, nil)
	return decodeAnswer[wire.Settings](t, "GET "+string(name), w, http.StatusOK)
}

// gatedSave is PUT target with body as c through the listener, naming the
// tag of version in If-Match.
func (p *passHarness) gatedSave(t *testing.T, c credential, target string, version wire.RowVersion, body string) *httptest.ResponseRecorder {
	t.Helper()
	return p.gated(t, c, http.MethodPut, target, []byte(body),
		http.Header{"If-Match": {strconv.Quote(p.tagAt(uint64(version)))}})
}

// editOf is settingsEdits' edit of the part named name.
func editOf(t *testing.T, up *upstreamFakes, name settings.PartName) settingsEdit {
	t.Helper()
	for _, e := range settingsEdits(up) {
		if e.name == name {
			return e
		}
	}
	t.Fatalf("settingsEdits has no %s edit", name)
	return settingsEdit{}
}

func wantRefusal(t *testing.T, what string, w *httptest.ResponseRecorder, status int, code, reason string, fields ...string) {
	t.Helper()
	env := gateEnvelopeOf(w)
	var got []string
	for _, f := range env.Fields {
		got = append(got, f.Path)
	}
	if w.Code != status || env.Code != code || env.Reason != reason || (fields != nil && !slices.Equal(got, fields)) {
		t.Errorf("%s = %d %s, want %d %s reason %s fields %v", what, w.Code, w.Body, status, code, reason, fields)
	}
}

// TestPersonOnlyFields: a save that moves where a stored secret goes, or
// any Security save, is person-only: an admin key is refused 403
// person_required with the action and the paths and nothing written, a
// session needs a recent full sign-in, and the same save leaving those
// fields as they are commits for the key.
func TestPersonOnlyFields(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	key, keyID := p.mintKey(t, "admin")
	stale := p.staleSession(t, time.Time{})
	codeOnly := p.staleSession(t, time.Now())
	guarded := []struct {
		edit   settingsEdit
		reason string
		fields []string
	}{
		{editOf(t, up, settings.PartConnections), "secret_retarget", []string{"sonarr.url"}},
		{editOf(t, up, settings.PartIndexer), "secret_retarget", []string{"nyaa_torznab_url"}},
		{editOf(t, up, settings.PartSecurity), "security_part", []string{}},
	}
	for _, g := range guarded {
		e := g.edit
		target := "/api/v1/settings/" + string(e.name)
		t.Run("an admin key's "+string(e.name)+" save is refused", func(t *testing.T) {
			before := p.gatedPart(t, owner, e.name)
			from := rec.Len()
			w := p.gatedSave(t, key, target, before.Version, e.body(t, &before.PartSettings))
			wantRefusal(t, "the key's save", w, http.StatusForbidden, "person_required", g.reason, g.fields...)
			audits := gateAudits(rec.Records()[from:])
			if len(audits) != 1 || audits[0]["kind"] != "gate.forbidden" || audits[0]["reason"] != "person_required" || audits[0]["key_id"] != strconv.FormatInt(keyID, 10) {
				t.Errorf("gate audit lines %v, want one kind=gate.forbidden reason=person_required key_id=%d", audits, keyID)
			}
			if after := p.gatedPart(t, owner, e.name); asJSON(t, after.PartSettings) != asJSON(t, before.PartSettings) {
				t.Errorf("the refused save changed the part: %s, want %s", asJSON(t, after.PartSettings), asJSON(t, before.PartSettings))
			}
		})
		for _, s := range []struct {
			name string
			credential
		}{{"a session signed in an hour ago", stale}, {"a session stepped up by a code alone", codeOnly}} {
			t.Run(s.name+"'s "+string(e.name)+" save is refused", func(t *testing.T) {
				before := p.gatedPart(t, owner, e.name)
				w := p.gatedSave(t, s.credential, target, before.Version, e.body(t, &before.PartSettings))
				wantRefusal(t, "the save", w, http.StatusForbidden, "auth_recent_auth_required", "full_sign_in")
			})
		}
		t.Run("a recent session's "+string(e.name)+" save commits", func(t *testing.T) {
			before := p.gatedPart(t, owner, e.name)
			w := p.gatedSave(t, owner, target, before.Version, e.body(t, &before.PartSettings))
			if saved := decodeAnswer[wire.SettingsSaved](t, "the session's save", w, http.StatusOK); saved.Version != before.Version+1 {
				t.Errorf("the session's save answered version %d, want %d", saved.Version, before.Version+1)
			}
		})
	}
	t.Run("an admin key's save leaving the addresses as they are commits", func(t *testing.T) {
		before := p.gatedPart(t, owner, settings.PartConnections)
		c := connectionsSave(before.Connections)
		c.Radarr.Enabled = !c.Radarr.Enabled
		w := p.gatedSave(t, key, "/api/v1/settings/connections", before.Version, partBody(t, settings.PartConnections, c))
		if saved := decodeAnswer[wire.SettingsSaved](t, "the key's save", w, http.StatusOK); saved.Version != before.Version+1 {
			t.Errorf("the key's save answered version %d, want %d", saved.Version, before.Version+1)
		}
	})
	t.Run("a session without recent auth saves an unguarded field", func(t *testing.T) {
		before := p.gatedPart(t, owner, settings.PartFilters)
		f := *before.Filters
		f.ArrTagsExclude = []string{"4k"}
		w := p.gatedSave(t, stale, "/api/v1/settings/filters", before.Version, partBody(t, settings.PartFilters, f))
		var saved wire.SettingsSaved
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != http.StatusOK {
			t.Errorf("= %d %s, want 200", w.Code, w.Body)
		}
	})
}
