package accounts

import (
	"context"
	"errors"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
)

// AdminActor is the admin socket's out-of-band channel, the actor its
// commands carry in access's events and in their diagnostics lines.
const AdminActor = "admin-socket"

// ErrNoOwner is an owner command's refusal while no account exists.
var ErrNoOwner = errors.New("accounts: no account exists yet")

// ErrManyUsers is an owner command's refusal when more than one user is
// stored, which the single-owner policy never creates.
var ErrManyUsers = errors.New("accounts: more than one user is stored")

// IssueTemporaryPassword issues the owner a one-time password as the admin
// socket (access's SetTemporaryPassword): it ends every session of the
// owner's and, unless keepKeys, deletes their API keys, in one transaction.
// The password is the caller's to print once and is never logged.
func (a *Auth) IssueTemporaryPassword(ctx context.Context, keepKeys bool) (account.IssuedTemporaryPassword, error) {
	owner, err := a.ownerID(ctx)
	if err != nil {
		return account.IssuedTemporaryPassword{}, err
	}
	issued, err := a.svc.SetTemporaryPassword(ctx, account.OutOfBand(AdminActor), owner, account.TemporaryPasswordOptions{KeepKeys: keepKeys})
	if errors.Is(err, account.ErrNotFound) {
		return account.IssuedTemporaryPassword{}, ErrNoOwner
	}
	return issued, err
}

// ownerID is the one stored user's id: ErrNoOwner with none, and
// ErrManyUsers, logged, with more.
func (a *Auth) ownerID(ctx context.Context) (int64, error) {
	users, err := a.store.ListUsers(ctx)
	if err != nil {
		return 0, err
	}
	switch len(users) {
	case 0:
		return 0, ErrNoOwner
	case 1:
		return users[0].ID, nil
	default:
		a.log.Error("more than one user is stored under the single-owner policy; no temporary password was issued", "users", len(users))
		return 0, ErrManyUsers
	}
}

// IssueSetupToken issues a new setup token as the admin socket while no
// account exists, voiding every earlier one, and rewrites the setup-token
// file; once one exists it is account.ErrSetupComplete and the file is
// removed. The token is the caller's to print; TestIssueSetupToken holds that
// it is never logged.
func (a *Auth) IssueSetupToken(ctx context.Context) (access.Secret, error) {
	return a.setup.reissue(ctx)
}
