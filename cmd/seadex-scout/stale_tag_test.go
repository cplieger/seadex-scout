package main

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// TestStaleTag: a settings save names the tag its read answered. One of before another
// save, or one the section never had, is refused, and so is a save that names none; each
// changes nothing. A tag counts on after a restart.
func TestStaleTag(t *testing.T) {
	t.Parallel()
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	v := settings.ArrConnection{Enabled: true, URL: settings.Address(up.sonarr.URL), PublicURL: "https://sonarr.example"}
	before := section[settings.ArrConnection](t, p, owner, settings.SectionSonarr)
	first := decodeAnswer[settingsapi.View[settings.ArrConnection]](t, "the save", p.putSection(t, owner, settings.SectionSonarr, before.Tag, v), http.StatusOK)
	p.reopen(t, harnessOptions{noSeed: true})
	v.PublicURL = "https://sonarr.example/second"
	second := decodeAnswer[settingsapi.View[settings.ArrConnection]](t, "a save after a restart", p.putSection(t, owner, settings.SectionSonarr, first.Tag, v), http.StatusOK)
	if before.Tag == first.Tag || first.Tag == second.Tag {
		t.Errorf("the tags %q, %q, %q; want a new one with each save", before.Tag, first.Tag, second.Tag)
	}
	v.PublicURL = "https://sonarr.example/third"
	unnamed := p.request(t, owner, http.MethodPut, "/api/settings/sonarr", sectionBody(t, v))
	for what, c := range map[string]struct {
		answer *httptest.ResponseRecorder
		status int
		code   errcode.Code
	}{
		"the tag of before both saves": {p.putSection(t, owner, settings.SectionSonarr, before.Tag, v), http.StatusPreconditionFailed, wire.CodeStaleVersion},
		"a tag it never had":           {p.putSection(t, owner, settings.SectionSonarr, strconv.Itoa(1), v), http.StatusPreconditionFailed, wire.CodeStaleVersion},
		"no If-Match":                  {p.serveDaemon(t, unnamed), http.StatusPreconditionRequired, wire.CodeIfMatchRequired},
	} {
		wantRouteError(t, what, c.answer, c.status, c.code)
	}
	if after := section[settings.ArrConnection](t, p, owner, settings.SectionSonarr); after.Tag != second.Tag || after.Value != second.Value {
		t.Errorf("after refused saves the section is %+v, want %+v", after, second)
	}
}
