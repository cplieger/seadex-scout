package wirespec_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// adminAreas are the name areas an admin row may be in: the configuration
// routes, and the store's, whose verify reads the whole store (security
// standard 8.5).
var adminAreas = []string{"settings", "display", "overrides", "feed_keys", "store"}

// keyedRows are the rows that take an Idempotency-Key: attention.seen.undo
// alone, once it is built.
var keyedRows = []string{"attention.seen.undo"}

// tableRules lists every row of t that breaks one of seadex-scout's own
// table rules, the ones httpwire's Derive does not hold.
func tableRules(t *httpwire.Table) []string {
	var out []string
	for _, ep := range t.Endpoints {
		fail := func(format string, a ...any) { out = append(out, ep.Name+": "+fmt.Sprintf(format, a...)) }
		class := className(ep.Access)
		area, _, _ := strings.Cut(ep.Name, ".")
		switch {
		case class == "unclassed":
			fail("no access class")
		case class == wirespec.ScopeAdmin && !slices.Contains(adminAreas, area):
			fail("admin outside the configuration and store routes")
		}
		if ep.IfMatch && ep.Method != http.MethodPut && ep.Method != http.MethodDelete {
			fail("If-Match on %s; only a PUT or DELETE of a versioned row takes one", ep.Method)
		}
		if ep.Keyed && !slices.Contains(keyedRows, ep.Name) {
			fail("keyed; a start refuses a second start with 409 job_running instead")
		}
	}
	return out
}

func TestTableRules(t *testing.T) {
	if broken := tableRules(derived(t)); len(broken) > 0 {
		t.Fatalf("the product table breaks a rule:\n%s", strings.Join(broken, "\n"))
	}
	get := func(name string, a httpwire.Access) httpwire.Endpoint {
		return httpwire.Endpoint{Name: name, Method: http.MethodGet, Path: "/x", Access: a}
	}
	scoped := func(scope string) httpwire.Access {
		return httpwire.Access{Class: httpwire.Scoped, Scope: scope, Schemes: []string{wirespec.SchemeSession, wirespec.SchemeAPIKey}}
	}
	cases := map[string]struct {
		want string
		row  httpwire.Endpoint
	}{
		"a session row that is not person-only": {
			row:  get("library.get", httpwire.Access{Class: httpwire.Session, Schemes: []string{wirespec.SchemeSession}}),
			want: "library.get: no access class",
		},
		"admin outside the configuration and store routes": {
			row:  httpwire.Endpoint{Name: "passes.start", Method: http.MethodPost, Path: "/passes", Access: scoped(wirespec.ScopeAdmin)},
			want: "passes.start: admin outside the configuration and store routes",
		},
		"if-match on a work start": {
			row:  httpwire.Endpoint{Name: "passes.start", Method: http.MethodPost, Path: "/passes", Access: scoped(wirespec.ScopeOperate), IfMatch: true},
			want: "passes.start: If-Match on POST; only a PUT or DELETE of a versioned row takes one",
		},
		"a keyed start": {
			row:  httpwire.Endpoint{Name: "passes.start", Method: http.MethodPost, Path: "/passes", Access: scoped(wirespec.ScopeOperate), Keyed: true},
			want: "passes.start: keyed",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			broken := tableRules(&httpwire.Table{Endpoints: []httpwire.Endpoint{tc.row}})
			if !slices.ContainsFunc(broken, func(b string) bool { return strings.HasPrefix(b, tc.want) }) {
				t.Errorf("tableRules = %q; want %q", broken, tc.want)
			}
		})
	}
}

// TestProbesOffProductTable holds the ops listener's probes off the
// product document: httpserver's ListenOps serves them on their own port.
func TestProbesOffProductTable(t *testing.T) {
	for _, ep := range wirespec.Product().Endpoints {
		if ep.Path == "/healthz" || ep.Path == "/readyz" || ep.Path == "/metrics" {
			t.Errorf("%s is on the product table at %s", ep.Name, ep.Path)
		}
	}
}

type keyRow struct {
	method, path, access string
	// person is the row's Person mark: "field", or "" for none or a
	// person row's own.
	person string
}

func TestKeyTable(t *testing.T) {
	rows := readKeyTable(t)
	t.Run("holds the key table's app rows", func(t *testing.T) {
		counts := map[string]int{}
		for _, r := range rows {
			counts[r.access]++
		}
		want := map[string]int{"public": 2, "read": 19, "operate": 18, "admin": 13, "person": 1}
		if !maps.Equal(counts, want) {
			t.Errorf("rows per access %v; want %v", counts, want)
		}
	})
	t.Run("every declared row equals its key table line", func(t *testing.T) {
		if diff := keyTableDiff(rows, derived(t).Endpoints); len(diff) > 0 {
			t.Errorf("rows differ from the key table:\n%s", strings.Join(diff, "\n"))
		}
	})
	t.Run("the pass routes are declared", func(t *testing.T) {
		for _, want := range []struct {
			name   string
			status int
		}{{"passes.start", http.StatusAccepted}, {"passes.cancel", http.StatusAccepted}, {"entries.recheck", http.StatusAccepted}, {"entries.verify", 0}} {
			if got := row(t, want.name).Status; got != want.status {
				t.Errorf("%s success status %d, want %d", want.name, got, want.status)
			}
		}
	})
	t.Run("the settings and store routes are declared", func(t *testing.T) {
		owned := []string{"settings.save", "display.save", "store.verify"}
		for _, name := range []string{"settings.save", "settings.log_level", "display.save", "store.verify", "store.backup"} {
			if got := len(row(t, name).Owners) > 0; got != slices.Contains(owned, name) {
				t.Errorf("%s reaches owners %t, want %t", name, got, !got)
			}
		}
	})
	t.Run("no seed route and no feed self-check are declared", func(t *testing.T) {
		for _, ep := range derived(t).Endpoints {
			if ep.Name == "seed.get" || ep.Name == "feed.selfCheck" {
				t.Errorf("%s is declared", ep.Name)
			}
		}
	})
	t.Run("the feed key routes are declared", func(t *testing.T) {
		for _, want := range []struct {
			name   string
			status int
		}{{"feed_keys.create", http.StatusCreated}, {"feed_keys.rename", 0}, {"feed_keys.revoke", 0}} {
			if got := row(t, want.name).Status; got != want.status {
				t.Errorf("%s success status %d, want %d", want.name, got, want.status)
			}
		}
	})
	t.Run("a row whose class differs from its line fails", func(t *testing.T) {
		eps := derived(t).Endpoints
		i := slices.IndexFunc(eps, func(ep httpwire.Endpoint) bool { return ep.Name == "meta.openapi" })
		eps[i].Access = httpwire.Access{Class: httpwire.Scoped, Scope: wirespec.ScopeRead}
		if diff := keyTableDiff(rows, eps); !slices.Contains(diff, "meta.openapi: access read, line public") {
			t.Errorf("diff = %v; want meta.openapi's access named", diff)
		}
	})
	t.Run("a row whose person mark differs from its line fails", func(t *testing.T) {
		eps := derived(t).Endpoints
		i := slices.IndexFunc(eps, func(ep httpwire.Endpoint) bool { return ep.Name == "settings.save" })
		eps[i].PersonActions = nil
		if diff := keyTableDiff(rows, eps); !slices.Contains(diff, `settings.save: person mark "", line "field"`) {
			t.Errorf("diff = %v; want settings.save's person mark named", diff)
		}
	})
	t.Run("a row with no line fails", func(t *testing.T) {
		eps := []httpwire.Endpoint{{Name: "meta.version", Method: http.MethodGet, Path: "/version", Access: httpwire.Access{Class: httpwire.Public}}}
		if diff := keyTableDiff(rows, eps); !slices.Contains(diff, "meta.version: no line in the key table") {
			t.Errorf("diff = %v; want meta.version named", diff)
		}
	})
	t.Run("each operation's security equals its line", func(t *testing.T) {
		diff, err := securityDiff(rows, wirespec.ProductDocument())
		if err != nil {
			t.Fatal(err)
		}
		if len(diff) > 0 {
			t.Errorf("the embedded document's security differs from the key table:\n%s", strings.Join(diff, "\n"))
		}
	})
	t.Run("a key alternative with no scope fails", func(t *testing.T) {
		doc := `{"paths":{"/api/library":{"get":{"security":[{"session":["read"]},{"api_key":[]}]}}}}`
		diff, err := securityDiff(rows, []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		want := `GET /api/library: security [{"session":["read"]},{"api_key":[]}], line read wants [{"session":["read"]},{"api_key":["read"]}]`
		if !slices.Contains(diff, want) {
			t.Errorf("diff = %v; want %s", diff, want)
		}
	})
}

// lineSecurity is the security the key table gives a line's class: a public
// route needs nothing, a person route the owner's session, and any other
// route the session or an API key, each holding the route's scope.
func lineSecurity(class string) []map[string][]string {
	switch class {
	case "public":
		return []map[string][]string{}
	case "person":
		return []map[string][]string{{wirespec.SchemeSession: {}}}
	}
	return []map[string][]string{{wirespec.SchemeSession: {class}}, {wirespec.SchemeAPIKey: {class}}}
}

// securityDiff lists every operation of the OpenAPI document doc whose
// security differs from its key table line, or that has no line.
func securityDiff(rows map[string]keyRow, doc []byte) ([]string, error) {
	var d struct {
		Paths map[string]map[string]struct {
			Security []map[string][]string `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	byRoute := map[string]keyRow{}
	for _, r := range rows {
		byRoute[r.method+" "+r.path] = r
	}
	var diff []string
	for _, path := range slices.Sorted(maps.Keys(d.Paths)) {
		for _, method := range slices.Sorted(maps.Keys(d.Paths[path])) {
			route := strings.ToUpper(method) + " " + path
			r, ok := byRoute[route]
			if !ok {
				diff = append(diff, route+": no line in the key table")
				continue
			}
			got, want := d.Paths[path][method].Security, lineSecurity(r.access)
			if !slices.EqualFunc(got, want, func(a, b map[string][]string) bool {
				return maps.EqualFunc(a, b, slices.Equal)
			}) {
				g, err := json.Marshal(got)
				if err != nil {
					return nil, err
				}
				w, err := json.Marshal(want)
				if err != nil {
					return nil, err
				}
				diff = append(diff, fmt.Sprintf("%s: security %s, line %s wants %s", route, g, r.access, w))
			}
		}
	}
	return diff, nil
}

func keyTableDiff(rows map[string]keyRow, eps []httpwire.Endpoint) []string {
	var diff []string
	for _, ep := range eps {
		r, ok := rows[ep.Name]
		if !ok {
			diff = append(diff, ep.Name+": no line in the key table")
			continue
		}
		if path := wirespec.Prefix + ep.Path; ep.Method != r.method || path != r.path {
			diff = append(diff, fmt.Sprintf("%s: %s %s, line %s %s", ep.Name, ep.Method, path, r.method, r.path))
		}
		if a := className(ep.Access); a != r.access {
			diff = append(diff, fmt.Sprintf("%s: access %s, line %s", ep.Name, a, r.access))
		}
		mark := ""
		if len(ep.PersonActions) > 0 && !ep.Access.PersonOnly {
			mark = "field"
		}
		if mark != r.person {
			diff = append(diff, fmt.Sprintf("%s: person mark %q, line %q", ep.Name, mark, r.person))
		}
	}
	return diff
}

func readKeyTable(t *testing.T) map[string]keyRow {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "keytable.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows := map[string]keyRow{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fs := strings.Fields(line)
		if len(fs) != 4 && (len(fs) != 5 || fs[4] != "field") {
			t.Fatalf("malformed key table line %q", line)
		}
		if _, dup := rows[fs[0]]; dup {
			t.Fatalf("key table names %s twice", fs[0])
		}
		row := keyRow{method: fs[1], path: fs[2], access: fs[3]}
		if len(fs) == 5 {
			row.person = fs[4]
		}
		rows[fs[0]] = row
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestNoOperationTakesAnIdempotencyKey(t *testing.T) {
	var d struct {
		Paths map[string]map[string]struct {
			Idempotency *json.RawMessage `json:"x-idempotency"`
			Parameters  []struct {
				Name string `json:"name"`
				In   string `json:"in"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(wirespec.ProductDocument(), &d); err != nil {
		t.Fatal(err)
	}
	for path, ops := range d.Paths {
		for method, op := range ops {
			if op.Idempotency != nil {
				t.Errorf("%s %s declares x-idempotency", method, path)
			}
			for _, p := range op.Parameters {
				if p.In == "header" && strings.EqualFold(p.Name, "Idempotency-Key") {
					t.Errorf("%s %s declares the Idempotency-Key header", method, path)
				}
			}
		}
	}
}

func TestCatalogCoversAccess(t *testing.T) {
	t.Run("every access code has an entry", func(t *testing.T) {
		for _, c := range access.Codes() {
			if _, ok := wirespec.Catalog.Lookup(errcode.Code(c)); !ok {
				t.Errorf("%s: no catalog entry", c)
			}
		}
	})
	t.Run("every guard code but the stream cap is access's, and each is flagged PreLookup", func(t *testing.T) {
		classes := []httpwire.Access{
			{Class: httpwire.Scoped, Scope: wirespec.ScopeRead, Passive: true},
			{Class: httpwire.Session, PersonOnly: true, RecentAuth: true},
		}
		for _, a := range classes {
			for _, c := range wirespec.GuardCodes(a) {
				if c != wire.CodeHeldLimit && !slices.Contains(access.Codes(), access.Code(c)) {
					t.Errorf("%s: not among access.Codes()", c)
				}
				if !wirespec.Catalog.PreLookup(c) {
					t.Errorf("%s: the catalog does not flag it PreLookup", c)
				}
			}
		}
	})
}

// A refused start names no job: the client reads the work from
// GET /api/health instead.
func TestJobRunningIsBare(t *testing.T) {
	spec, ok := wirespec.Catalog.Lookup(wire.CodeJobRunning)
	if !ok || spec.Status != http.StatusConflict || !spec.NoEffect {
		t.Errorf("job_running's spec = %+v (found %v), want 409 with no effect", spec, ok)
	}
	if detail, ok := wirespec.Catalog.Detail(wire.CodeJobRunning); ok {
		t.Errorf("job_running carries a %v detail, want none", detail)
	}
}

// While the store cannot open, the product port answers a fixed plain text,
// never an envelope, so no union lists an open reason.
func TestNoUnionListsTheOpenReasons(t *testing.T) {
	auth, err := wirespec.MountedAuth(accesshttp.Descriptors(wirespec.AuthDescriptorConfig()))
	if err != nil {
		t.Fatal(err)
	}
	unions := map[string][]errcode.Code{}
	for _, ep := range derived(t).Endpoints {
		unions[ep.Name] = ep.Errors
	}
	for _, d := range auth {
		for _, c := range d.Codes {
			unions[d.Name] = append(unions[d.Name], errcode.Code(c))
		}
	}
	for name, union := range unions {
		for _, code := range []errcode.Code{"store_unreadable", "store_format", "store_update_failed"} {
			if slices.Contains(union, code) {
				t.Errorf("%s's union lists %s", name, code)
			}
		}
	}
}

// A pass whose publish failed has finished, so a cancel finds no held
// publish to drop.
func TestPassCancelNamesNoHeldPublish(t *testing.T) {
	desc := strings.ToLower(row(t, "passes.cancel").Description)
	for _, word := range []string{"held", "retry", "retries", "publish_retry"} {
		if strings.Contains(desc, word) {
			t.Errorf("passes.cancel's description names %q: %s", word, desc)
		}
	}
}

// The entry open check writes nothing, so no case of its answer says
// whether, or at which change, a write was stored.
func TestOpenCheckAnswerNamesNoWrite(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(wirespec.ProductDocument(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CopyChecked.same", "CopyChecked.updated", "CopyChecked.gone", "CopyChecked.error"} {
		s, ok := doc.Components.Schemas[name]
		if !ok {
			t.Errorf("the document has no %s schema", name)
			continue
		}
		for _, field := range []string{"stored", "seq", "reason", "copy"} {
			if _, ok := s.Properties[field]; ok {
				t.Errorf("%s carries %q", name, field)
			}
		}
	}
	if _, ok := doc.Components.Schemas["NotStoredReason"]; ok {
		t.Error("the document still defines NotStoredReason")
	}
}

var namedCall = regexp.MustCompile(`\b(GET|PUT|POST|PATCH|DELETE) (/api/[a-z0-9_/{}.-]*[a-z0-9_}])`)

// TestEachCallATextNamesExists: a description or a remediation that sends its
// reader to another call names one the document has.
func TestEachCallATextNamesExists(t *testing.T) {
	doc := wirespec.ProductDocument()
	var paths struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(doc, &paths); err != nil {
		t.Fatal(err)
	}
	named := namedCall.FindAllSubmatch(doc, -1)
	if len(named) < 5 {
		t.Fatalf("the document's texts name %d calls, want the several they do", len(named))
	}
	for _, m := range named {
		method, path := strings.ToLower(string(m[1])), string(m[2])
		found := false
		for template, ops := range paths.Paths {
			_, has := ops[method]
			found = found || has && fits(template, path)
		}
		if !found {
			t.Errorf("a text names %s, which the document does not have", m[0])
		}
	}
}

// fits reports whether path is template, or template with its parameters set.
func fits(template, path string) bool {
	return slices.EqualFunc(strings.Split(template, "/"), strings.Split(path, "/"), func(t, p string) bool {
		return t == p || strings.HasPrefix(t, "{") && p != ""
	})
}
