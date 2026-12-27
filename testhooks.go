//go:build functional || seadex_scout_e2e

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// The tagged binary's environment. Each is read only by applyTestHooks, and
// an unset one keeps the daemon's own value.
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
	// testSecurityEnv is a Security part as JSON, saved at a start whose
	// store holds none: until the route gate admits a session, no route
	// can save it.
	testSecurityEnv = "SEADEX_SCOUT_TEST_SECURITY"
	// testCommitFaultEnv names a file: while it exists, every store commit
	// fails with ENOSPC, as on a full disk.
	testCommitFaultEnv = "SEADEX_SCOUT_TEST_COMMIT_FAULT"
)

// applyTestHooks points the daemon's paths, product port and upstreams at what
// the test environment names. An animap origin with no readable certificate
// is an error, since every mapping fetch would then fail TLS.
func applyTestHooks() error {
	if dir := os.Getenv(testConfigDirEnv); dir != "" {
		moveConfigDir(dir)
	}
	animap, transport, err := animapFromEnv()
	if err != nil {
		return err
	}
	security, err := securityFromEnv(os.Getenv(testSecurityEnv))
	if err != nil {
		return err
	}
	listen, seadex, anilist := os.Getenv(testListenEnv), os.Getenv(testSeaDexEnv), os.Getenv(testAniListEnv)
	fault := os.Getenv(testCommitFaultEnv)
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
		if fault != "" {
			d.open.CommitFault = commitFault(fault)
		}
		d.seed = seedSecurity(d.schema.settings, d.clock, security)
	}
	return applyE2EHooks()
}

// commitFault fails each commit with ENOSPC while the file armed exists.
func commitFault(armed string) func(context.Context) error {
	return func(context.Context) error {
		if _, err := os.Stat(armed); err == nil { //nolint:gosec // G703: the test's own fault file
			return syscall.ENOSPC
		}
		return nil
	}
}

// moveConfigDir moves every path under /config into dir.
func moveConfigDir(dir string) {
	defaultStorePath = filepath.Join(dir, "seadex-scout.db")
	defaultBackupDir = filepath.Join(dir, "backups")
	defaultTriggerSocketPath = filepath.Join(dir, "run", "trigger.sock")
	defaultAdminSocketPath = filepath.Join(dir, "run", "admin.sock")
	defaultSetupTokenPath = filepath.Join(dir, "run", "setup-token")
	defaultKeyPath = filepath.Join(dir, "keys", "seadex-scout.key")
	defaultV2Dir = dir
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

// securityFromEnv decodes raw as a Security part, nil when raw is "".
func securityFromEnv(raw string) (*settings.Security, error) {
	if raw == "" {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	var sec settings.Security
	if err := dec.Decode(&sec); err != nil {
		return nil, fmt.Errorf("%s: %w", testSecurityEnv, err)
	}
	return &sec, nil
}

// seedSecurity saves sec as the Security part's first version, and does
// nothing once the store holds one; it is nil when sec is.
func seedSecurity(t *settings.Tables, clock passes.Clock, sec *settings.Security) func(context.Context, *store.Store) error {
	if sec == nil {
		return nil
	}
	return func(ctx context.Context, st *store.Store) error {
		var version uint64
		err := st.View(ctx, func(r *store.ReadTx) error {
			m, merr := t.Meta(r, settings.PartSecurity)
			version = m.Version
			return merr
		})
		if err != nil || version != 0 {
			return err
		}
		return st.Write(ctx, settings.OpSave, func(tx *store.Tx) error {
			_, aerr := t.Apply(tx, sec, 0, clock.Now())
			return aerr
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
