package arrwalk

import (
	"cmp"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/go/callgate"
)

func refusedErr() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
}

func dnsErr() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "sonarr", IsNotFound: true}}
}

func resetErr() error {
	return &net.OpError{Op: "read", Net: "tcp", Err: &os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET}}
}

func tlsErr() error {
	return fmt.Errorf("tls: %w", x509.UnknownAuthorityError{})
}

type netTimeout struct{}

func (netTimeout) Error() string   { return "i/o timeout" }
func (netTimeout) Timeout() bool   { return true }
func (netTimeout) Temporary() bool { return true }

func TestClassify(t *testing.T) {
	statusIn := &arrapi.StatusError{Code: 500, Message: "inner"}
	cases := []struct {
		err  error
		want ArrFailure
		name string
	}{
		{name: "server changed", err: &arrapi.ServerChangedError{From: "4.0.1", To: "4.0.2"}, want: ArrFailure{Code: FailureChanged}},
		{name: "server changed carrying a status", err: &arrapi.ServerChangedError{Status: statusIn, From: "4.0.1", To: "4.0.2"}, want: ArrFailure{Code: FailureChanged}},
		{name: "server changed unconfirmed", err: &arrapi.ServerChangedError{From: "4.0.1"}, want: ArrFailure{Code: FailureChanged}},
		{
			name: "unsupported v5 unreachable",
			err:  &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonV5Unreachable, App: "Sonarr", Version: "5.0.1", Current: "v5"},
			want: ArrFailure{Code: FailureUnsupported, Reason: "v5_unreachable", App: "Sonarr", Version: "5.0.1", Current: "v5"},
		},
		{name: "unsupported version", err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonUnsupportedVersion, Version: "3.0.10"}, want: ArrFailure{Code: FailureUnsupported, Reason: "unsupported_version", Version: "3.0.10"}},
		{name: "unsupported generation", err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonUnknownGeneration, Current: "v6"}, want: ArrFailure{Code: FailureUnsupported, Reason: "unknown_generation", Current: "v6"}},
		{name: "unsupported wrong app", err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp, App: "Radarr"}, want: ArrFailure{Code: FailureUnsupported, Reason: "wrong_app", App: "Radarr"}},
		{name: "unsupported not api", err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonNotAPI}, want: ArrFailure{Code: FailureUnsupported, Reason: "not_api"}},
		{name: "unsupported no version header", err: &arrapi.UnsupportedAPIError{Reason: arrapi.ReasonNoVersionHeader}, want: ArrFailure{Code: FailureUnsupported, Reason: "no_version_header"}},
		{name: "unsupported reason arrapi adds later", err: &arrapi.UnsupportedAPIError{Reason: 99}, want: ArrFailure{Code: FailureUnsupported, Reason: "unknown"}},
		{name: "unsupported zero reason", err: &arrapi.UnsupportedAPIError{}, want: ArrFailure{Code: FailureUnsupported, Reason: "unknown"}},
		{name: "401", err: &arrapi.StatusError{Code: 401, Message: "Unauthorized"}, want: ArrFailure{Code: FailureUnauthorized, Status: 401}},
		{name: "403", err: &arrapi.StatusError{Code: 403, Message: "blocked by proxy"}, want: ArrFailure{Code: FailureUnauthorized, Status: 403, Detail: "blocked by proxy"}},
		{name: "503 transient", err: &arrapi.StatusError{Code: 503, Message: "down"}, want: ArrFailure{Code: FailureStatus, Status: 503, Transient: true, Detail: "down"}},
		{name: "500 transient", err: &arrapi.StatusError{Code: 500}, want: ArrFailure{Code: FailureStatus, Status: 500, Transient: true}},
		{name: "501 not transient by the shared status rule", err: &arrapi.StatusError{Code: 501}, want: ArrFailure{Code: FailureStatus, Status: 501}},
		{name: "429 not transient: arrapi leaves it to a rate-limit retry", err: &arrapi.StatusError{Code: 429}, want: ArrFailure{Code: FailureStatus, Status: 429}},
		{name: "408 transient by the shared status rule", err: &arrapi.StatusError{Code: 408}, want: ArrFailure{Code: FailureStatus, Status: 408, Transient: true}},
		{name: "400 with detail", err: &arrapi.StatusError{Code: 400, Message: "bad id"}, want: ArrFailure{Code: FailureStatus, Status: 400, Detail: "bad id"}},
		{name: "404 status", err: &arrapi.StatusError{Code: 404}, want: ArrFailure{Code: FailureStatus, Status: 404}},
		{name: "wrapped status", err: fmt.Errorf("walking sonarr: %w", &arrapi.StatusError{Code: 502}), want: ArrFailure{Code: FailureStatus, Status: 502, Transient: true}},
		{name: "decode error", err: &arrapi.DecodeError{Path: "series"}, want: ArrFailure{Code: FailureBadAnswer}},
		{name: "response too large", err: &arrapi.ResponseTooLargeError{Path: "series", Limit: 1}, want: ArrFailure{Code: FailureBadAnswer, Sentence: "The answer is larger than allowed."}},
		{name: "too large outside arrapi", err: &http.MaxBytesError{Limit: 1}, want: ArrFailure{Code: FailureBadAnswer, Sentence: "The answer is larger than allowed."}},
		{name: "net timeout", err: &net.OpError{Op: "read", Err: netTimeout{}}, want: ArrFailure{Code: FailureTimeout}},
		{name: "deadline passed", err: fmt.Errorf("read: %w", context.DeadlineExceeded), want: ArrFailure{Code: FailureTimeout}},
		{name: "dns", err: dnsErr(), want: ArrFailure{Code: FailureUnreachable, Cause: "dns", Sentence: "The server's name leads to no address."}},
		{name: "refused", err: refusedErr(), want: ArrFailure{Code: FailureUnreachable, Cause: "refused"}},
		{name: "reset", err: resetErr(), want: ArrFailure{Code: FailureUnreachable, Cause: "reset"}},
		{name: "unexpected eof", err: io.ErrUnexpectedEOF, want: ArrFailure{Code: FailureUnreachable, Cause: "reset"}},
		{name: "tls", err: tlsErr(), want: ArrFailure{Code: FailureUnreachable, Cause: "tls", Sentence: "The server's certificate comes from an authority that this app does not trust."}},
		{name: "a sign-in page in front", err: &arrapi.RedirectRefusedError{Path: "/api", Origin: "https://auth.example", Reason: arrapi.RedirectOtherOrigin}, want: ArrFailure{Code: FailureUnreachable, Cause: "redirect", Detail: "https://auth.example"}},
		{name: "other", err: errors.New("boom"), want: ArrFailure{Code: FailureUnreachable, Cause: "unknown"}},
		{name: "episode budget", err: &EpisodeBudgetError{Failed: 5, Kept: 40}, want: ArrFailure{Code: FailureEpisodesFailed, Failed: 5, Kept: 40}},
		{name: "every kept series below the budget", err: &EpisodeBudgetError{Failed: 3, Kept: 3}, want: ArrFailure{Code: FailureEpisodesFailed, Failed: 3, Kept: 3}},
		{name: "wrapped episode budget", err: fmt.Errorf("walking sonarr: %w", &EpisodeBudgetError{Failed: 5, Kept: 9}), want: ArrFailure{Code: FailureEpisodesFailed, Failed: 5, Kept: 9}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Classify(tc.err)
			if !ok {
				t.Fatalf("Classify(%v) ok = false, want true", tc.err)
			}
			if got != tc.want {
				t.Errorf("Classify(%v) = %+v, want %+v", tc.err, got, tc.want)
			}
		})
	}
}

func TestClassifyCancelIsNoFailure(t *testing.T) {
	cases := []struct {
		err  error
		name string
	}{
		{name: "nil", err: nil},
		{name: "canceled", err: context.Canceled},
		{name: "wrapped canceled", err: fmt.Errorf("series: %w", context.Canceled)},
		{name: "canceled beside a refused dial", err: errors.Join(context.Canceled, refusedErr())},
		{name: "canceled beside an episode budget", err: errors.Join(context.Canceled, &EpisodeBudgetError{Failed: 5, Kept: 9})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := Classify(tc.err); ok {
				t.Errorf("Classify(%v) = %+v, true; want false", tc.err, got)
			}
			if got, ok := ClassifyCommand(callgate.Result{Err: tc.err, Outcome: callgate.OutcomeUnknown}); ok {
				t.Errorf("ClassifyCommand(%v) = %+v, true; want false", tc.err, got)
			}
		})
	}
}

func TestClassifyNeverAnswersOutcomeUnknown(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("%w: %w", arrapi.ErrCommandOutcomeUnknown, &arrapi.ServerChangedError{From: "4.0.1", To: "4.0.2"}),
		resetErr(), context.DeadlineExceeded, errors.New("boom"),
	} {
		if got, _ := Classify(err); got.Code == FailureOutcomeUnknown {
			t.Errorf("Classify(%v) = outcome_unknown; only ClassifyCommand answers it", err)
		}
	}
}

// keyedStatuses are the only statuses the app may name beside an arrapi
// call: the key's rejection and access refusal.
var keyedStatuses = map[int]bool{http.StatusUnauthorized: true, http.StatusForbidden: true}

// gateStatuses are the rows of the arr gate's switch, which GateAnswer alone
// may name beside keyedStatuses.
var gateStatuses = map[int]bool{http.StatusTooManyRequests: true, http.StatusBadGateway: true, http.StatusServiceUnavailable: true, http.StatusGatewayTimeout: true}

// TestNoArrStatusList fails when a non-test file that imports arrapi names
// an HTTP status other than 401 and 403, as a literal or an http constant,
// outside GateAnswer's switch rows: whether an arr status is temporary is
// arrapi's IsTransient alone.
func TestNoArrStatusList(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not at %s: %v", root, err)
	}
	checked := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if perr != nil {
			return perr
		}
		if !importsArrapi(f) {
			return nil
		}
		checked++
		for _, finding := range statusNames(f, fset) {
			t.Errorf("%s: names HTTP status %s beside arrapi; read (*arrapi.StatusError).IsTransient instead", finding.pos, finding.what)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no non-test file imports arrapi; the walk found nothing to check")
	}
}

func importsArrapi(f *ast.File) bool {
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if path == "github.com/cplieger/arrapi/v4" || strings.HasPrefix(path, "github.com/cplieger/arrapi/v4/") {
			return true
		}
	}
	return false
}

type statusFinding struct {
	pos  token.Position
	what string
}

func statusNames(f *ast.File, fset *token.FileSet) []statusFinding {
	httpName := ""
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "net/http" {
			httpName = "http"
			if imp.Name != nil {
				httpName = imp.Name.Name
			}
		}
	}
	codes := map[string]int{}
	for code := 400; code <= 599; code++ {
		codes[strings.ReplaceAll(http.StatusText(code), " ", "")] = code
	}
	var out []statusFinding
	for _, decl := range f.Decls {
		allowed := func(code int) bool { return keyedStatuses[code] }
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "GateAnswer" {
			allowed = func(code int) bool { return keyedStatuses[code] || gateStatuses[code] }
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind != token.INT {
					return true
				}
				v, err := strconv.Atoi(x.Value)
				if err == nil && v >= 400 && v <= 599 && !allowed(v) {
					out = append(out, statusFinding{pos: fset.Position(x.Pos()), what: x.Value})
				}
			case *ast.SelectorExpr:
				pkg, ok := x.X.(*ast.Ident)
				if !ok || httpName == "" || pkg.Name != httpName || !strings.HasPrefix(x.Sel.Name, "Status") || x.Sel.Name == "StatusText" {
					return true
				}
				if code, named := codes[strings.TrimPrefix(x.Sel.Name, "Status")]; named && allowed(code) {
					return true
				}
				out = append(out, statusFinding{pos: fset.Position(x.Pos()), what: "http." + x.Sel.Name})
			}
			return true
		})
	}
	return out
}

// cmdVersion is the X-Application-Version the cmdSonarr fake's detection
// probes answer with.
const cmdVersion = "4.0.20.3014"

// cmdSonarr is an in-memory Sonarr 4 behind arrapi's own client: its probes
// answer as cmdVersion and app (Sonarr when empty), or hang when hangDetect
// is set; answer handles each command POST after reading its body, and fail,
// when set, fails every request before any byte is answered.
type cmdSonarr struct {
	fail       error
	answer     answerFunc
	app        string
	posts      atomic.Int32
	requests   atomic.Int32
	hangDetect bool
}

func (f *cmdSonarr) RoundTrip(r *http.Request) (*http.Response, error) {
	f.requests.Add(1)
	if f.fail != nil {
		return nil, f.fail
	}
	if f.hangDetect && r.Method == http.MethodGet {
		return hangs(r)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api":
		return cmdAnswer(r, http.StatusOK, cmdVersion, `{"current":"v3","deprecated":[]}`), nil
	case "GET /api/v3/system/status":
		app := cmp.Or(f.app, "Sonarr")
		return cmdAnswer(r, http.StatusOK, cmdVersion, `{"appName":"`+app+`","version":"`+cmdVersion+`"}`), nil
	case "POST /api/v3/command":
		f.posts.Add(1)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return nil, err
		}
		return f.answer(r)
	}
	return cmdAnswer(r, http.StatusNotFound, cmdVersion, ""), nil
}

func cmdAnswer(r *http.Request, code int, version, body string) *http.Response {
	h := http.Header{"Content-Type": {"application/json"}}
	if version != "" {
		h.Set("X-Application-Version", version)
	}
	return &http.Response{
		StatusCode: code, Status: strconv.Itoa(code) + " " + http.StatusText(code), Header: h,
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
	}
}

// answerFunc answers a command's POST in place of the arr.
type answerFunc func(*http.Request) (*http.Response, error)

func answers(code int, version string) answerFunc {
	return func(r *http.Request) (*http.Response, error) { return cmdAnswer(r, code, version, ""), nil }
}

func hangs(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func resets(*http.Request) (*http.Response, error) { return nil, resetErr() }

// TestLogAttrs pins the attributes of an arr-fault line, each built from the
// class the call's own classifier returned.
func TestLogAttrs(t *testing.T) {
	const sentinel = "pk-9f2c41"
	feedURL := "https://tracker.example/rss/" + sentinel + "/feed"
	statusErr := &arrapi.StatusError{Code: 500, Path: "episodefile", Message: "indexer " + sentinel + " failed", Body: "see " + feedURL}
	userinfoErr := &url.Error{Op: "Get", URL: "http://user:" + sentinel + "@sonarr:8989/api/v3/series", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
	cases := []struct {
		name string
		got  []any
		want []any
	}{
		{name: "a read's 500", got: LogAttrs(Classify(statusErr)), want: []any{"class", "arr_status", "status", 500}},
		{name: "a refused dial with userinfo", got: LogAttrs(Classify(userinfoErr)), want: []any{"class", "arr_unreachable", "cause", "refused"}},
		{name: "an unsupported API", got: LogAttrs(Classify(&arrapi.UnsupportedAPIError{Reason: arrapi.ReasonWrongApp, App: "Radarr", Version: sentinel})), want: []any{"class", "arr_unsupported", "reason", "wrong_app"}},
		{name: "an episode budget", got: LogAttrs(Classify(&EpisodeBudgetError{Failed: 5, Kept: 40})), want: []any{"class", "arr_episodes_failed", "failed", 5, "kept", 40}},
		{name: "a command's timeout after its request", got: LogAttrs(ClassifyCommand(rescanResult(t, newArrGate(t), &cmdSonarr{answer: hangs}, 50*time.Millisecond))), want: []any{"class", "arr_timeout", "cause", "timeout", "may_have_run", true}},
		{name: "a command's reset after its request", got: LogAttrs(ClassifyCommand(rescanResult(t, newArrGate(t), &cmdSonarr{answer: resets}, 0))), want: []any{"class", "arr_unreachable", "cause", "reset", "may_have_run", true}},
		{name: "a command's header-less 503", got: LogAttrs(ClassifyCommand(rescanResult(t, newArrGate(t), &cmdSonarr{answer: answers(503, "")}, 0))), want: []any{"class", "arr_status", "status", 503, "may_have_run", true}},
		{name: "a cancelled call", got: LogAttrs(Classify(fmt.Errorf("series: %w", context.Canceled))), want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !slices.Equal(tc.got, tc.want) {
				t.Errorf("LogAttrs = %#v, want %#v", tc.got, tc.want)
			}
			for _, v := range tc.got {
				if s := fmt.Sprint(v); strings.Contains(s, sentinel) || strings.Contains(s, "https://") {
					t.Errorf("attribute value %q carries arr text", s)
				}
			}
		})
	}
}

// TestLogAttrsOfARedirect: a person whose arr stands behind a sign-in page needs
// the address it leads to, the one text of a server these attributes carry.
func TestLogAttrsOfARedirect(t *testing.T) {
	got := LogAttrs(Classify(&arrapi.RedirectRefusedError{Origin: "https://auth.example", Reason: arrapi.RedirectOtherOrigin}))
	if want := []any{"class", "arr_unreachable", "cause", "redirect", "leads_to", "https://auth.example"}; !slices.Equal(got, want) {
		t.Errorf("LogAttrs = %v, want %v", got, want)
	}
}

// TestSays: every failure of the call itself has httpclient's sentence, also one stored
// without a sentence of its own, and a failure that is not of the call has none.
func TestSays(t *testing.T) {
	for name, tc := range map[string]struct {
		f    ArrFailure
		want string
	}{
		"its own sentence": {ArrFailure{Code: FailureUnreachable, Cause: "tls", Sentence: "expired"}, "expired"},
		"a cause":          {ArrFailure{Code: FailureUnreachable, Cause: "refused"}, "Nothing answers at the server's address and port."},
		"no known cause":   {ArrFailure{Code: FailureUnreachable, Cause: "unknown"}, "The request failed, and the cause is not known."},
		"a redirect":       {ArrFailure{Code: FailureUnreachable, Cause: causeRedirect}, "The server points to another address, and this app follows none."},
		"a timeout":        {ArrFailure{Code: FailureTimeout}, "No answer came in time."},
		"a refused key":    {ArrFailure{Code: FailureUnauthorized, Status: 401}, "The server does not accept the key or the sign-in."},
		"a status":         {ArrFailure{Code: FailureStatus, Status: 503}, "The server is not available at the moment."},
		"an old version":   {ArrFailure{Code: FailureUnsupported, Reason: "unsupported_version"}, ""},
		"a call not sent":  {ArrFailure{Code: FailureNotSent, Reason: "upstream_held"}, ""},
		"an unread answer": {ArrFailure{Code: FailureBadAnswer}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tc.f.Says(); got != tc.want {
				t.Errorf("Says() = %q, want %q", got, tc.want)
			}
		})
	}
}
