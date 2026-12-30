//go:build functional || seadex_scout_e2e

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/cplieger/go/core/masked"
	libsettings "github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The tagged binary's environment. Each is read only by applyTestHooks. An
// unset one keeps the daemon's own value, but for testConfigDirEnv, without
// which nothing starts.
const (
	// testConfigDirEnv moves every path under /config into the named
	// directory. The ports follow their own variables as in production.
	testConfigDirEnv = "SEADEX_SCOUT_TEST_CONFIG_DIR"
	testSeaDexEnv    = "SEADEX_SCOUT_TEST_SEADEX_URL"
	testAniListEnv   = "SEADEX_SCOUT_TEST_ANILIST_URL"
	// testAnimapEnv is the animap release host's https origin, and
	// testAnimapCAEnv a PEM file holding the certificate it presents.
	testAnimapEnv   = "SEADEX_SCOUT_TEST_ANIMAP_URL"
	testAnimapCAEnv = "SEADEX_SCOUT_TEST_ANIMAP_CA"
	// testConnectionsEnv is Sonarr's and Radarr's section as JSON, each by its
	// name, and testSecretsEnv stored secrets as a JSON object by name, saved at
	// a start whose store holds none of the section: until a first account
	// exists, no route can save them.
	testConnectionsEnv = "SEADEX_SCOUT_TEST_CONNECTIONS"
	testSecretsEnv     = "SEADEX_SCOUT_TEST_SECRETS" //nolint:gosec // G101: a variable's name, not a credential
)

// applyTestHooks points the daemon's paths and upstreams at what
// the test environment names. No config directory is an error, and so is an
// animap origin with no readable certificate, since every mapping fetch would
// then fail TLS.
func applyTestHooks() error {
	dir := os.Getenv(testConfigDirEnv)
	if dir == "" {
		return errors.New(testConfigDirEnv + " is not set, and a test never opens the real /config")
	}
	moveConfigDir(dir)
	animap, transport, err := animapFromEnv()
	if err != nil {
		return err
	}
	seed, err := seedFromEnv()
	if err != nil {
		return err
	}
	seadex, anilist := os.Getenv(testSeaDexEnv), os.Getenv(testAniListEnv)
	testDeps = func(d *composeDeps) {
		if seadex != "" {
			d.upstream.seadex = seadex
		}
		if anilist != "" {
			d.upstream.anilist = anilist
		}
		if animap != "" {
			d.upstream.mapping.Base = animap
		}
		if transport != nil {
			d.upstream.transport = transport
		}
		d.seed = seed
	}
	return applyE2EHooks()
}

// moveConfigDir moves every path under /config into dir.
func moveConfigDir(dir string) {
	defaultDataDir = dir
	defaultKeyPath = filepath.Join(dir, "keys", "seadex-scout.key")
}

// animapFromEnv is the animap origin the environment names and the
// transport that trusts its certificate.
func animapFromEnv() (string, http.RoundTripper, error) {
	transport, err := animapTransport(os.Getenv(testAnimapCAEnv))
	if err != nil {
		return "", nil, err
	}
	animap := os.Getenv(testAnimapEnv)
	if animap != "" && transport == nil {
		return "", nil, errors.New(testAnimapEnv + " needs " + testAnimapCAEnv)
	}
	return animap, transport, nil
}

// seedFromEnv saves the sections the environment names with their secrets, each unless
// somebody has saved it; nil for none.
func seedFromEnv() (func(context.Context, *store.Store, *settings.Sections) error, error) {
	var arrs map[string]settings.ArrConnection
	var secrets map[settings.SecretName]string
	if err := errors.Join(decodeEnv(testConnectionsEnv, &arrs), decodeEnv(testSecretsEnv, &secrets)); err != nil {
		return nil, err
	}
	if len(arrs) == 0 {
		return nil, nil
	}
	return func(ctx context.Context, st *store.Store, t *settings.Sections) error {
		return st.Write(ctx, store.OpSettings, func(tx *store.Tx) error {
			var errs []error
			for name, s := range map[settings.SecretName]*libsettings.Section[settings.ArrConnection]{
				settings.SecretSonarrAPIKey: t.Sonarr, settings.SecretRadarrAPIKey: t.Radarr,
			} {
				if v, named := arrs[s.Name]; named {
					errs = append(errs, saveFirst(tx, s, v, masked.NewSecret(secrets[name])))
				}
			}
			return errors.Join(errs...)
		})
	}, nil
}

// saveFirst saves v with key unless somebody has saved the section.
func saveFirst(tx *store.Tx, s *libsettings.Section[settings.ArrConnection], v settings.ArrConnection, key masked.Secret) error {
	ctx, sq := tx.Read().SQL()
	old, err := s.Get(ctx, sq)
	if err != nil || !old.At.IsZero() {
		return err
	}
	_, err = s.Set(ctx, sq, "test", libsettings.Input[settings.ArrConnection]{
		Tag: old.Tag, Value: v, Secrets: map[string]libsettings.SecretChange{"api_key": libsettings.Replace(key)},
	})
	return err
}

// decodeEnv decodes env's JSON into v, which stays as it is when env is
// unset.
func decodeEnv(env string, v any) error {
	raw := os.Getenv(env)
	if raw == "" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", env, err)
	}
	return nil
}

// animapTransport trusts the PEM certificate in the file ca, or is nil when
// ca is "".
func animapTransport(ca string) (http.RoundTripper, error) {
	if ca == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(ca) //nolint:gosec // G304: the test's own certificate file
	if err != nil {
		return nil, fmt.Errorf("%s: %w", testAnimapCAEnv, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s: %s holds no PEM certificate", testAnimapCAEnv, ca)
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("http.DefaultTransport is not an *http.Transport")
	}
	t := base.Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return t, nil
}
