package wirespec_test

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/wirespec"
)

func classCounts(ds []accesshttp.Descriptor) map[accesshttp.Class]int {
	out := map[accesshttp.Class]int{}
	for i := range ds {
		out[ds[i].Class]++
	}
	return out
}

// pinnedClasses is the pinned access tag's 73 descriptors by class with the
// three key scopes empty: no class among them admits an API key.
var pinnedClasses = map[accesshttp.Class]int{
	accesshttp.ClassPublic: 29, accesshttp.ClassSession: 23, accesshttp.ClassRecentAuth: 21,
}

func TestAuthCensus(t *testing.T) {
	ds := accesshttp.Descriptors(wirespec.AuthDescriptorConfig())
	mounted, err := wirespec.MountedAuth(ds)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("the pinned tag's descriptors keep their classes", func(t *testing.T) {
		if got := classCounts(ds); !maps.Equal(got, pinnedClasses) {
			t.Errorf("classes %v; want %v", got, pinnedClasses)
		}
	})
	t.Run("an admin scope opens descriptors to keys", func(t *testing.T) {
		cfg := wirespec.AuthDescriptorConfig()
		cfg.AdminScope = wirespec.ScopeAdmin
		got := classCounts(accesshttp.Descriptors(cfg))
		if maps.Equal(got, pinnedClasses) || got[accesshttp.ClassKeyScope] == 0 {
			t.Errorf("classes with AdminScope %q = %v; want key_scope descriptors the census refuses", cfg.AdminScope, got)
		}
	})
	t.Run("the table lists 47 mounted and 26 unmounted names", func(t *testing.T) {
		if m, n := len(authmount.Names(authmount.Mounted)), len(authmount.Names(authmount.NotMounted)); m != 47 || n != 26 {
			t.Errorf("mounted %d, not mounted %d; want 47 and 26", m, n)
		}
	})
	t.Run("the security log is a session route at GET /api/v1/auth/security-log", func(t *testing.T) {
		i := slices.IndexFunc(mounted, func(d accesshttp.Descriptor) bool { return d.Name == "authAdminSecurityLog" })
		if i < 0 {
			t.Fatal("no authAdminSecurityLog route")
		}
		if d := mounted[i]; d.Class == accesshttp.ClassPublic || d.Method != http.MethodGet || d.Path != "/api/v1/auth/security-log" {
			t.Errorf("authAdminSecurityLog = %s %s %s; want a session route at GET /api/v1/auth/security-log", d.Method, d.Path, d.Class)
		}
	})
	t.Run("the mounted routes", func(t *testing.T) {
		var names []string
		public := 0
		for i := range mounted {
			d := &mounted[i]
			names = append(names, d.Name)
			if d.Class == accesshttp.ClassPublic {
				public++
			}
			if !strings.HasPrefix(d.Path, authmount.Prefix+"/") {
				t.Errorf("%s: path %s outside %s", d.Name, d.Path, authmount.Prefix)
			}
			if d.Passive != slices.Contains([]string{"authState", "authMe"}, d.Name) {
				t.Errorf("%s: passive %t", d.Name, d.Passive)
			}
			if len(d.Codes) == 0 {
				t.Errorf("%s: no error codes", d.Name)
			}
		}
		slices.Sort(names)
		if want := authmount.Names(authmount.Mounted); !slices.Equal(names, want) {
			t.Errorf("routes %v; want the mounted names %v", names, want)
		}
		if public != 19 || len(mounted)-public != 28 {
			t.Errorf("%d public and %d session routes; want 19 and 28", public, len(mounted)-public)
		}
	})
	t.Run("no mounted route is under the product table's rows", func(t *testing.T) {
		product := wirespec.Product()
		for i := range mounted {
			for _, ep := range product.Endpoints {
				if wirespec.Prefix+ep.Path == mounted[i].Path {
					t.Errorf("%s is also %s's path", mounted[i].Name, ep.Name)
				}
			}
		}
	})
	t.Run("a descriptor the table does not list fails", func(t *testing.T) {
		of := func(name string) authmount.State {
			if name == "authMe" {
				return authmount.Unlisted
			}
			return authmount.Of(name)
		}
		if _, err := wirespec.MountedAuthWith(ds, of); err == nil || !strings.Contains(err.Error(), "authMe") {
			t.Errorf("err = %v; want authMe named", err)
		}
	})
	t.Run("a listed name with no descriptor fails", func(t *testing.T) {
		short := slices.DeleteFunc(slices.Clone(ds), func(d accesshttp.Descriptor) bool { return d.Name == "authAdminTokens" })
		if _, err := wirespec.MountedAuth(short); err == nil || !strings.Contains(err.Error(), "authAdminTokens") {
			t.Errorf("err = %v; want authAdminTokens named", err)
		}
	})
	t.Run("a mounted route a key reaches fails", func(t *testing.T) {
		cfg := wirespec.AuthDescriptorConfig()
		cfg.CreateKeysScope = wirespec.ScopeAdmin
		if _, err := wirespec.MountedAuth(accesshttp.Descriptors(cfg)); err == nil || !strings.Contains(err.Error(), "authKeyCreate") {
			t.Errorf("err = %v; want authKeyCreate named", err)
		}
	})
	t.Run("a mounted route keeps its method and path", func(t *testing.T) {
		i := slices.IndexFunc(mounted, func(d accesshttp.Descriptor) bool { return d.Name == "authOIDCCallback" })
		if i < 0 || mounted[i].Method != http.MethodGet || mounted[i].Path != authmount.OIDCPrefix+"/callback" || mounted[i].Class != accesshttp.ClassPublic {
			t.Errorf("authOIDCCallback = %+v; want public GET %s/callback", mounted, authmount.OIDCPrefix)
		}
	})
}
