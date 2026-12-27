package wirespec

import (
	"slices"

	"github.com/cplieger/access"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// GuardCodes is every code the server's guard refuses a row of access a
// with, the guardCodes httpwire.Derive and the guard's Codes both read: the
// sign-in codes, the open-stream cap on a passive row (the event stream),
// and every code ClassRule gives a shape of PrincipalShapes.
func GuardCodes(a httpwire.Access) []errcode.Code {
	if a.Class == httpwire.Public {
		return nil
	}
	codes := []errcode.Code{
		wire.CodeAuthRequired, wire.CodeAuthSessionExpired, wire.CodeAuthInvalidCredentials, wire.CodeAuthKeyInvalid,
		wire.CodeAuthBadRequest, wire.CodeAuthHTTPSRequired, wire.CodeAuthUnavailable,
	}
	if a.Passive {
		codes = append(codes, wire.CodeHeldLimit)
	}
	for _, s := range PrincipalShapes() {
		if c := errcode.Code(ClassRule(s, a)); c != "" && !slices.Contains(codes, c) {
			codes = append(codes, c)
		}
	}
	return codes
}

// ClassRule is the one class decision on a Scoped or Session row for a
// signed-in principal of shape s, which the server's guard enforces and
// projects: a key is refused a row that is not Scoped or is PersonOnly, then
// a Scoped row whose scope it lacks; a RecentAuth row then asks for a recent
// sign-in. "" passes the class check.
func ClassRule(s httpwire.Shape, a httpwire.Access) access.Code {
	switch {
	case s.Principal == httpwire.ShapeKey && (a.Class != httpwire.Scoped || a.PersonOnly):
		return access.CodePersonRequired
	case s.Principal == httpwire.ShapeKey && !slices.Contains(s.Scopes, a.Scope):
		return access.CodeScopeRequired
	case a.RecentAuth:
		return access.CodeRecentAuthRequired
	}
	return ""
}

// PrincipalShapes are the one list of the shapes a credential authenticates
// to: a key at each rank of Scopes, from no scope to all, then a session,
// which holds them all.
func PrincipalShapes() []httpwire.Shape {
	out := make([]httpwire.Shape, 0, len(Scopes)+2)
	for r := range len(Scopes) + 1 {
		out = append(out, httpwire.Shape{Principal: httpwire.ShapeKey, Scopes: ScopesUpTo(r)})
	}
	return append(out, httpwire.Shape{Principal: httpwire.ShapeSession, Scopes: ScopesUpTo(len(Scopes))})
}

// ScopesUpTo are the scopes of rank 1 to r on the lattice Scopes orders,
// sorted as a Shape holds them.
func ScopesUpTo(r int) []string {
	if r == 0 {
		return nil
	}
	return slices.Sorted(slices.Values(Scopes[:r]))
}
