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

	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The tagged binary's environment. Each is read only by applyTestHooks. An
// unset one keeps the daemon's own value, but for testConfigDirEnv, without
// which nothing starts.
const (
	// testConfigDirEnv moves every path under /config into the named
	// directory. testListenEnv moves the product port; the ops listener
	// and the health probe follow OPS_LISTEN_ADDR as in production.
	testConfigDirEnv = "SEADEX_SCOUT_TEST_CONFIG_DIR"
	testListenEnv    = "SEADEX_SCOUT_TEST_LISTEN"
	testSeaDexEnv    = "SEADEX_SCOUT_TEST_SEADEX_URL"
	testAniListEnv   = "SEADEX_SCOUT_TEST_ANILIST_URL"
	// testAnimapEnv is the animap release host's https origin, and
	// testAnimapCAEnv a PEM file holding the certificate it presents.
	testAnimapEnv   = "SEADEX_SCOUT_TEST_ANIMAP_URL"
	testAnimapCAEnv = "SEADEX_SCOUT_TEST_ANIMAP_CA"
	// testSecurityEnv and testConnectionsEnv are a part as JSON, and
	// testSecretsEnv stored secrets as a JSON object by name, saved at a
	// start whose store holds none of the part: until a first account
	// exists, no route can save them.
	testSecurityEnv    = "SEADEX_SCOUT_TEST_SECURITY"
	testConnectionsEnv = "SEADEX_SCOUT_TEST_CONNECTIONS"
	testSecretsEnv     = "SEADEX_SCOUT_TEST_SECRETS"
)

// applyTestHooks points the daemon's paths, product port and upstreams at what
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
	saves, err := savesFromEnv()
	if err != nil {
		return err
	}
	listen, seadex, anilist := os.Getenv(testListenEnv), os.Getenv(testSeaDexEnv), os.Getenv(testAniListEnv)
	testDeps = func(d *composeDeps) {
		if listen != "" {
			d.listen.addr = listen
		}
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
		d.seed = seedSaves(d.schema.settings, d.clock, saves)
	}
	return applyE2EHooks()
}

// moveConfigDir moves every path under /config into dir.
func moveConfigDir(dir string) {
	defaultDataDir = dir
	defaultTriggerSocketPath = filepath.Join(dir, "run", "trigger.sock")
	defaultAdminSocketPath = filepath.Join(dir, "run", "admin.sock")
	defaultSetupTokenPath = filepath.Join(dir, "run", "setup-token")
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

// savesFromEnv is each part the environment names, with its secrets.
func savesFromEnv() ([]*settings.Save, error) {
	var secrets map[settings.SecretName]string
	if err := decodeEnv(testSecretsEnv, &secrets); err != nil {
		return nil, err
	}
	var saves []*settings.Save
	for env, p := range map[string]settings.Part{testSecurityEnv: &settings.Security{}, testConnectionsEnv: &settings.Connections{}} {
		if os.Getenv(env) == "" {
			continue
		}
		if err := decodeEnv(env, p); err != nil {
			return nil, err
		}
		save := &settings.Save{Part: p, Secrets: settings.SecretEdit{Set: map[string]masked.Secret{}}}
		for name, value := range secrets {
			if part, field, _ := settings.SecretField(name); part == p.PartName() {
				save.Secrets.Set[field] = masked.NewSecret(value)
				delete(secrets, name)
			}
		}
		saves = append(saves, save)
	}
	if len(secrets) > 0 {
		return nil, fmt.Errorf("%s names a secret of no part the environment gives", testSecretsEnv)
	}
	return saves, nil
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

// seedSaves saves each of saves as its part's first version, and leaves a
// part the store holds; it is nil when saves is empty.
func seedSaves(t *settings.Tables, clock passes.Clock, saves []*settings.Save) func(context.Context, *store.Store) error {
	if len(saves) == 0 {
		return nil
	}
	return func(ctx context.Context, st *store.Store) error {
		// A new store holds no copy to judge again; the daemon binds its own
		// hooks once it is composed.
		t.Bind(settings.Hooks{Rejudge: func(*store.Tx) (settings.Rejudged, error) { return settings.Rejudged{}, nil }})
		return st.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
			for _, save := range saves {
				m, err := t.Meta(tx.Read(), save.Part.PartName())
				if err != nil {
					return err
				}
				if m.Version != 0 {
					continue
				}
				if _, err := t.ApplySave(tx, save, clock.Now()); err != nil {
					return err
				}
			}
			return nil
		})
	}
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
