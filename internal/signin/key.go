package signin

import (
	"errors"
	"fmt"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/core/sealed"
)

// What the sign-in takes from the key file: the key that names failed tries, and the one that
// seals authenticator apps.
const (
	labelFailures sealed.Label = "seadex-scout/signin/failures/v1"
	labelCodes    sealed.Label = "seadex-scout/signin/codes/v1"
)

// keysOf are the sign-in's keys out of that of the key file. Without it the authenticator apps
// people have are away, which lets nobody in, and the failed tries count from zero.
func keysOf(file *sealed.Sealer) (codes account.TOTPConfig, failures []byte, err error) {
	codes = account.TOTPConfig{Issuer: appName}
	if file.KeyIDs().Current == "" {
		codes.Away = true
		return codes, access.GenerateSealerKey(), nil
	}
	_, key, err1 := file.MAC(labelCodes, nil)
	_, failures, err2 := file.MAC(labelFailures, nil)
	if err = errors.Join(err1, err2); err != nil {
		return codes, nil, fmt.Errorf("signin: %w", err)
	}
	codes.Sealer, err = access.NewSealer(key)
	return codes, failures, err
}
