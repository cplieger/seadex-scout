package accounts

import (
	"github.com/cplieger/access"
	"github.com/cplieger/access/webauthn"
	"github.com/cplieger/seadex-scout/internal/settings"
)

// The reasons passkeys are off, the Security part's derived passkey state.
const (
	PasskeysNoPublicURL    = "no_public_url" //nolint:gosec // G101: a reason name, not a credential
	PasskeysInsecureOrigin = "insecure_origin"
	PasskeysHostNotDomain  = "host_not_domain"
)

// relyingParty is the passkey half of a public URL: the relying party, or
// nil with the reason passkeys are off.
type relyingParty struct {
	rp  *webauthn.RelyingParty
	off string
}

// id is the relying party's ID, "" while passkeys are off.
func (p relyingParty) id() string {
	if p.rp == nil {
		return ""
	}
	return p.rp.ID()
}

// rpConfig is the relying party publicURL gives, or the reason passkeys are
// off. An error is a URL that is no origin, a *access.OriginError.
func rpConfig(publicURL string) (cfg webauthn.RPConfig, off string, err error) {
	if publicURL == "" {
		return cfg, PasskeysNoPublicURL, nil
	}
	o, err := access.ParseOrigin(publicURL)
	if err != nil {
		return cfg, "", err
	}
	origin := settings.HTTPSOrigin(publicURL)
	if origin == "" {
		return cfg, PasskeysInsecureOrigin, nil
	}
	host := o.Host()
	if err := webauthn.ValidateRPID(host); err != nil {
		return cfg, PasskeysHostNotDomain, nil
	}
	cfg = webauthn.RPConfig{ID: host, DisplayName: "seadex-scout"}
	// webauthn's default is https://<ID> on port 443, plus http://localhost
	// for the ID localhost, so any other origin is named in Origins.
	if origin != "https://"+host {
		cfg.Origins = []string{origin}
	}
	return cfg, "", nil
}

// newRelyingParty builds the relying party publicURL gives. An error is a
// URL that is no origin, or one webauthn.New refuses.
func newRelyingParty(publicURL string) (relyingParty, error) {
	cfg, off, err := rpConfig(publicURL)
	if err != nil || off != "" {
		return relyingParty{off: off}, err
	}
	rp, err := webauthn.New(cfg)
	if err != nil {
		return relyingParty{}, err
	}
	return relyingParty{rp: rp}, nil
}
