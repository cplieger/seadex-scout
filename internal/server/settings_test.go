package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// keySentinel stands for a key a person typed. No answer, log line, history or exported
// file ever has it.
const keySentinel = "test-key-sentinel"

// heldOf answers secrets as the app holds them, each value set in the
// Redactor too.
func heldOf(secrets map[settings.SecretName]settings.Secret) func() Held {
	var values []string
	for _, s := range secrets {
		if !s.Value.IsZero() {
			values = append(values, s.Value.Reveal())
		}
	}
	return func() Held { return Held{Secrets: secrets, Redactor: arrtext.New(values...)} }
}

// sectionTag is the If-Match of a save over section as it is now.
func (f *readsFixture) sectionTag(t *testing.T, section string) (tag string) {
	t.Helper()
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		tag, err = store.Value[string](r, "select coalesce((select tag from settings_sections where name = ?), (select tag from settings_unsaved))", section)
		return err
	})
	return strconv.Quote(tag)
}

// put saves body over section as it is now.
func (f *savesFixture) put(t *testing.T, section, body string) *httptest.ResponseRecorder {
	t.Helper()
	return f.send(t, http.MethodPut, "/api/settings/"+section, f.sectionTag(t, section), body)
}

// save is put for a save that goes through.
func (f *savesFixture) save(t *testing.T, section, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := f.put(t, section, body)
	if w.Code != http.StatusOK {
		t.Fatalf("the save of %s = %d %s", section, w.Code, w.Body)
	}
	return w
}

func checksBody(minutes int) string { return keepBody(minutes, 90) }

func keepBody(minutes, days int) string {
	return fmt.Sprintf(`{"value":{"quick_interval_minutes":%d,"keep_days":%d,"trigger_only":false}}`, minutes, days)
}

func arrBody(url, more string) string {
	return `{"value":{"url":"` + url + `","public_url":"","enabled":true}` + more + `}`
}

func filtersBody(more string) string {
	return `{"value":{"exclude_tags":{},"arr_tags_include":[],"arr_tags_exclude":[],"ignore":[],"exclude_remux":` + more + `,"require_dual_audio":false,"exclude_specials":false,"animebytes":false}}`
}

// said is each field of a refusal with its code.
func said(env *httpwire.Envelope) (out []string) {
	for _, fe := range env.Fields {
		out = append(out, fe.Path+" "+string(fe.Code))
	}
	return out
}

// TestASaveBringsAboutWhatFollows: each save tells its section with the fields that are
// new and what follows from them, once, and is then put in force.
func TestASaveBringsAboutWhatFollows(t *testing.T) {
	f := newSavesFixture(t)
	for _, step := range []struct {
		section, body string
		changed       []string
		want          settings.Follows
	}{
		{"sonarr", arrBody("http://sonarr:8989", `,"secrets":{"api_key":"`+keySentinel+`"}`), []string{"enabled", "url", "secrets.api_key"}, settings.Follows{Rejudge: true, Moved: "sonarr"}},
		{"sonarr", arrBody("http://sonarr:9999", ""), []string{"url"}, settings.Follows{Moved: "sonarr"}},
		{"sonarr", `{"value":{"url":"http://sonarr:9999","public_url":"","enabled":false}}`, []string{"enabled"}, settings.Follows{Rejudge: true, Off: "sonarr"}},
		{"indexer", `{"value":{"nyaa_torznab_url":"http://p/1/api","ab_torznab_url":"http://p/2/api"}}`, []string{"ab_torznab_url", "nyaa_torznab_url"}, settings.Follows{}},
		{"indexer", `{"value":{"nyaa_torznab_url":"","ab_torznab_url":"http://p/2/api"}}`, []string{"nyaa_torznab_url"}, settings.Follows{Trackers: []string{"nyaa"}}},
		{"indexer", `{"value":{"nyaa_torznab_url":"","ab_torznab_url":""}}`, []string{"ab_torznab_url"}, settings.Follows{Trackers: []string{"ab"}, NoFeed: true}},
		{"checks", keepBody(15, 120), []string{"keep_days"}, settings.Follows{}},
		{"checks", keepBody(30, 120), []string{"quick_interval_minutes"}, settings.Follows{Cadence: true}},
		{"checks", `{"value":{"quick_interval_minutes":30,"keep_days":120,"trigger_only":true}}`, []string{"trigger_only"}, settings.Follows{Cadence: true}},
		{"checks", `{"value":{"quick_interval_minutes":60,"keep_days":120,"trigger_only":true}}`, []string{"quick_interval_minutes"}, settings.Follows{}},
		{"filters", filtersBody("true"), []string{"exclude_remux"}, settings.Follows{Rejudge: true}},
		{"filters", filtersBody("true"), nil, settings.Follows{}},
		{"display", `{"value":{"columns":["title"],"include_alt_upgrades":false,"shortcuts_off":false}}`, []string{"columns"}, settings.Follows{}},
		{"log", `{"value":{"level":"debug","format":"json"}}`, []string{"level"}, settings.Follows{}},
	} {
		f.saves, f.landed = nil, 0
		f.save(t, step.section, step.body)
		if len(f.saves) != 1 || f.landed != 1 {
			t.Fatalf("%s %s: told %d times and put in force %d times, want once each", step.section, step.body, len(f.saves), f.landed)
		}
		got := f.saves[0]
		slices.Sort(got.changed)
		slices.Sort(step.changed)
		if got.section != step.section || !slices.Equal(got.changed, step.changed) || fmt.Sprintf("%+v", got.follows) != fmt.Sprintf("%+v", step.want) {
			t.Errorf("%s %s: told %+v, want %v with %+v", step.section, step.body, got, step.changed, step.want)
		}
	}
}

// TestASaveIsAnsweredWhenItIsInForce: when the app cannot take a save over, the page
// hears of it and the save stays.
func TestASaveIsAnsweredWhenItIsInForce(t *testing.T) {
	f := newSavesFixture(t)
	f.landErr = errors.New("made-up")
	if w := f.put(t, "checks", checksBody(60)); w.Code != http.StatusInternalServerError || decodeEnvelope(t, w.Body).Code != "internal_error" {
		t.Errorf("the save = %d %s, want internal_error", w.Code, w.Body)
	}
	var got settingsapi.View[settings.Checks]
	if f.get(t, "/api/settings/checks", &got); got.Value.QuickIntervalMinutes != 60 {
		t.Errorf("stored = %+v, want the save", got.Value)
	}
}

// TestSettingsRefusals: each refusal of a save names its field, why, and saves nothing.
func TestSettingsRefusals(t *testing.T) {
	f := newSavesFixture(t)
	indexer := func(url string) string {
		return `{"value":{"nyaa_torznab_url":"` + url + `","ab_torznab_url":""}}`
	}
	filters := func(member string) string {
		return strings.Replace(filtersBody("false"), member[:strings.Index(member, ":")+1]+map[bool]string{true: "{}", false: "[]"}[strings.HasPrefix(member, `"exclude_tags"`)], member, 1)
	}
	for _, c := range []struct {
		name, section, body string
		want                []string
	}{
		{"on without an address", "sonarr", arrBody("", ""), []string{"value.url required"}},
		{"a name in front of the host", "radarr", arrBody("http://ann:made-up@radarr", ""), []string{"value.url address_user_info"}},
		{"no scheme", "sonarr", arrBody("sonarr:8989", ""), []string{"value.url address_scheme"}},
		{"a query", "sonarr", arrBody("http://sonarr?x=1", ""), []string{"value.url address_query"}},
		{"a key behind the ?", "indexer", indexer("http://p/1/api?apikey=made-up"), []string{"value.nyaa_torznab_url address_torznab_query"}},
		{"a space behind the ?", "indexer", indexer("http://p/1/api?q=a b"), []string{"value.nyaa_torznab_url address_torznab_query"}},
		{"too often", "checks", checksBody(3), []string{"value.quick_interval_minutes range"}},
		{"for too short a time", "checks", keepBody(15, 1), []string{"value.keep_days range"}},
		{"a place that is none", "filters", filters(`"exclude_tags":{"dub":["everywhere"]}`), []string{"value.exclude_tags[dub][0] enum"}},
		{"a tag for no place", "filters", filters(`"exclude_tags":{"dub":[]}`), []string{"value.exclude_tags required"}},
		{"one tag in two spellings", "filters", filters(`"exclude_tags":{"Dub":["feed"],"dub ":["feed"]}`), []string{"value.exclude_tags[dub ] malformed"}},
		{"an empty label", "filters", filters(`"arr_tags_include":["keep"," "]`), []string{"value.arr_tags_include[1] required"}},
		{"no entry", "filters", filters(`"ignore":[0]`), []string{"value.ignore[0] range"}},
		{"a column that is none", "display", `{"value":{"columns":["price"],"include_alt_upgrades":false,"shortcuts_off":false}}`, []string{"value.columns[0] enum"}},
		{"a level that is none", "log", `{"value":{"level":"loud","format":"json"}}`, []string{"value.level enum"}},
		{"a key with a line ending", "sonarr", arrBody("http://sonarr", `,"secrets":{"api_key":"made-up-key\n"}`), []string{"secrets.api_key malformed"}},
		{"a key with spaces", "sonarr", arrBody("http://sonarr", `,"secrets":{"api_key":" made-up-key"}`), []string{"secrets.api_key malformed"}},
		{"a secret there is not", "sonarr", arrBody("http://sonarr", `,"clear":["probe7f3a"]`), []string{"clear[0] unknown"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := f.put(t, c.section, c.body)
			env := decodeEnvelope(t, w.Body)
			if got := said(&env); w.Code != http.StatusBadRequest || env.Code != codeInvalidBody || !slices.Equal(got, c.want) {
				t.Errorf("= %d %s %q, want 400 invalid_body %q", w.Code, env.Code, got, c.want)
			}
			if strings.Contains(w.Body.String(), "made-up") || strings.Contains(w.Body.String(), "probe7f3a") {
				t.Errorf("the answer repeats what was sent: %s", w.Body)
			}
		})
	}
	for name, c := range map[string]struct {
		tag  string
		code errcode.Code
	}{"no If-Match": {"", httpwire.CodeIfMatchRequired}, "a stale tag": {`"ANOTHERSTATE"`, httpwire.CodeStaleVersion}} {
		if w := f.send(t, http.MethodPut, "/api/settings/checks", c.tag, checksBody(60)); decodeEnvelope(t, w.Body).Code != c.code {
			t.Errorf("%s = %d %s, want %s", name, w.Code, w.Body, c.code)
		}
	}
	if len(f.saves) != 0 || f.landed != 0 {
		t.Errorf("refused saves told %+v and were put in force %d times", f.saves, f.landed)
	}
}

// TestSectionsAskForTheirRight: where Sonarr, Radarr and Prowlarr are asks for the right
// to the connections, every other section for the settings, a read and a save alike, for
// a person's key too, which then may change the address a stored key is sent to.
func TestSectionsAskForTheirRight(t *testing.T) {
	f := newSavesFixture(t)
	for section, body := range map[string]string{
		"sonarr": arrBody("http://sonarr:8989", ""), "indexer": `{"value":{"nyaa_torznab_url":"","ab_torznab_url":""}}`,
		"checks": checksBody(60), "filters": filtersBody("false"),
	} {
		needs, other := access.RightConnections, access.RightSettings
		if section == "checks" || section == "filters" {
			needs, other = other, needs
		}
		t.Run(section, func(t *testing.T) {
			f.as, _ = f.creds.bearer(t, time.Time{}, access.RightView, other)
			for _, w := range []*httptest.ResponseRecorder{f.get(t, "/api/settings/"+section, nil), f.put(t, section, body)} {
				if env := decodeEnvelope(t, w.Body); w.Code != http.StatusForbidden || env.Code != access.CodeRightRequired || !strings.Contains(env.Message, needs) {
					t.Errorf("without the right = %d %s %q, want 403 naming %s", w.Code, env.Code, env.Message, needs)
				}
			}
			f.as, _ = f.creds.bearer(t, time.Time{}, access.RightView, needs)
			f.save(t, section, body)
			if w := f.get(t, "/api/settings/"+section, nil); w.Code != http.StatusOK {
				t.Errorf("with the right the read answers %d", w.Code)
			}
		})
	}
}

// TestOnlyAPersonShortensTheHistory: an API key may keep finished checks longer, but not
// for a shorter time, by a save and by a file alike; a person may, who has just signed in.
func TestOnlyAPersonShortensTheHistory(t *testing.T) {
	f := newSavesFixture(t)
	person := f.as
	key, _ := f.creds.bearer(t, time.Time{}, allOfThe...)
	f.save(t, "checks", keepBody(15, 30))
	file := exported(t, f.readsFixture)
	f.as = key
	f.save(t, "checks", keepBody(15, 60))
	for what, w := range map[string]*httptest.ResponseRecorder{
		"value.keep_days":  f.put(t, "checks", keepBody(15, 59)),
		"checks.keep_days": f.send(t, http.MethodPost, "/api/settings/import", "", file),
	} {
		env := decodeEnvelope(t, w.Body)
		if got := said(&env); w.Code != http.StatusForbidden || env.Code != access.CodePersonRequired || !slices.Equal(got, []string{what + " person_required"}) {
			t.Errorf("%s of a key = %d %s %q, want it refused there", what, w.Code, env.Code, got)
		}
	}
	var is settingsapi.View[settings.Checks]
	if f.get(t, "/api/settings/checks", &is); is.Value.KeepDays != 60 {
		t.Errorf("kept for %d days after the refusals, want 60", is.Value.KeepDays)
	}
	f.as = f.creds.sessionCaller(t, time.Now().Add(-12*time.Hour), time.Time{})
	if w := f.put(t, "checks", keepBody(15, 59)); w.Code != http.StatusForbidden || decodeEnvelope(t, w.Body).Code != access.CodeRecentAuthRequired {
		t.Errorf("a person who signed in this morning = %d %s, want it asked for once more", w.Code, w.Body)
	}
	f.as = person
	storetest.Write(t, f.st, func(tx *store.Tx) error {
		for i, days := range []int{10, 59, 200} {
			rec := passes.Record{ID: uint64(i + 1), Kind: passes.KindQuick, Trigger: passes.SourceTimer, Started: readsT0.AddDate(0, 0, -days)}
			rec.At, rec.Result = rec.Started, passes.ResultOK
			if _, err := f.rd.Runs.Finish(tx, &rec); err != nil {
				return err
			}
		}
		return nil
	})
	var checked struct {
		Warnings []struct {
			OldestAt time.Time `json:"oldest_at"`
			Field    string    `json:"field"`
			Count    int       `json:"count"`
		} `json:"warnings"`
	}
	w := f.send(t, http.MethodPost, "/api/settings/checks/check", "", keepBody(15, 59))
	if err := json.Unmarshal(w.Body.Bytes(), &checked); err != nil {
		t.Fatal(err)
	}
	// The one of 59 days ago is too old by the time the first of them goes, a day later.
	if got := checked.Warnings; len(got) != 1 || got[0].Field != "value.keep_days" || got[0].Count != 2 || !got[0].OldestAt.Equal(readsT0.AddDate(0, 0, -200)) {
		t.Errorf("before the save the check says %s, want 2 and the oldest of 200 days ago", w.Body)
	}
	f.save(t, "checks", keepBody(15, 59))
}

// TestSecretsNeverCross: a key goes in and never comes out: not in an answer, a refusal,
// the history, an exported file or the log. What is answered is how it is.
func TestSecretsNeverCross(t *testing.T) {
	f := newSavesFixture(t)
	var all strings.Builder
	read := func(w *httptest.ResponseRecorder) string {
		all.WriteString(w.Body.String())
		return w.Body.String()
	}
	state := func(section, secret string) string {
		var v struct {
			Secrets map[string]string `json:"secrets"`
		}
		if err := json.Unmarshal([]byte(read(f.get(t, "/api/settings/"+section, nil))), &v); err != nil {
			t.Fatal(err)
		}
		return v.Secrets[secret]
	}
	key := `,"secrets":{"api_key":"` + keySentinel + `"}`
	read(f.save(t, "sonarr", arrBody("http://sonarr:8989", key)))
	read(f.save(t, "indexer", `{"value":{"nyaa_torznab_url":"http://p/1/api","ab_torznab_url":""},"secrets":{"prowlarr_key":"`+keySentinel+`","ab_passkey":"`+keySentinel+`"}}`))
	read(f.put(t, "radarr", arrBody("", key)))
	read(f.send(t, http.MethodPost, "/api/settings/radarr/check", "", arrBody("", key)))
	for _, whole := range []string{"sections", "changes", "export"} {
		read(f.get(t, "/api/settings/"+whole, nil))
	}
	if got := []string{state("sonarr", "api_key"), state("radarr", "api_key"), state("indexer", "prowlarr_key"), state("indexer", "ab_passkey")}; !slices.Equal(got, []string{"usable", "not_set", "usable", "usable"}) {
		t.Errorf("the secrets are %q", got)
	}
	read(f.save(t, "sonarr", arrBody("http://sonarr:8989", `,"clear":["api_key"]`)))
	if got := state("sonarr", "api_key"); got != "not_set" {
		t.Errorf("a cleared key is %q", got)
	}
	if !strings.Contains(all.String(), "secrets.api_key") || !strings.Contains(all.String(), ownerName) {
		t.Errorf("the history names neither the key nor who saved it: %s", all.String())
	}
	if strings.Contains(all.String()+f.logs.String(), keySentinel) {
		t.Error("a key came out again")
	}
}
