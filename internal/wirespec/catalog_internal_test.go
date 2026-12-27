package wirespec

import (
	"maps"
	"reflect"
	"testing"

	"github.com/cplieger/go/errcode"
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
	for _, set := range []map[errcode.Code]httpwire.Spec{appCodes, authCodes} {
		for code := range set {
			if d, ok := Catalog.Detail(code); ok {
				got[code] = d
			}
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("codes with a detail = %v, want the nine arr failure codes with %v", got, arrFailure)
	}
}

// host_not_allowed answers httpserver's sentence over the variable and the
// public URL, the host check's two sources.
func TestHostNotAllowedIsHttpserversSentence(t *testing.T) {
	want := httpserver.HostRefusalSpecs("SEADEX_SCOUT_ALLOWED_HOSTS", httpserver.WithHostSource("the public URL in Settings", nil))[wire.CodeHostNotAllowed]
	got, ok := Catalog.Lookup(wire.CodeHostNotAllowed)
	if !ok || got != want {
		t.Errorf("host_not_allowed = %+v, want httpserver's %+v", got, want)
	}
}
