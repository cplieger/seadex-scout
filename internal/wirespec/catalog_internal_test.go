package wirespec

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// Exactly the arr failure codes carry a detail, the ArrFailure.
func TestOnlyArrFailuresCarryTheDetail(t *testing.T) {
	arrFailure := reflect.TypeFor[wire.ArrFailure]()
	want := map[errcode.Code]reflect.Type{
		wire.CodeArrUnauthorized: arrFailure, wire.CodeArrUnreachable: arrFailure, wire.CodeArrTimeout: arrFailure,
		wire.CodeArrStatus: arrFailure, wire.CodeArrChanged: arrFailure, wire.CodeArrUnsupported: arrFailure,
		wire.CodeArrBadAnswer: arrFailure, wire.CodeArrRefused: arrFailure, wire.CodeArrNotSent: arrFailure,
	}
	got := map[errcode.Code]reflect.Type{}
	for _, set := range []map[errcode.Code]httpwire.Spec{appCodes, accesswire.Specs(), accesswire.RouteSpecs()} {
		for code := range set {
			if d, ok := Catalog.Detail(code); ok && Catalog.Adapter(code) == "" && !strings.HasPrefix(string(code), "auth_") {
				got[code] = d
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("codes with a detail = %v, want the nine arr failure codes with %v", got, arrFailure)
	}
}

// host_not_allowed answers httpserver's sentence over the variable that lists
// the names.
func TestHostNotAllowedIsHttpserversSentence(t *testing.T) {
	want := httpserver.HostRefusalSpecs("ALLOWED_HOSTS")[wire.CodeHostNotAllowed]
	got, ok := Catalog.Lookup(wire.CodeHostNotAllowed)
	if !ok || got.Remediation != want.Remediation || got.Status != want.Status {
		t.Errorf("host_not_allowed = %+v, want httpserver's %+v", got, want)
	}
}
