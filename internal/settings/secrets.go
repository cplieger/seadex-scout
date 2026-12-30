package settings

import (
	"context"

	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
)

// SecretName is a secret of the settings, by the name metrics and the log know it by.
type SecretName string

// The secrets.
//
//nolint:gosec // G101: names of settings, not credentials
const (
	SecretSonarrAPIKey SecretName = "sonarr_api_key"
	SecretRadarrAPIKey SecretName = "radarr_api_key"
	SecretProwlarrKey  SecretName = "prowlarr_key"
	SecretABPasskey    SecretName = "ab_passkey"
)

// arrKey is the name of an arr's key in its section.
const arrKey = "api_key"

// SecretNames lists the secrets.
func SecretNames() []SecretName {
	return []SecretName{SecretSonarrAPIKey, SecretRadarrAPIKey, SecretProwlarrKey, SecretABPasskey}
}

// Place is the section a secret is in and its name there.
func (n SecretName) Place() (section, name string) {
	switch n {
	case SecretSonarrAPIKey:
		return SectionSonarr, arrKey
	case SecretRadarrAPIKey:
		return SectionRadarr, arrKey
	default:
		return SectionIndexer, string(n)
	}
}

// Secret is a stored secret: how it is, and its text while it is usable.
type Secret struct {
	Value masked.Secret
	State settings.SecretState
}

// Secrets reads all of them.
func (s *Sections) Secrets(ctx context.Context, q sqlitestore.Queryer) (map[SecretName]Secret, error) {
	all := make(map[SecretName]Secret, 4)
	for _, n := range SecretNames() {
		section, name := n.Place()
		read := s.Indexer.Secret
		switch section {
		case SectionSonarr:
			read = s.Sonarr.Secret
		case SectionRadarr:
			read = s.Radarr.Secret
		}
		v, state, err := read(ctx, q, name)
		if err != nil {
			return nil, err
		}
		all[n] = Secret{Value: v, State: state}
	}
	return all, nil
}
