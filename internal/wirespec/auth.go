package wirespec

import (
	"errors"
	"fmt"

	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
)

// AuthDescriptorConfig is the configuration access's routes are composed and
// listed with: the app's two prefixes, and the three key scopes empty, so no
// descriptor admits an API key.
func AuthDescriptorConfig() accesshttp.DescriptorConfig {
	return accesshttp.DescriptorConfig{Prefix: authmount.Prefix, OIDCPrefix: authmount.OIDCPrefix}
}

// MountedAuth is the routes among ds that authmount lists as mounted. It
// refuses, listing every case, a descriptor authmount does not list, a listed
// name ds lacks, and a mounted route whose class admits more than a session,
// so no access version can put an unclassified or key-reachable route on the
// mux.
func MountedAuth(ds []accesshttp.Descriptor) ([]accesshttp.Descriptor, error) {
	return mountedAuth(ds, authmount.Of)
}

func mountedAuth(ds []accesshttp.Descriptor, of func(string) authmount.State) ([]accesshttp.Descriptor, error) {
	var errs []error
	out := make([]accesshttp.Descriptor, 0, len(ds))
	seen := map[string]bool{}
	for i := range ds {
		d := &ds[i]
		seen[d.Name] = true
		switch of(d.Name) {
		case authmount.Unlisted:
			errs = append(errs, fmt.Errorf("%s: not in the mount table", d.Name))
			continue
		case authmount.NotMounted:
			continue
		case authmount.Mounted:
		}
		switch d.Class {
		case accesshttp.ClassPublic, accesshttp.ClassSession, accesshttp.ClassRecentAuth:
			out = append(out, *d)
		default:
			errs = append(errs, fmt.Errorf("%s: mounted with class %s, which admits more than a session", d.Name, d.Class))
		}
	}
	for _, s := range []authmount.State{authmount.Mounted, authmount.NotMounted} {
		for _, name := range authmount.Names(s) {
			if !seen[name] && of(name) == s {
				errs = append(errs, fmt.Errorf("%s: in the mount table, not among access's routes", name))
			}
		}
	}
	return out, errors.Join(errs...)
}
