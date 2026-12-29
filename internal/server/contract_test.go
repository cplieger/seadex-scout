package server

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/httpwire/httpwiretest"
	"github.com/cplieger/go/keylock"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/feedkeys"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/scout"
	"github.com/cplieger/seadex-scout/internal/settings"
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

// ignoreTables edits the Filters part's ignore list through the settings
// table, as the composition's writer does.
type ignoreTables struct{ f *readsFixture }

func (g ignoreTables) SetIgnored(ctx context.Context, id int, ignored bool) (settings.Saved, error) {
	var saved settings.Saved
	err := g.f.st.Write(ctx, opContractFixture, func(tx *store.Tx) error {
		filters, err := g.f.rd.Settings.Filters(tx.Read())
		if err != nil {
			return err
		}
		meta, err := g.f.rd.Settings.Meta(tx.Read(), settings.PartFilters)
		if err != nil {
			return err
		}
		if slices.Contains(filters.Ignore, id) == ignored {
			saved = settings.Saved{Part: &filters, Version: meta.Version, SavedAt: meta.SavedAt}
			return nil
		}
		if ignored {
			filters.Ignore = append(filters.Ignore, id)
		} else {
			filters.Ignore = slices.DeleteFunc(filters.Ignore, func(v int) bool { return v == id })
		}
		saved, err = g.f.rd.Settings.Apply(tx, &filters, meta.Version, readsT0)
		return err
	})
	return saved, err
}

// sameVerifier answers every copy of an entry unchanged.
type sameVerifier struct{}

func (sameVerifier) VerifyEntry(context.Context, int) ([]scout.CopyCheck, error) {
	return []scout.CopyCheck{{Answer: scout.CheckSame, Key: frierenKey}}, nil
}

// connectedTester answers every connection test connected, with the saved
// URLs below.
type connectedTester struct{}

func (connectedTester) Saved(arr string) ArrTarget {
	return ArrTarget{Arr: arr, URL: "http://" + arr + ".test", Key: masked.NewSecret("contract-key")}
}

func (connectedTester) TestConnection(context.Context, ArrTarget, string, time.Duration) (arrwalk.Connection, error) {
	return arrwalk.Connection{Version: "4.0.20.3014", API: arrapi.APIv3, Items: 3}, nil
}

// radarrKey is the hexadecimal release_key of the contract fixture's radarr
// copy, the shape a dismissal body takes.
const radarrKey = "0123456789abcdef0123456789abcdef"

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
	f.gate(t, readsT0, frierenKey)
	ex := passes.NewExecutor(func(context.Context, passes.Request) passes.Outcome { return passes.Outcome{} }, f.st, f.rd.Runs)
	queued, err := ex.Start(passes.Request{Kind: passes.KindReevaluate, Source: passes.SourceUI})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Auth: f.creds.tree(), Deps: Deps{
		Reads: f.rd, Passes: ex, Verifier: sameVerifier{}, EntryLocks: keylock.New(cmp.Compare[int]),
		Dismissals: f.rd.Triage.Commands(f.st, f.rd.now), Ignores: ignoreTables{f},
		Overrides: tableWriter{f}, Previewer: fixturePreview{&overridesFixture{}},
		Settings: applyWriter{f}, FeedKeys: feedKeyTables{f}, LogLevel: new(slog.LevelVar), Connections: connectedTester{},
	}}
	api, err = newAPI(cfg, slog.New(slog.DiscardHandler))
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
func productCases(t *testing.T, f *readsFixture, dropped uint64) []productCase {
	t.Helper()
	owner := f.creds.ownerCaller(t)
	readKey, _ := f.creds.bearer(t, time.Time{}, wirespec.ScopeRead)
	operateKey, _ := f.creds.bearer(t, time.Time{}, wirespec.ScopeOperate)
	adminKey, _ := f.creds.bearer(t, time.Time{}, wirespec.ScopeAdmin)
	al := strconv.Itoa(frieren)
	var out []productCase
	add := func(row string, want errcode.Code, as caller, method, target, ifMatch, body string) {
		var r *http.Request
		if method == http.MethodGet {
			r = httptest.NewRequest(method, target, nil)
			r.Host = "192.0.2.10:9118"
		} else {
			r = unsafeRequest(method, target, ifMatch, body)
		}
		overTLS(r)
		if as != nil {
			as(r)
		}
		out = append(out, productCase{row: row, want: want, req: r})
	}
	get := func(row string, want errcode.Code, as caller, target string) {
		add(row, want, as, http.MethodGet, target, "", "")
	}

	for _, open := range []struct{ row, target string }{
		{"meta.openapi", "/api/openapi.json"},
		{"meta.reference", "/api/reference"},
	} {
		get(open.row, "", nil, open.target)
		keyed := httptest.NewRequest(http.MethodGet, open.target, nil)
		keyed.Header.Set("Idempotency-Key", "contract-1")
		out = append(out, productCase{row: open.row, want: codeKeyUnsupported, req: keyed})
	}

	for _, read := range []struct{ row, target string }{
		{"bootstrap.get", "/api/bootstrap"},
		{"library.get", "/api/library"},
		{"feed.get", "/api/feed"},
		{"health.list", "/api/health"},
		{"tags.list", "/api/tags"},
		{"arr_tags.list", "/api/arr-tags"},
		{"overrides.list", "/api/overrides"},
		{"overrides.export", "/api/overrides/export"},
	} {
		get(read.row, "", readKey, read.target)
		get(read.row, wire.CodeAuthRequired, nil, read.target)
	}
	get("entries.get", "", owner, "/api/entries/"+al)
	get("entries.get", wire.CodeNotFound, owner, "/api/entries/9")
	get("entries.grabs", "", readKey, "/api/entries/"+al+"/grabs")
	get("entries.grabs", wire.CodeNotFound, owner, "/api/entries/9/grabs")
	get("findings.get", "", readKey, "/api/findings/"+findingOf(t, f))
	get("findings.get", wire.CodeAuthRequired, nil, "/api/findings/"+findingOf(t, f))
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
	get("health.get", "", owner, "/api/health/store")
	get("health.get", wire.CodeNotFound, owner, "/api/health/arr:nope")
	get("settings.get", "", owner, "/api/settings/checks")
	get("settings.get", wire.CodeNotFound, owner, "/api/settings/nope")
	get("feed_keys.list", "", adminKey, "/api/feed/keys")
	get("feed_keys.list", wire.CodeAuthScopeRequired, readKey, "/api/feed/keys")

	add("feed_keys.create", "", owner, http.MethodPost, "/api/feed/keys", "", `{"name":"laptop"}`)
	add("feed_keys.create", wire.CodeFeedKeyNameTaken, owner, http.MethodPost, "/api/feed/keys", "", `{"name":"Laptop"}`)
	add("feed_keys.rename", "", owner, http.MethodPatch, "/api/feed/keys/1", "", `{"name":"desk"}`)
	add("feed_keys.rename", wire.CodeNotFound, owner, http.MethodPatch, "/api/feed/keys/9", "", `{"name":"desk"}`)
	add("feed_keys.revoke", "", owner, http.MethodDelete, "/api/feed/keys/1", "", "")
	add("feed_keys.revoke", wire.CodeNotFound, owner, http.MethodDelete, "/api/feed/keys/9", "", "")

	add("passes.start", "", owner, http.MethodPost, "/api/passes", "", `{"kind":"tick"}`)
	add("passes.start", wire.CodeJobRunning, owner, http.MethodPost, "/api/passes", "", `{"kind":"tick"}`)
	add("passes.cancel", "", owner, http.MethodDelete, "/api/passes/"+strconv.FormatUint(dropped, 10), "", "")
	add("passes.cancel", wire.CodePassNotFound, owner, http.MethodDelete, "/api/passes/999", "", "")
	add("entries.recheck", "", owner, http.MethodPost, "/api/entries/"+al+"/recheck", "", "")
	add("entries.recheck", wire.CodeNotFound, owner, http.MethodPost, "/api/entries/9/recheck", "", "")
	add("entries.verify", "", owner, http.MethodPost, "/api/entries/"+al+"/verify", "", "")
	add("entries.verify", wire.CodeNotFound, owner, http.MethodPost, "/api/entries/9/verify", "", "")

	dismissal := "/api/triage/dismissals/" + al + "/radarr"
	key := `{"release_key":"` + radarrKey + `"}`
	item := `{"release_key":"` + radarrKey + `","arr":"radarr","al_id":` + al + `}`
	restore := `{"arr":"radarr","al_id":` + al + `}`
	add("dismissals.set", "", owner, http.MethodPut, dismissal, "", key)
	add("dismissals.set", wire.CodeNotFound, owner, http.MethodPut, "/api/triage/dismissals/9/radarr", "", key)
	add("dismissals.clear", "", owner, http.MethodDelete, dismissal, "", "")
	add("dismissals.clear", wire.CodeAuthScopeRequired, readKey, http.MethodDelete, dismissal, "", "")
	add("dismissals.bulk_set", "", owner, http.MethodPost, "/api/triage/dismissals", "", `{"items":[`+item+`]}`)
	add("dismissals.bulk_set", wire.CodeDuplicateItem, owner, http.MethodPost, "/api/triage/dismissals", "", `{"items":[`+item+`,`+item+`]}`)
	add("dismissals.bulk_clear", "", owner, http.MethodPost, "/api/triage/dismissals/restore", "", `{"items":[`+restore+`]}`)
	add("dismissals.bulk_clear", wire.CodeDuplicateItem, owner, http.MethodPost, "/api/triage/dismissals/restore", "", `{"items":[`+restore+`,`+restore+`]}`)
	ignore := "/api/settings/filters/ignore/" + al
	add("ignore.set", "", owner, http.MethodPut, ignore, "", "")
	add("ignore.set", wire.CodeAuthScopeRequired, readKey, http.MethodPut, ignore, "", "")
	add("ignore.clear", "", owner, http.MethodDelete, ignore, "", "")
	add("ignore.clear", wire.CodeAuthScopeRequired, readKey, http.MethodDelete, ignore, "", "")
	add("last_seen.set", "", owner, http.MethodPut, "/api/me/last-seen", "", `{"seq":1}`)
	add("last_seen.set", codeInvalidBody, owner, http.MethodPut, "/api/me/last-seen", "", `{"seq":"1"}`)
	add("last_seen.set", "", owner, http.MethodPut, "/api/me/last-seen", "", `{"seq":2}`)
	add("last_seen.undo", wire.CodeStaleVersion, owner, http.MethodPost, "/api/me/last-seen/undo", "", `{"undo_of":999}`)
	add("last_seen.undo", "", owner, http.MethodPost, "/api/me/last-seen/undo", "", `{"undo_of":2}`)

	add("settings.save", "", owner, http.MethodPut, "/api/settings/checks", f.tag(0), checksBody)
	add("settings.save", wire.CodeStaleVersion, owner, http.MethodPut, "/api/settings/checks", f.tag(0), checksBody)
	add("settings.test_connection", "", adminKey, http.MethodPost, "/api/settings/connections/sonarr/test", "", `{}`)
	add("settings.test_connection", wire.CodePersonRequired, adminKey, http.MethodPost, "/api/settings/connections/radarr/test", "", `{"url":"http://other.test"}`)
	add("settings.log_level", "", owner, http.MethodPut, "/api/log-level", "", `{"level":"debug"}`)
	add("settings.log_level", codeInvalidBody, owner, http.MethodPut, "/api/log-level", "", `{"level":"loud"}`)
	display := `{"columns":[],"include_alt_upgrades":false,"shortcuts_off":false}`
	add("display.save", "", owner, http.MethodPut, "/api/me/display", f.tag(0), display)
	add("display.save", wire.CodeIfMatchRequired, owner, http.MethodPut, "/api/me/display", "", display)
	add("store.verify", "", owner, http.MethodPost, "/api/store/verify", "", "")
	add("store.verify", wire.CodeAuthScopeRequired, operateKey, http.MethodPost, "/api/store/verify", "", "")
	add("store.verify", "", adminKey, http.MethodPost, "/api/store/verify", "", "")
	get("store.backup", "", owner, "/api/store/backup")
	get("store.backup", wire.CodePersonRequired, adminKey, "/api/store/backup")

	override := "/api/overrides/" + al
	record := `{"record":{"anilist_id":` + al + `,"tvdb_id":424536,"season_tvdb":1}}`
	add("overrides.preview", "", owner, http.MethodPost, override+"/preview", "", record)
	add("overrides.preview", wire.CodeOverridesInvalid, owner, http.MethodPost, override+"/preview", "", `{"record":{"anilist_id":1}}`)
	add("overrides.save", "", owner, http.MethodPut, override, f.tag(1), record)
	add("overrides.save", wire.CodeStaleVersion, owner, http.MethodPut, override, f.tag(1), record)
	add("overrides.delete", wire.CodeNotFound, owner, http.MethodDelete, "/api/overrides/9", f.tag(1), "")
	add("overrides.delete", "", owner, http.MethodDelete, override, f.tag(2), "")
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
		for _, c := range productCases(t, f, dropped) {
			w := httptest.NewRecorder()
			api.ServeHTTP(w, c.req)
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
		for _, ep := range wirespec.Product().Endpoints {
			if ep.Kind != httpwire.Stream && (!allowed[ep.Name] || !refused[ep.Name]) {
				t.Errorf("row %q: allowed case %t, refusal %t; want both", ep.Name, allowed[ep.Name], refused[ep.Name])
			}
		}
	})
	t.Run("contract", func(t *testing.T) {
		f, api, dropped := contractAPI(t)
		var cases []httpwiretest.Case
		for _, c := range productCases(t, f, dropped) {
			cases = append(cases, httpwiretest.Case{Row: c.row, Request: c.req})
		}
		httpwiretest.Contract(t, api, cases)
	})
}
