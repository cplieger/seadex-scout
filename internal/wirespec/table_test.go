package wirespec_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/access"
	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/signin"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// tableRules lists every own row that breaks one of seadex-scout's table
// rules, the ones httpwire's Derive does not hold.
func tableRules(rows []httpwire.Endpoint) []string {
	var out []string
	for _, ep := range rows {
		if who, right := className(ep.Access); who != "public" && right == "-" {
			out = append(out, ep.Name+": asks for no right")
		}
		if ep.Keyed {
			out = append(out, ep.Name+": keyed; a start refuses a second start with 409 job_running instead")
		}
	}
	return out
}

func TestTableRules(t *testing.T) {
	if broken := tableRules(own(t)); len(broken) > 0 {
		t.Fatalf("the product table breaks a rule:\n%s", strings.Join(broken, "\n"))
	}
	start := row(t, "passes.start")
	start.Keyed, start.Access.Scope = true, ""
	if broken := tableRules([]httpwire.Endpoint{start}); len(broken) != 2 {
		t.Errorf("tableRules of a keyed start that asks for no right = %q, want both named", broken)
	}
}

// TestProbesOffProductTable holds the ops listener's probes off the
// product document: httpserver's ListenOps serves them on their own port.
func TestProbesOffProductTable(t *testing.T) {
	for _, ep := range derived(t).Endpoints {
		if ep.Path == "/healthz" || ep.Path == "/readyz" || ep.Path == "/metrics" {
			t.Errorf("%s is on the product table at %s", ep.Name, ep.Path)
		}
	}
}

// TestSignInSections: the names that the lists, the metrics and the alerts go by are those of the
// library.
func TestSignInSections(t *testing.T) {
	var got []string
	for _, ep := range derived(t).Endpoints {
		if name, ok := strings.CutPrefix(ep.Name, "signin."); ok && strings.HasSuffix(name, ".get") {
			got = append(got, strings.TrimSuffix(name, ".get"))
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, signin.SectionNames()) {
		t.Errorf("the sign-in has the sections %q, want %q", got, signin.SectionNames())
	}
}

// keyTable is testdata/keytable.txt: each row's line by name, and the names
// that are not mounted.
func keyTable(t *testing.T) (rows map[string]string, off []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "keytable.txt"))
	if err != nil {
		t.Fatal(err)
	}
	rows = map[string]string{}
	for line := range strings.Lines(string(raw)) {
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || f[0] == "#":
		case len(f) == 2 && f[0] == "-":
			off = append(off, f[1])
		case len(f) == 5 && rows[f[0]] == "":
			rows[f[0]] = strings.Join(f[1:], " ")
		default:
			t.Fatalf("malformed or repeated key table line %q", line)
		}
	}
	return rows, off
}

// TestKeyTable holds every row to its line: where it is, who may call it and
// which right it asks for, and what of access's is not offered.
func TestKeyTable(t *testing.T) {
	want, off := keyTable(t)
	d := derived(t)
	got := map[string]string{}
	for i := range d.Endpoints {
		ep := &d.Endpoints[i]
		who, right := className(ep.Access)
		got[ep.Name] = strings.Join([]string{ep.Method, d.Path(ep), who, right}, " ")
	}
	for name, line := range got {
		if want[name] != line {
			t.Errorf("%s is %q, its line says %q", name, line, want[name])
		}
	}
	for name := range want {
		if got[name] == "" {
			t.Errorf("%s has a line and is not declared", name)
		}
	}
	var skipped []string
	for _, u := range d.Adapters {
		skipped = append(skipped, u.Skip...)
	}
	slices.Sort(skipped)
	slices.Sort(off)
	if !slices.Equal(skipped, off) {
		t.Errorf("not mounted are %v, the table says %v", skipped, off)
	}
}

// TestSuccessStatuses holds the rows that do not answer 200.
func TestSuccessStatuses(t *testing.T) {
	want := map[string]int{
		"passes.start": 202, "passes.cancel": 202, "entries.recheck": 202, "feed_keys.create": 201,
		"overrides.delete": 204, "copies.restore": 204, "log_level.set": 204,
	}
	for _, ep := range own(t) {
		if got := ep.Status; got != want[ep.Name] && (got != http.StatusOK || want[ep.Name] != 0) {
			t.Errorf("%s answers %d, want %d", ep.Name, got, want[ep.Name])
		}
	}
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
			if _, ok := wirespec.Catalog.Lookup(c); !ok {
				t.Errorf("%s: no catalog entry", c)
			}
		}
	})
	t.Run("every code a guard answers is flagged PreLookup", func(t *testing.T) {
		for c := range accesswire.Specs() {
			if !wirespec.Catalog.PreLookup(c) {
				t.Errorf("%s: the catalog does not flag it PreLookup", c)
			}
		}
	})
}

// A refused start names no job: the client reads the work from
// GET /api/status instead.
func TestJobRunningIsBare(t *testing.T) {
	spec, ok := wirespec.Catalog.Lookup(wire.CodeJobRunning)
	if !ok || spec.Status != http.StatusConflict || !spec.NoEffect {
		t.Errorf("job_running's spec = %+v (found %v), want 409 with no effect", spec, ok)
	}
	if detail, ok := wirespec.Catalog.Detail(wire.CodeJobRunning); ok {
		t.Errorf("job_running carries a %v detail, want none", detail)
	}
}

// While the store cannot open, a call says why in the envelope's reason, under
// the code store_unavailable, so no union lists an open reason.
func TestNoUnionListsTheOpenReasons(t *testing.T) {
	unions := map[string][]errcode.Code{}
	for _, ep := range derived(t).Endpoints {
		unions[ep.Name] = ep.Errors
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
