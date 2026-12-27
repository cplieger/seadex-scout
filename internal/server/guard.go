package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

// guardAuth is the account side the guard reads: access's Authenticator.
type guardAuth interface {
	Authenticate(r *http.Request) (access.Principal, error)
	Challenge(h http.Header, e access.Error, scope string)
	ClientAddr(r *http.Request) access.ClientAddr
}

var _ guardAuth = (*access.Authenticator)(nil)

// Guard admits each product row's principal: access's Authenticate, then
// the row's class over the lattice read < operate < admin. It refuses in
// access's codes and hands each refusal of a presented credential to audit
// first.
type Guard struct {
	auth    guardAuth
	audit   func(*access.AuditEvent)
	log     *slog.Logger
	now     func() time.Time
	streams streamCount
	// recentAuth is the accounts slice's window, so a person-only row and
	// an account route agree on what is recent.
	recentAuth time.Duration
}

var (
	_ httpwire.Guard       = (*Guard)(nil)
	_ httpwire.PersonGuard = (*Guard)(nil)
	_ httpwire.ShapeGuard  = (*Guard)(nil)
)

// The audit kinds, as access's own route gate names them.
const (
	kindGateFailure   = "gate.failure"
	kindGateForbidden = "gate.forbidden"
)

// errNotSessionOrKey is a granted principal that is neither one of access's
// sessions nor one of its keys, which no class of the table admits.
var errNotSessionOrKey = errors.New("server: access granted a principal that is neither a session nor an API key")

// NewGuard is the guard over t, which refuses every row that is not public
// 503 auth_unavailable while t or its Authenticator is nil: the account
// service did not start. The nil check keeps a nil pointer out of g.auth.
func NewGuard(t *AuthTree, log *slog.Logger) *Guard {
	g := &Guard{log: log, now: time.Now}
	if t == nil || t.Authenticator == nil {
		return g
	}
	g.auth, g.audit, g.recentAuth = t.Authenticator, t.Audit, t.RecentAuth
	return g
}

// Codes is wirespec.GuardCodes, the list Derive put in each row's union.
func (*Guard) Codes(a httpwire.Access) []errcode.Code { return wirespec.GuardCodes(a) }

// Admit authenticates r for a row of a and decides its class. A Public row
// reads no credential. A passive row's check writes no session activity.
// A person row's recent sign-in is RequireRecentAuth's: its one row, the
// store download, takes the recent-sign-in check, not a full sign-in. A
// passive row is the event stream, refused held_limit past the open-stream
// caps; GuardCodes lists the code by the same Access field.
func (g *Guard) Admit(r *http.Request, _ string, a httpwire.Access, _ bool) httpwire.Admission {
	// The row runs under the request's own context, not the passive one
	// Authenticate reads.
	ctx := r.Context()
	if a.Class == httpwire.Public {
		return httpwire.Admitted(ctx, httpwire.Anonymous(), "")
	}
	if g.auth == nil {
		return httpwire.Refuse(httpwire.Anonymous(), &httpwire.Error{Code: wire.CodeAuthUnavailable, Message: "Sign-in is not available."}, "")
	}
	if a.Passive {
		r = r.WithContext(access.Passive(ctx))
	}
	ap, err := g.auth.Authenticate(r)
	if err != nil {
		e := g.refusal(ctx, err)
		g.auditUnauthenticated(r, err, e)
		return g.refuse(httpwire.Anonymous(), e, "")
	}
	p, scheme, ok := principalOf(&ap)
	if !ok {
		return g.refuse(httpwire.Anonymous(), g.refusal(ctx, errNotSessionOrKey), "")
	}
	if a.Class != httpwire.Scoped && a.Class != httpwire.Session {
		// The table has no Key row; the zero Admission answers
		// internal_not_run.
		return httpwire.Admission{}
	}
	if adm, refused := g.classRefusal(ctx, p, &ap, a); refused {
		return adm
	}
	if a.Passive && !g.streams.take(ctx, p.Credential()) {
		return httpwire.Refuse(p, &httpwire.Error{Code: wire.CodeHeldLimit, Message: "Too many live event streams are open."}, "")
	}
	return httpwire.Admitted(ctx, p, scheme)
}

// classRefusal is the refusal of authenticated ap on a row of a, a Scoped or
// Session class, when wirespec.ClassRule refuses its shape or the row's
// recent sign-in falls short.
func (g *Guard) classRefusal(ctx context.Context, p httpwire.Principal, ap *access.Principal, a httpwire.Access) (httpwire.Admission, bool) {
	switch code := wirespec.ClassRule(g.Shape(p), a); code {
	case "":
		return httpwire.Admission{}, false
	case access.CodeRecentAuthRequired:
		if err := access.RequireRecentAuth(*ap, g.recentAuth, g.now()); err != nil {
			return g.forbid(p, ap, g.refusal(ctx, err), ""), true
		}
		return httpwire.Admission{}, false
	case access.CodeScopeRequired:
		return g.forbid(p, ap, accessRefusal(code), a.Scope), true
	default:
		return g.forbid(p, ap, accessRefusal(code), ""), true
	}
}

// Person decides each action a row lists in PersonActions, a secret's
// retarget and the Security part, which change where a secret goes or how
// anyone signs in: a full sign-in within the window, never a code step-up
// alone (access.RequireRecentFullAuth).
func (g *Guard) Person(ctx context.Context, _ string) error {
	ap, _ := httpwire.PrincipalOf(ctx).Ext().(access.Principal)
	err := access.RequireRecentFullAuth(ap, g.recentAuth, g.now())
	if err == nil {
		return nil
	}
	e := g.refusal(ctx, err)
	if e.Code == access.CodeRecentAuthRequired {
		g.auditForbidden(&ap, e.Code)
	}
	return wireError(e)
}

// requirePerson is httpwire.RequirePerson for an action of the request's
// row, auditing a refused key as well: httpwire answers any principal but a
// session itself, so Person never sees that refusal.
func (g *Guard) requirePerson(ctx context.Context, action string) error {
	err := httpwire.RequirePerson(ctx, action)
	e, refused := errors.AsType[*httpwire.Error](err)
	ap, ok := httpwire.PrincipalOf(ctx).Ext().(access.Principal)
	if refused && ok && !ap.IsSession() && e.Code == errcode.Code(access.CodePersonRequired) {
		g.auditForbidden(&ap, access.CodePersonRequired)
	}
	return err
}

// Shape is p's kind and every scope its rank on the lattice passes: all
// three for a session, those at or below effective for a key, and none for
// anonymous or a principal the guard did not build.
func (*Guard) Shape(p httpwire.Principal) httpwire.Shape {
	ap, ok := p.Ext().(access.Principal)
	if !ok || p.Kind() == httpwire.ShapeAnonymous {
		return httpwire.Shape{Principal: p.Kind()}
	}
	return httpwire.Shape{Principal: p.Kind(), Scopes: wirespec.ScopesUpTo(effective(&ap))}
}

// Shapes are anonymous and wirespec.PrincipalShapes without the key of no
// scope, which wirespec.ClassRule refuses on every non-public row.
func (*Guard) Shapes() []httpwire.Shape {
	out := []httpwire.Shape{{Principal: httpwire.ShapeAnonymous}}
	for _, s := range wirespec.PrincipalShapes() {
		if s.Principal != httpwire.ShapeKey || len(s.Scopes) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// Admits is Admit's decision for a principal of shape s with no step-up:
// wirespec.ClassRule's, so false on a RecentAuth row and, for a key, on a
// PersonOnly row.
func (*Guard) Admits(s httpwire.Shape, a httpwire.Access) bool {
	switch {
	case a.Class == httpwire.Public:
		return true
	case s.Principal != httpwire.ShapeSession && s.Principal != httpwire.ShapeKey,
		a.Class != httpwire.Scoped && a.Class != httpwire.Session:
		return false
	}
	return wirespec.ClassRule(s, a) == ""
}

// cursorOwner binds a list cursor to the account for a session, so every
// session of the owner shares it, and to the key itself for a key.
func cursorOwner(p httpwire.Principal) string {
	ap, ok := p.Ext().(access.Principal)
	switch {
	case !ok || ap.User == nil:
		return ""
	case p.Kind() == httpwire.ShapeSession:
		return "user:" + strconv.FormatInt(ap.User.ID, 10)
	}
	return p.Credential()
}

// refusal maps an error Authenticate, RequireRecentAuth or
// RequireRecentFullAuth returned to its answer with access.ErrorFor. The one
// error it adds is one ErrorFor does not map, a contract break between the
// pinned access and this code, logged at ERROR and answered 503
// auth_unavailable.
func (g *Guard) refusal(ctx context.Context, err error) *access.Error {
	e, ok := access.ErrorFor(err)
	switch {
	case !ok:
		g.log.ErrorContext(ctx, "auth check failed with an error access does not map", "error", err)
		e = access.NewError(access.CodeUnavailable, "", err)
	case e.Code == access.CodeUnavailable:
		g.log.WarnContext(ctx, "auth check could not read the account store", "error", err)
	}
	return &e
}

func accessRefusal(code access.Code) *access.Error {
	e := access.NewError(code, "", nil)
	return &e
}

// refuse answers e for p, with access's challenge for its code.
func (g *Guard) refuse(p httpwire.Principal, e *access.Error, scope string) httpwire.Admission {
	h := http.Header{}
	g.auth.Challenge(h, *e, scope)
	return httpwire.Refuse(p, wireError(e), h.Get("WWW-Authenticate"))
}

// forbid answers e, a refusal of the admitted ap, and audits it unless it is
// the plain-request refusal.
func (g *Guard) forbid(p httpwire.Principal, ap *access.Principal, e *access.Error, scope string) httpwire.Admission {
	if e.Code != access.CodeHTTPSRequired {
		g.auditForbidden(ap, e.Code)
	}
	return g.refuse(p, e, scope)
}

// auditUnauthenticated hands a refused credential to the audit writer. No
// credential, a store failure and a plain request send nothing, so neither
// an outage nor a plain-HTTP proxy counts as failed sign-ins.
func (g *Guard) auditUnauthenticated(r *http.Request, err error, e *access.Error) {
	switch e.Code {
	case access.CodeAuthRequired, access.CodeUnavailable, access.CodeHTTPSRequired:
		return
	default:
	}
	ev := access.AuditEvent{Kind: kindGateFailure, Reason: auditReason(e.Code)}
	if ice, ok := errors.AsType[*access.InvalidCredentialError](err); ok {
		ev.Method, ev.KeyID = ice.Method, ice.KeyID
	}
	if ip := g.auth.ClientAddr(r).IP(); ip.IsValid() {
		ev.IP = ip.String()
	}
	g.audit(&ev)
}

// auditForbidden hands the 403 of the admitted ap to the audit writer.
func (g *Guard) auditForbidden(ap *access.Principal, code access.Code) {
	ev := access.AuditEvent{Kind: kindGateForbidden, Reason: auditReason(code), KeyID: ap.KeyID, SessionID: ap.SessionID}
	if ap.User != nil {
		ev.UserID = ap.User.ID
	}
	if !ap.IsSession() {
		ev.Method = ap.Method
	}
	if ap.IP.IsValid() {
		ev.IP = ap.IP.String()
	}
	g.audit(&ev)
}

func auditReason(c access.Code) string { return strings.TrimPrefix(string(c), "auth_") }

// wireError is e in httpwire's form; the catalog gives its status and any
// fixed Retry-After.
func wireError(e *access.Error) *httpwire.Error {
	return &httpwire.Error{Code: errcode.Code(e.Code), Message: e.Detail, Reason: e.Reason}
}

// principalOf is ap as httpwire's principal, with the scheme that admitted
// it, and false for a principal that is neither a session nor a key. Its
// credential is a non-secret id namespaced by kind; ap rides as its Ext.
func principalOf(ap *access.Principal) (httpwire.Principal, string, bool) {
	switch {
	case ap.IsSession():
		return httpwire.SessionPrincipal("session:"+ap.SessionID, accountHint(ap.User), *ap), wirespec.SchemeSession, true
	case ap.IsAPIKey():
		return httpwire.KeyPrincipal("key:"+strconv.FormatInt(ap.KeyID, 10), *ap), wirespec.SchemeAPIKey, true
	}
	return httpwire.Principal{}, "", false
}

// accountHintLabel separates the hint's digest from every other SHA-256 of
// the same fields.
const accountHintLabel = "seadex-scout account hint\x00"

// accountHint names u's account without a secret: 128 bits of SHA-256 over
// its id and creation time, so an account recreated by a store reset gets a
// new hint and a view read before the reset is refused account_mismatch.
func accountHint(u *access.User) string {
	b := strconv.AppendInt([]byte(accountHintLabel), u.ID, 10)
	b = append(b, 0)
	b = strconv.AppendInt(b, u.CreatedAt.UnixNano(), 10)
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// rank is scope's place on the lattice, 1 for read to 3 for admin, and 0
// for a scope wirespec.Scopes does not list.
func rank(scope string) int { return slices.Index(wirespec.Scopes, scope) + 1 }

// effective is the one derivation of a principal's rank on the lattice:
// admin for a browser session; for an API key, the highest of the three it
// holds, lowered to its owner's role, because access lowers only its own
// permission scopes by role. Zero is no scope, which every non-public row
// refuses.
func effective(ap *access.Principal) int {
	switch {
	case ap.IsSession():
		return rank(wirespec.ScopeAdmin)
	case !ap.IsAPIKey():
		return 0
	}
	for _, s := range slices.Backward(wirespec.Scopes) {
		if ap.HasScope(s) {
			return min(rank(s), roleCap(ap.User))
		}
	}
	return 0
}

// roleCap is the highest rank a key of u's acts at: admin for an admin, read
// for a user, and none for a role access does not define.
func roleCap(u *access.User) int {
	if u == nil {
		return 0
	}
	switch u.Role {
	case access.RoleAdmin:
		return rank(wirespec.ScopeAdmin)
	case access.RoleUser:
		return rank(wirespec.ScopeRead)
	}
	return 0
}
