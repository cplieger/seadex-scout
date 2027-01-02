package server

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire/accesswiretest"
	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/keylock"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/callfail"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

var opContractFixture = store.Op{Name: "test.contract"}

// feedKeyTables commits each feed key write straight through the feed key
// table, as the composition's writer does.
type feedKeyTables struct{ f *readsFixture }

func (k feedKeyTables) CreateFeedKey(ctx context.Context, n *feedkeys.New, read FeedKeyRead) error {
	return k.f.st.Write(ctx, opContractFixture, func(tx *store.Tx) error {
		id, err := k.f.rd.FeedKeys.Create(tx, n, readsT0)
		if err != nil {
			return err
		}
		return read(tx.Read(), id)
	})
}

func (k feedKeyTables) RenameFeedKey(ctx context.Context, id uint64, name string, read FeedKeyRead) error {
	return k.f.st.Write(ctx, opContractFixture, func(tx *store.Tx) error {
		if err := k.f.rd.FeedKeys.Rename(tx, id, name); err != nil {
			return err
		}
		return read(tx.Read(), id)
	})
}

func (k feedKeyTables) RevokeFeedKey(ctx context.Context, id uint64, read FeedKeyRead) error {
	return k.f.st.Write(ctx, opContractFixture, func(tx *store.Tx) error {
		if err := k.f.rd.FeedKeys.Revoke(tx, id, readsT0); err != nil {
			return err
		}
		return read(tx.Read(), id)
	})
}

// ignoreTables edits the ignore list with nothing that follows from it.
type ignoreTables struct{ f *readsFixture }

func (g ignoreTables) SetIgnored(ctx context.Context, who string, id int, ignored bool) (copies int, err error) {
	return 0, g.f.st.Write(ctx, opContractFixture, func(tx *store.Tx) error {
		ctx, q := tx.Read().SQL()
		_, err := g.f.rd.Settings.Filters.Change(ctx, q, who, func(v *settings.Filters) error {
			v.SetIgnored(id, ignored)
			return nil
		})
		return err
	})
}

// sameVerifier answers every copy of an entry unchanged.
type sameVerifier struct{}

func (sameVerifier) VerifyEntry(context.Context, int) ([]scout.CopyCheck, error) {
	return []scout.CopyCheck{{Answer: scout.CheckSame, Key: frierenKey}}, nil
}

// connectedTester answers every connection test connected.
type connectedTester struct{}

func (connectedTester) TestArr(context.Context, ArrTarget, time.Duration) (arrwalk.Connection, error) {
	return arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3, Items: 3}, nil
}

func (connectedTester) TestProwlarr(_ context.Context, tracker, _ string, _ masked.Secret) (indexer.Checked, error) {
	if tracker == "ab" {
		return indexer.Checked{Class: indexer.ClassCredentials, Status: 401, Call: callfail.Of(httpclient.NewStatusError(401, 0))}, nil
	}
	return indexer.Checked{}, nil
}

// radarrKey is the hexadecimal release_key of the contract fixture's radarr
// copy, the shape a dismissal body takes.
const radarrKey = "0123456789abcdef0123456789abcdef"

// removed is the entry whose override the contract takes away.
const removed = 77

// contractAPI is the product API over every handler, on the reads
// fixture's store with its library seeded, each writer committing through
// the store's tables; dropped is the id of a queued pass the cases cancel.
func contractAPI(t *testing.T) (f *readsFixture, api *httpwire.API, dropped uint64) {
	t.Helper()
	f = newReadsFixture(t)
	seedLibrary(t, f)
	f.write(t, func(tx *store.Tx) error {
		c := frierenCopy()
		c.Judged.ReleaseKey = radarrKey
		_, err := f.rd.View.Put(tx, view.Key{Arr: "radarr", AniListID: frieren}, c, view.PutOptions{Now: readsT0})
		return err
	})
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Overrides.Apply(tx, &overrides.Save{
			Now: readsT0, AniListID: removed, Body: []byte(`{"anilist_id":77,"tmdb_movies":[1]}`), Against: store.Against{Tag: store.Unsaved},
		})
		return err
	})
	// The owner looked before anything of the library was there.
	f.write(t, func(tx *store.Tx) error {
		_, err := f.rd.Triage.MarkSeen(tx, f.creds.ownerVisit(), 1, readsT0)
		return err
	})
	f.gate(t, readsT0, frierenKey)
	ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{} }, f.st, f.rd.Runs)
	queued, err := ex.Start(passes.Request{Kind: passes.KindReevaluate, Source: passes.SourceUI})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{People: f.creds.people, Keys: sealed.NewEphemeral(), Sections: f.rd.Settings, File: f.st.File, Backups: backupsOf(t, f.st, f.rd.Settings), Deps: Deps{
		Reads: f.rd, Passes: ex, Verifier: sameVerifier{}, EntryLocks: keylock.New(cmp.Compare[int]),
		Dismissals: f.rd.Triage.Commands(f.st, f.rd.now), Ignores: ignoreTables{f},
		Overrides: tableWriter{f}, Previewer: fixturePreview{&overridesFixture{}},
		Settings: f, FeedKeys: feedKeyTables{f}, Connections: connectedTester{},
	}}
	api, _, err = newAPI(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return f, api, queued.ID
}

// codeKeyUnsupported is httpwire's refusal of an Idempotency-Key on a row
// that takes none.
const codeKeyUnsupported errcode.Code = "idempotency_key_unsupported"

// findingOf is the id of the finding f's ledger holds.
func findingOf(t *testing.T, f *readsFixture) string {
	t.Helper()
	var id string
	storetest.Read(t, f.st, func(r *store.ReadTx) (err error) {
		id, err = store.Value[string](r, "select finding from alerts")
		return err
	})
	return id
}

// answered is what as reads at target.
func answered(t *testing.T, f *readsFixture, api *httpwire.API, as caller, target string) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	overTLS(r)
	as(r)
	f.resolve(t, r)
	w := httptest.NewRecorder()
	api.ServeHTTP(w, pastGate(t, api, r))
	if w.Code != http.StatusOK {
		t.Fatalf("%s = %d %s, want 200", target, w.Code, w.Body)
	}
	return w.Body.String()
}

// tagAt is the tag of what as reads at target, as a save of it names it.
func tagAt(t *testing.T, f *readsFixture, api *httpwire.API, as caller, target string) string {
	t.Helper()
	var is struct {
		Tag string `json:"tag"`
	}
	if err := json.Unmarshal([]byte(answered(t, f, api, as, target)), &is); err != nil || is.Tag == "" {
		t.Fatalf("%s has no tag: %v", target, err)
	}
	return `"` + is.Tag + `"`
}

// exported is f's settings as a file.
func exported(t *testing.T, f *readsFixture) string {
	t.Helper()
	db, err := f.st.File()
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.rd.Settings.All.Export(t.Context(), db, nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// productCase is one request of the product contract and the answer it
// is built to get: a success when want is empty, else the refusal code.
type productCase struct {
	row  string
	want errcode.Code
	req  *http.Request
}

// productCases are an allowed case and a refusal of every product row but
// the event stream, whose answer Contract cannot read, built over f's store
// and accounts and served in order: a refusal that names stored state
// follows the case that wrote it.
func productCases(t *testing.T, f *readsFixture, api *httpwire.API, dropped uint64) []productCase {
	t.Helper()
	owner := f.creds.ownerCaller(t)
	readKey, _ := f.creds.bearer(t, time.Time{}, reading...)
	workKey, _ := f.creds.bearer(t, time.Time{}, working...)
	allKey, _ := f.creds.bearer(t, time.Time{}, allOfThe...)
	blindKey, _ := f.creds.bearer(t, time.Time{}, access.RightSettings)
	al := strconv.Itoa(frieren)
	var out []productCase
	add := func(row string, want errcode.Code, as caller, method, target, ifMatch, body string) {
		var r *http.Request
		if method == http.MethodGet {
			r = httptest.NewRequest(method, target, nil)
			r.Host = "192.0.2.10:29300"
		} else {
			r = unsafeRequest(method, target, ifMatch, body)
		}
		overTLS(r)
		if as != nil {
			as(r)
		}
		f.resolve(t, r)
		out = append(out, productCase{row: row, want: want, req: r})
	}
	get := func(row string, want errcode.Code, as caller, target string) {
		add(row, want, as, http.MethodGet, target, "", "")
	}

	for _, open := range []struct{ row, target string }{
		{"document.get", "/api/openapi.json"},
		{"document.reference", "/api/reference"},
		{"document.version", "/api/version"},
		{"document.api_catalog", "/.well-known/api-catalog"},
	} {
		get(open.row, "", nil, open.target)
		keyed := httptest.NewRequest(http.MethodGet, open.target, nil)
		keyed.Header.Set("Idempotency-Key", "contract-1")
		out = append(out, productCase{row: open.row, want: codeKeyUnsupported, req: keyed})
	}

	for _, read := range []struct{ row, target string }{
		{"bootstrap.get", "/api/bootstrap"},
		{"library.list", "/api/library"},
		{"feed.get", "/api/feed"},
		{"status.get", "/api/status"},
		{"status.codes.all", "/api/status/codes/all"},
		{"tags.all", "/api/tags/all"},
		{"arr_tags.all", "/api/arr-tags/all"},
		{"overrides.all", "/api/overrides/all"},
		{"overrides.export", "/api/overrides/export"},
	} {
		get(read.row, "", readKey, read.target)
		get(read.row, access.CodeAuthRequired, nil, read.target)
	}
	get("entries.get", "", owner, "/api/entries/"+al)
	get("entries.get", wire.CodeNotFound, owner, "/api/entries/9")
	get("entries.grabs", "", readKey, "/api/entries/"+al+"/grabs")
	get("entries.grabs", wire.CodeNotFound, owner, "/api/entries/9/grabs")
	get("findings.get", "", readKey, "/api/findings/"+findingOf(t, f))
	get("findings.get", access.CodeAuthRequired, nil, "/api/findings/"+findingOf(t, f))
	get("findings.get", wire.CodeNotFound, owner, "/api/findings/000000000000")
	get("findings.get", codeInvalidPath, owner, "/api/findings/00000000000G")
	get("activity.list", "", owner, "/api/activity")
	get("activity.list", wire.CodeBadQuery, owner, "/api/activity?kind=nope")
	get("library.counts", "", readKey, "/api/library/counts")
	get("library.counts", wire.CodeBadQuery, owner, "/api/library/counts?need=nope")
	get("library.export", "", readKey, "/api/library/export?format=csv")
	get("library.export", wire.CodeBadQuery, owner, "/api/library/export")
	get("releases.list", "", owner, "/api/releases")
	get("releases.list", wire.CodeBadQuery, owner, "/api/releases?status=nope")
	get("status.component.get", "", owner, "/api/status/components/store")
	get("status.component.get", wire.CodeNotFound, owner, "/api/status/components/arr:nope")
	for _, section := range f.rd.Settings.All.Names() {
		get("settings."+section+".get", "", owner, "/api/settings/"+section)
		lacks := readKey
		if section == settings.SectionBackups { // whoever may look reads it
			lacks = blindKey
		}
		get("settings."+section+".get", access.CodeRightRequired, lacks, "/api/settings/"+section)
	}
	for _, whole := range []string{"sections", "changes", "export"} {
		get("settings."+whole, "", owner, "/api/settings/"+whole)
		get("settings."+whole, access.CodeRightRequired, readKey, "/api/settings/"+whole)
	}
	add("settings.confirm", "", owner, http.MethodPost, "/api/settings/confirm", tagAt(t, f, api, owner, "/api/settings/sections"), "")
	add("settings.confirm", access.CodePersonRequired, allKey, http.MethodPost, "/api/settings/confirm", `"ANOTHERSTATE"`, "")
	get("lists.now", "", readKey, "/api/lists/now?kind=library")
	get("lists.now", access.CodeAuthRequired, nil, "/api/lists/now?kind=library")
	get("feed_keys.all", "", allKey, "/api/feed/keys/all")
	get("feed_keys.all", access.CodeRightRequired, readKey, "/api/feed/keys/all")

	add("feed_keys.create", "", owner, http.MethodPost, "/api/feed/keys", "", `{"name":"laptop"}`)
	add("feed_keys.create", wire.CodeFeedKeyNameTaken, owner, http.MethodPost, "/api/feed/keys", "", `{"name":"Laptop"}`)
	add("feed_keys.rename", "", owner, http.MethodPost, "/api/feed/keys/1/rename", "", `{"name":"desk"}`)
	add("feed_keys.rename", wire.CodeNotFound, owner, http.MethodPost, "/api/feed/keys/9/rename", "", `{"name":"desk"}`)
	add("feed_keys.delete", "", owner, http.MethodDelete, "/api/feed/keys/1", "", "")
	add("feed_keys.delete", wire.CodeNotFound, owner, http.MethodDelete, "/api/feed/keys/9", "", "")

	add("passes.start", "", owner, http.MethodPost, "/api/passes", "", `{"kind":"tick"}`)
	add("passes.start", wire.CodeJobRunning, owner, http.MethodPost, "/api/passes", "", `{"kind":"tick"}`)
	add("passes.cancel", "", owner, http.MethodPost, "/api/passes/"+strconv.FormatUint(dropped, 10)+"/cancel", "", "")
	add("passes.cancel", wire.CodePassNotFound, owner, http.MethodPost, "/api/passes/999/cancel", "", "")
	add("entries.recheck", "", owner, http.MethodPost, "/api/entries/"+al+"/recheck", "", "")
	add("entries.recheck", wire.CodeNotFound, owner, http.MethodPost, "/api/entries/9/recheck", "", "")
	add("entries.verify", "", owner, http.MethodPost, "/api/entries/"+al+"/verify", "", "")
	add("entries.verify", wire.CodeNotFound, owner, http.MethodPost, "/api/entries/9/verify", "", "")

	one := "/api/copies/" + al + "/radarr"
	key := `{"release_key":"` + radarrKey + `"}`
	item := `{"release_key":"` + radarrKey + `","arr":"radarr","al_id":` + al + `}`
	restore := `{"arr":"radarr","al_id":` + al + `}`
	add("copies.dismiss", "", owner, http.MethodPost, one+"/dismiss", "", key)
	add("copies.dismiss", wire.CodeNotFound, owner, http.MethodPost, "/api/copies/9/radarr/dismiss", "", key)
	add("copies.restore", "", owner, http.MethodPost, one+"/restore", "", "")
	add("copies.restore", access.CodeRightRequired, readKey, http.MethodPost, one+"/restore", "", "")
	add("copies.dismiss_many", "", workKey, http.MethodPost, "/api/copies/dismiss-many", "", `{"items":[`+item+`]}`)
	add("copies.dismiss_many", wire.CodeDuplicateItem, owner, http.MethodPost, "/api/copies/dismiss-many", "", `{"items":[`+item+`,`+item+`]}`)
	add("copies.restore_many", "", owner, http.MethodPost, "/api/copies/restore-many", "", `{"items":[`+restore+`]}`)
	add("copies.restore_many", wire.CodeDuplicateItem, owner, http.MethodPost, "/api/copies/restore-many", "", `{"items":[`+restore+`,`+restore+`]}`)
	add("last_seen.mark", "", owner, http.MethodPost, "/api/me/last-seen/mark", "", `{"seq":1}`)
	add("last_seen.mark", codeInvalidBody, owner, http.MethodPost, "/api/me/last-seen/mark", "", `{"seq":"1"}`)
	add("last_seen.mark", "", owner, http.MethodPost, "/api/me/last-seen/mark", "", `{"seq":2}`)
	add("last_seen.undo", httpwire.CodeStaleVersion, owner, http.MethodPost, "/api/me/last-seen/undo", "", `{"undo_of":999}`)
	add("last_seen.undo", "", owner, http.MethodPost, "/api/me/last-seen/undo", "", `{"undo_of":2}`)

	arr := `{"value":{"url":"http://other.test","public_url":"","enabled":false}%s}`
	key2 := `,"secrets":{"api_key":"made-up-key"}`
	bodies := map[string]string{
		"sonarr": fmt.Sprintf(arr, ""), "radarr": fmt.Sprintf(arr, ""),
		"indexer": `{"value":{"nyaa_torznab_url":"","ab_torznab_url":""}}`,
		"checks":  checksBody(60),
		"filters": `{"value":{"exclude_tags":{},"arr_tags_include":[],"arr_tags_exclude":[],"ignore":[],"exclude_remux":false,"require_dual_audio":false,"exclude_specials":false,"animebytes":false}}`,
		"display": `{"value":{"columns":[],"include_alt_upgrades":false,"shortcuts_off":false}}`,
		"log":     `{"value":{"level":"info","format":"json"}}`,
		"general": `{"value":{"time_zone":"Europe/Paris"}}`,
		"backups": `{"value":{"hour":4,"nightly":7,"by_hand":7,"by_key":3}}`,
	}
	for _, section := range f.rd.Settings.All.Names() {
		row, at := "settings."+section+".save", "/api/settings/"+section
		add(row+".check", "", owner, http.MethodPost, at+"/check", "", bodies[section])
		add(row+".check", codeInvalidBody, owner, http.MethodPost, at+"/check", "", `{"value":{},"nope":1}`)
		add(row, "", owner, http.MethodPut, at, f.sectionTag(t, section), bodies[section])
		add(row, httpwire.CodeStaleVersion, owner, http.MethodPut, at, `"ANOTHERSTATE"`, bodies[section])
	}
	for section, body := range map[string]string{
		"address": `{"value":{"address":"","aliases":["https://scout.example.org"]}}`,
		"factors": `{"value":{"second_factor":true,"owner_passwords_only":true}}`,
		"stay":    `{"value":{"trusted_days":7,"other_minutes":60}}`,
	} {
		row, at := "signin."+section, "/api/signin/"+section
		get(row+".get", "", allKey, at)
		get(row+".get", access.CodeRightRequired, readKey, at)
		add(row+".save.check", "", owner, http.MethodPost, at+"/check", "", body)
		add(row+".save.check", access.CodePersonRequired, allKey, http.MethodPost, at+"/check", "", body)
		add(row+".save", access.CodePersonRequired, allKey, http.MethodPut, at, `"ANOTHERSTATE"`, body)
		add(row+".save", "", owner, http.MethodPut, at, tagAt(t, f, api, owner, at), body)
	}
	for _, whole := range []string{"sections", "changes", "export"} {
		get("signin."+whole, "", allKey, "/api/signin/"+whole)
		get("signin."+whole, access.CodeRightRequired, readKey, "/api/signin/"+whole)
	}
	add("signin.import", "", owner, http.MethodPost, "/api/signin/import", "", answered(t, f, api, owner, "/api/signin/export"))
	add("signin.import", "settings_file_foreign", owner, http.MethodPost, "/api/signin/import", "", `{"app":"another"}`)
	add("settings.import", "", owner, http.MethodPost, "/api/settings/import", "", exported(t, f))
	add("settings.import.check", "", owner, http.MethodPost, "/api/settings/import/check", "", exported(t, f))
	add("settings.import.check", "settings_file_foreign", owner, http.MethodPost, "/api/settings/import/check", "", `{"app":"another"}`)
	add("settings.import", "settings_file_foreign", owner, http.MethodPost, "/api/settings/import", "", `{"app":"another"}`)
	add("entries.ignore", "", owner, http.MethodPost, "/api/entries/"+al+"/ignore", "", "")
	add("entries.ignore", access.CodeRightRequired, readKey, http.MethodPost, "/api/entries/"+al+"/ignore", "", "")
	add("entries.unignore", "", owner, http.MethodPost, "/api/entries/"+al+"/unignore", "", "")
	add("entries.unignore", access.CodeRightRequired, readKey, http.MethodPost, "/api/entries/"+al+"/unignore", "", "")
	add("settings.sonarr.test", "", allKey, http.MethodPost, "/api/settings/sonarr/test", "", fmt.Sprintf(arr, key2))
	add("settings.sonarr.test", wire.CodeCooldownActive, allKey, http.MethodPost, "/api/settings/sonarr/test", "", fmt.Sprintf(arr, key2))
	add("settings.radarr.test", codeInvalidBody, allKey, http.MethodPost, "/api/settings/radarr/test", "", fmt.Sprintf(arr, ""))
	add("settings.radarr.test", "", allKey, http.MethodPost, "/api/settings/radarr/test", "", fmt.Sprintf(arr, key2))
	prowlarr := `{"value":{"nyaa_torznab_url":"http://prowlarr.test/1/api","ab_torznab_url":"http://prowlarr.test/2/api"}%s}`
	add("settings.indexer.test", codeInvalidBody, allKey, http.MethodPost, "/api/settings/indexer/test", "", fmt.Sprintf(prowlarr, ""))
	add("settings.indexer.test", "", allKey, http.MethodPost, "/api/settings/indexer/test", "", fmt.Sprintf(prowlarr, `,"secrets":{"prowlarr_key":"made-up-key"}`))
	add("store.verify", "", owner, http.MethodPost, "/api/store/verify", "", "")
	add("store.verify", access.CodeRightRequired, workKey, http.MethodPost, "/api/store/verify", "", "")
	add("store.verify", "", allKey, http.MethodPost, "/api/store/verify", "", "")

	override := "/api/overrides/" + al
	record := `{"record":{"anilist_id":` + al + `,"tvdb_id":424536,"season_tvdb":1}}`
	add("overrides.preview", "", owner, http.MethodPost, override+"/preview", "", record)
	add("overrides.preview", wire.CodeOverridesInvalid, owner, http.MethodPost, override+"/preview", "", `{"record":{"anilist_id":1}}`)
	add("overrides.save", "", owner, http.MethodPut, override, f.tag(1), record)
	add("overrides.save", httpwire.CodeStaleVersion, owner, http.MethodPut, override, f.tag(1), `{"record":{"anilist_id":`+al+`}}`)
	add("overrides.delete", wire.CodeOverrideNotFound, owner, http.MethodDelete, "/api/overrides/9", f.tag(0), "")
	add("overrides.delete", "", owner, http.MethodDelete, "/api/overrides/"+strconv.Itoa(removed), f.tag(1), "")
	add("overrides.import", "", owner, http.MethodPost, "/api/overrides/import", "", importJSON(`[`+akiraRecord+`]`, false, false))
	add("overrides.import", wire.CodeOverridesInvalid, owner, http.MethodPost, "/api/overrides/import", "", importJSON(`{"anilist_id":1}`, false, false))
	return out
}

// TestProductContract holds every answer of the product API, over the real
// handler set and store, to its row's declared statuses, types and union
// (httpwiretest.Contract), with an allowed case and a refusal of every row
// but the event stream.
func TestProductContract(t *testing.T) {
	t.Run("every row has an allowed case and a refusal", func(t *testing.T) {
		f, api, dropped := contractAPI(t)
		allowed, refused := map[string]bool{}, map[string]bool{}
		for _, c := range productCases(t, f, api, dropped) {
			w := httptest.NewRecorder()
			api.ServeHTTP(w, pastGate(t, api, c.req))
			if c.want == "" {
				allowed[c.row] = true
				if w.Code < 200 || w.Code > 299 {
					t.Errorf("%s %s %s = %d %s, want a success", c.row, c.req.Method, c.req.URL, w.Code, w.Body)
				}
				continue
			}
			refused[c.row] = true
			if env, err := httpwire.DecodeEnvelope(w.Body.Bytes()); err != nil || env.Code != c.want {
				t.Errorf("%s %s %s = %d %s, want %s", c.row, c.req.Method, c.req.URL, w.Code, w.Body, c.want)
			}
		}
		for _, ep := range api.Table().Endpoints {
			// The library tests its own calls over the backups, and TestARestoreOverTheAPI ours.
			if ep.Adapter != "access" && ep.Adapter != "backupapi" && ep.Kind != httpwire.Stream && (!allowed[ep.Name] || !refused[ep.Name]) {
				t.Errorf("row %q: allowed case %t, refusal %t; want both", ep.Name, allowed[ep.Name], refused[ep.Name])
			}
		}
	})
	t.Run("contract", func(t *testing.T) {
		f, api, dropped := contractAPI(t)
		var cases []httpwiretest.Case
		for _, c := range productCases(t, f, api, dropped) {
			cases = append(cases, httpwiretest.Case{Row: c.row, Request: pastGate(t, api, c.req)})
		}
		httpwiretest.Contract(t, api, cases)
	})
}

// TestWhoMayCallEachRow serves every row of the app once per person and key of
// access's own test accounts, each let in or refused as its right says.
func TestWhoMayCallEachRow(t *testing.T) {
	guard := accesswiretest.Guard(t, signin.Rights())
	rate, err := httpserver.NewKeyedRateLimiter(httpserver.KeyedRate{Burst: 1000, Interval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	st, sections := storetest.Open(t), settings.New(sealed.NewEphemeral())
	table, err := wirespec.Table(guard, rate, &wirespec.SettingsBehind{
		Sections: sections, People: newCredentials(t, st).people, File: st.File, Who: Who, Backups: backupsOf(t, st, sections),
	})
	if err != nil {
		t.Fatal(err)
	}
	httpwiretest.AccessMatrix(t, table, guard, accesswiretest.Credentials(t, signin.Rights()), accesswiretest.Expect,
		httpwire.WithSealer(sealed.NewEphemeral()), httpwire.WithSchema(wirespec.ProductDocument()),
		httpwire.WithKeyRate(rate), httpwire.WithCursorOwner(func(p httpwire.Principal) string { return p.Credential() }))
}

// TestWritesSentAgain holds the saves that a client sends again by itself to
// httpwire's rules for them, across a restart too. A correction is read only
// inside its entry, which Resend cannot follow: TestOverrideSentAgain has it.
func TestWritesSentAgain(t *testing.T) {
	keys := sealed.NewEphemeral()
	fixture := func(t *testing.T) (*readsFixture, func() *httpwire.API) {
		f := newReadsFixture(t)
		return f, func() *httpwire.API {
			api, _, err := newAPI(&Config{People: f.creds.people, Keys: keys, Sections: f.rd.Settings, File: f.st.File, Backups: backupsOf(t, f.st, f.rd.Settings), Deps: Deps{
				Reads: f.rd, Overrides: tableWriter{f}, Previewer: fixturePreview{&overridesFixture{}}, Settings: f,
			}}, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			return api
		}
	}
	const display = `{"value":{"columns":["%s"],"include_alt_upgrades":false,"shortcuts_off":false}}`
	for name, c := range map[string]struct {
		write, read, body, change string
	}{
		"checks":  {"/api/settings/checks", "/api/settings/checks", checksBody(60), checksBody(90)},
		"display": {"/api/settings/display", "/api/settings/display", fmt.Sprintf(display, "title"), fmt.Sprintf(display, "size")},
	} {
		t.Run(name, func(t *testing.T) {
			f, start := fixture(t)
			owner := f.creds.ownerCaller(t)
			key, _ := f.creds.bearer(t, time.Time{}, allOfThe...)
			request := func(method, target, body string) *http.Request {
				r := unsafeRequest(method, target, "", body)
				if method == http.MethodGet {
					r = httptest.NewRequest(method, target, nil)
				}
				overTLS(r)
				owner(r)
				return pastGate(t, start(), r)
			}
			w := &httpwiretest.Rewrite{
				Start: start, Write: request(http.MethodPut, c.write, c.body), Change: request(http.MethodPut, c.write, c.change),
				Other: func(r *http.Request) *http.Request {
					out := r.Clone(r.Context())
					out.Header.Del("Cookie")
					out.Header.Del("Sec-Fetch-Site")
					out.Header.Del("Account-Expect")
					key(out)
					return out
				},
				Reads: []*http.Request{request(http.MethodGet, c.read, "")},
			}
			httpwiretest.Resend(t, w)
		})
	}
}
