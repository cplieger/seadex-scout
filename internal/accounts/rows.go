package accounts

import (
	"cmp"
	"slices"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// item is one element of a list whose order is part of its meaning (a key's
// lineage path, its scopes as written). The row keeps the element's place,
// so the canonical sort by place gives the list back as written.
type item[T cmp.Ordered] struct {
	V T   `json:"v"`
	I int `json:"i"`
}

func itemsOf[T cmp.Ordered](xs []T) []item[T] {
	if len(xs) == 0 {
		return nil
	}
	out := make([]item[T], len(xs))
	for i, x := range xs {
		out[i] = item[T]{I: i, V: x}
	}
	return out
}

func valuesOf[T cmp.Ordered](items []item[T]) []T {
	if len(items) == 0 {
		return nil
	}
	sorted := sortItems(items)
	out := make([]T, len(sorted))
	for i, it := range sorted {
		out[i] = it.V
	}
	return out
}

func sortItems[T cmp.Ordered](items []item[T]) []item[T] {
	if len(items) == 0 {
		return nil
	}
	out := slices.Clone(items)
	slices.SortFunc(out, func(a, b item[T]) int {
		return cmp.Or(cmp.Compare(a.I, b.I), cmp.Compare(a.V, b.V))
	})
	return out
}

func nilIfEmpty(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}

func millis(t time.Time) store.Millis { return store.MillisOf(t) }

func hashOf(text string) access.Hash { return access.NewHash(text) }

// optMillis stores a zero time as 0, which omitempty leaves absent, so a row
// written before the field existed reads back the zero time, not the epoch.
func optMillis(t time.Time) store.Millis {
	if t.IsZero() {
		return 0
	}
	return millis(t)
}

func optTime(m store.Millis) time.Time {
	if m == 0 {
		return time.Time{}
	}
	return m.Time()
}

type userRow struct {
	Username       string       `json:"username"`
	Email          string       `json:"email,omitempty"`
	DisplayName    string       `json:"display_name,omitempty"`
	PasswordHash   string       `json:"password_hash,omitempty"`
	Role           string       `json:"role,omitempty"`
	OIDCIssuer     string       `json:"oidc_issuer,omitempty"`
	OIDCSubject    string       `json:"oidc_subject,omitempty"`
	WebAuthnHandle []byte       `json:"webauthn_handle,omitempty"`
	CreatedAt      store.Millis `json:"created_at"`
	UpdatedAt      store.Millis `json:"updated_at"`
	RecoveryGen    uint64       `json:"recovery_generation,omitempty"`
	Enabled        bool         `json:"enabled"`
	Owner          bool         `json:"owner,omitempty"`
	Waiting        bool         `json:"waiting_approval,omitempty"`
}

func (r *userRow) Canonicalize() { r.WebAuthnHandle = nilIfEmpty(r.WebAuthnHandle) }

func userRowOf(u *access.User) userRow {
	return userRow{
		CreatedAt:      millis(u.CreatedAt),
		UpdatedAt:      millis(u.UpdatedAt),
		Username:       u.Username,
		Email:          u.Email,
		DisplayName:    u.DisplayName,
		PasswordHash:   u.PasswordHash.Reveal(),
		Role:           string(u.Role),
		OIDCIssuer:     u.OIDC.Issuer,
		OIDCSubject:    u.OIDC.Subject,
		WebAuthnHandle: slices.Clone(u.WebAuthnHandle),
		RecoveryGen:    u.RecoveryGeneration,
		Enabled:        u.Enabled,
		Owner:          u.Owner,
		Waiting:        u.WaitingApproval,
	}
}

func (r *userRow) user(id uint64) *access.User {
	return &access.User{
		CreatedAt:          r.CreatedAt.Time(),
		UpdatedAt:          r.UpdatedAt.Time(),
		Username:           r.Username,
		Email:              r.Email,
		DisplayName:        r.DisplayName,
		PasswordHash:       hashOf(r.PasswordHash),
		Role:               access.Role(r.Role),
		OIDC:               access.OIDCIdentity{Issuer: r.OIDCIssuer, Subject: r.OIDCSubject},
		WebAuthnHandle:     slices.Clone(r.WebAuthnHandle),
		ID:                 int64(id), //nolint:gosec // ids stay below 2^53 (newID)
		RecoveryGeneration: r.RecoveryGen,
		Enabled:            r.Enabled,
		Owner:              r.Owner,
		WaitingApproval:    r.Waiting,
	}
}

type sessionRow struct {
	UserAgent    string       `json:"user_agent,omitempty"`
	TokenHash    string       `json:"token_hash"`
	AuthMethod   string       `json:"auth_method,omitempty"`
	Label        string       `json:"label,omitempty"`
	LastIP       string       `json:"last_ip,omitempty"`
	LastActivity store.Millis `json:"last_activity"`
	AuthTime     store.Millis `json:"auth_time,omitempty"`
	StepUpTime   store.Millis `json:"step_up_time,omitempty"`
	CreatedAt    store.Millis `json:"created_at"`
	UserID       int64        `json:"user_id"`
	IdleCap      int64        `json:"idle_cap_ns,omitempty"`
	AbsoluteCap  int64        `json:"absolute_cap_ns,omitempty"`
	MultiFactor  bool         `json:"multi_factor,omitempty"`
}

func (*sessionRow) Canonicalize() {}

func sessionRowOf(s *access.Session) sessionRow {
	return sessionRow{
		CreatedAt:    millis(s.CreatedAt),
		LastActivity: millis(s.LastActivity),
		AuthTime:     optMillis(s.AuthTime),
		StepUpTime:   optMillis(s.StepUpTime),
		TokenHash:    s.TokenHash.Reveal(),
		AuthMethod:   string(s.AuthMethod),
		UserAgent:    s.UserAgent,
		Label:        s.Label,
		LastIP:       s.LastIP,
		UserID:       s.UserID,
		IdleCap:      int64(s.IdleCap),
		AbsoluteCap:  int64(s.AbsoluteCap),
		MultiFactor:  s.MultiFactor,
	}
}

func (r *sessionRow) session(id string) *access.Session {
	return &access.Session{
		CreatedAt:    r.CreatedAt.Time(),
		LastActivity: r.LastActivity.Time(),
		AuthTime:     optTime(r.AuthTime),
		StepUpTime:   optTime(r.StepUpTime),
		ID:           id,
		TokenHash:    hashOf(r.TokenHash),
		AuthMethod:   access.Method(r.AuthMethod),
		UserAgent:    r.UserAgent,
		Label:        r.Label,
		LastIP:       r.LastIP,
		UserID:       r.UserID,
		IdleCap:      time.Duration(r.IdleCap),
		AbsoluteCap:  time.Duration(r.AbsoluteCap),
		MultiFactor:  r.MultiFactor,
	}
}

// passkeyRow keeps Discoverable, a *bool in the record, as a value and a
// presence flag.
type passkeyRow struct {
	Name            string       `json:"name,omitempty"`
	Attachment      string       `json:"attachment,omitempty"`
	RPID            string       `json:"rp_id,omitempty"`
	Transport       string       `json:"transport,omitempty"`
	AAGUID          []byte       `json:"aaguid,omitempty"`
	CredentialID    []byte       `json:"credential_id,omitempty"`
	PublicKey       []byte       `json:"public_key,omitempty"`
	LastUsedAt      store.Millis `json:"last_used_at"`
	CreatedAt       store.Millis `json:"created_at"`
	UserID          int64        `json:"user_id"`
	SignCount       uint32       `json:"sign_count,omitempty"`
	RawFlags        uint8        `json:"raw_flags,omitempty"`
	DiscoverableSet bool         `json:"discoverable_set,omitempty"`
	Discoverable    bool         `json:"discoverable,omitempty"`
	BackupEligible  bool         `json:"backup_eligible,omitempty"`
	BackupState     bool         `json:"backup_state,omitempty"`
	UserPresent     bool         `json:"user_present,omitempty"`
	UserVerified    bool         `json:"user_verified,omitempty"`
	CloneWarning    bool         `json:"clone_warning,omitempty"`
}

func (r *passkeyRow) Canonicalize() {
	r.CredentialID = nilIfEmpty(r.CredentialID)
	r.PublicKey = nilIfEmpty(r.PublicKey)
	r.AAGUID = nilIfEmpty(r.AAGUID)
	if !r.DiscoverableSet {
		r.Discoverable = false
	}
}

func passkeyRowOf(p *access.PasskeyCredential) passkeyRow {
	row := passkeyRow{
		CreatedAt:      millis(p.CreatedAt),
		LastUsedAt:     millis(p.LastUsedAt),
		RPID:           p.RPID,
		Transport:      p.Transport,
		Name:           p.Name,
		Attachment:     string(p.Attachment),
		CredentialID:   slices.Clone(p.CredentialID),
		PublicKey:      slices.Clone(p.PublicKey),
		AAGUID:         slices.Clone(p.AAGUID),
		UserID:         p.UserID,
		SignCount:      p.SignCount,
		RawFlags:       p.RawFlags,
		BackupEligible: p.BackupEligible,
		BackupState:    p.BackupState,
		UserPresent:    p.UserPresent,
		UserVerified:   p.UserVerified,
		CloneWarning:   p.CloneWarning,
	}
	if p.Discoverable != nil {
		row.DiscoverableSet, row.Discoverable = true, *p.Discoverable
	}
	return row
}

func (r *passkeyRow) passkey(id uint64) access.PasskeyCredential {
	p := access.PasskeyCredential{
		CreatedAt:      r.CreatedAt.Time(),
		LastUsedAt:     r.LastUsedAt.Time(),
		RPID:           r.RPID,
		Transport:      r.Transport,
		Name:           r.Name,
		Attachment:     access.AuthenticatorAttachment(r.Attachment),
		CredentialID:   slices.Clone(r.CredentialID),
		PublicKey:      slices.Clone(r.PublicKey),
		AAGUID:         slices.Clone(r.AAGUID),
		ID:             int64(id), //nolint:gosec // ids stay below 2^53 (newID)
		UserID:         r.UserID,
		SignCount:      r.SignCount,
		RawFlags:       r.RawFlags,
		BackupEligible: r.BackupEligible,
		BackupState:    r.BackupState,
		UserPresent:    r.UserPresent,
		UserVerified:   r.UserVerified,
		CloneWarning:   r.CloneWarning,
	}
	if r.DiscoverableSet {
		p.Discoverable = new(r.Discoverable)
	}
	return p
}

type keyRow struct {
	KeyHash       string         `json:"key_hash"`
	PreviousHash  string         `json:"previous_hash,omitempty"`
	KeyPrefix     string         `json:"key_prefix,omitempty"`
	KeySuffix     string         `json:"key_suffix,omitempty"`
	Label         string         `json:"label,omitempty"`
	Scopes        []item[string] `json:"scopes,omitempty"`
	Lineage       []item[int64]  `json:"lineage,omitempty"`
	CreatedAt     store.Millis   `json:"created_at"`
	ExpiresAt     store.Millis   `json:"expires_at"`
	LastUsedAt    store.Millis   `json:"last_used_at"`
	PreviousUntil store.Millis   `json:"previous_until,omitempty"`
	UserID        int64          `json:"user_id"`
}

func (r *keyRow) Canonicalize() {
	r.Scopes = sortItems(r.Scopes)
	r.Lineage = sortItems(r.Lineage)
}

func keyRowOf(k *access.Key) keyRow {
	return keyRow{
		CreatedAt:     millis(k.CreatedAt),
		ExpiresAt:     millis(k.ExpiresAt),
		LastUsedAt:    millis(k.LastUsedAt),
		PreviousUntil: optMillis(k.PreviousUntil),
		KeyHash:       k.KeyHash.Reveal(),
		PreviousHash:  k.PreviousHash.Reveal(),
		KeyPrefix:     k.KeyPrefix,
		KeySuffix:     k.KeySuffix,
		Label:         k.Label,
		Scopes:        itemsOf(k.Scopes),
		Lineage:       itemsOf(k.LineageIDs),
		UserID:        k.UserID,
	}
}

func (r *keyRow) key(id uint64) access.Key {
	return access.Key{
		CreatedAt:     r.CreatedAt.Time(),
		ExpiresAt:     r.ExpiresAt.Time(),
		LastUsedAt:    r.LastUsedAt.Time(),
		PreviousUntil: optTime(r.PreviousUntil),
		KeyHash:       hashOf(r.KeyHash),
		PreviousHash:  hashOf(r.PreviousHash),
		KeyPrefix:     r.KeyPrefix,
		KeySuffix:     r.KeySuffix,
		Label:         r.Label,
		Scopes:        valuesOf(r.Scopes),
		LineageIDs:    valuesOf(r.Lineage),
		ID:            int64(id), //nolint:gosec // ids stay below 2^53 (newID)
		UserID:        r.UserID,
	}
}

type attributionRow struct {
	Action     string        `json:"action,omitempty"`
	KeyLineage []item[int64] `json:"key_lineage,omitempty"`
	At         store.Millis  `json:"at"`
	UserID     int64         `json:"user_id"`
}

func (r *attributionRow) Canonicalize() { r.KeyLineage = sortItems(r.KeyLineage) }

func attributionRowOf(a *access.KeyAttribution) attributionRow {
	return attributionRow{At: millis(a.At), Action: string(a.Action), KeyLineage: itemsOf(a.KeyLineage), UserID: a.UserID}
}

func (r *attributionRow) attribution(id uint64) access.KeyAttribution {
	return access.KeyAttribution{
		At:         r.At.Time(),
		Action:     access.AttributionAction(r.Action),
		KeyLineage: valuesOf(r.KeyLineage),
		ID:         int64(id), //nolint:gosec // ids stay below 2^53 (newID)
		UserID:     r.UserID,
	}
}

// tokenRow is keyed by the token's hash text, so the row holds no hash.
type tokenRow struct {
	Purpose     string       `json:"purpose,omitempty"`
	Role        string       `json:"role,omitempty"`
	Username    string       `json:"username,omitempty"`
	CreatedAt   store.Millis `json:"created_at"`
	ExpiresAt   store.Millis `json:"expires_at"`
	IssuedByKey int64        `json:"issued_by_key,omitempty"`
}

func (*tokenRow) Canonicalize() {}

func tokenRowOf(t *access.OneTimeToken) tokenRow {
	return tokenRow{
		CreatedAt: millis(t.CreatedAt), ExpiresAt: millis(t.ExpiresAt), Purpose: string(t.Purpose),
		Role: string(t.Role), Username: t.Username, IssuedByKey: t.IssuedByKey,
	}
}

func (r *tokenRow) token(hash []byte) access.OneTimeToken {
	return access.OneTimeToken{
		CreatedAt: r.CreatedAt.Time(), ExpiresAt: r.ExpiresAt.Time(), Hash: hashOf(string(hash)),
		Purpose: access.TokenPurpose(r.Purpose), Role: access.Role(r.Role), Username: r.Username,
		IssuedByKey: r.IssuedByKey,
	}
}

// failureRow is keyed by its account.FailureRef, so the row holds the count.
type failureRow struct {
	LockedAt   store.Millis `json:"locked_at"`
	Count      int          `json:"count,omitempty"`
	Locked     bool         `json:"locked,omitempty"`
	Unreported bool         `json:"unreported,omitempty"`
}

func (*failureRow) Canonicalize() {}

func failureRowOf(f *account.FailureCount) failureRow {
	return failureRow{LockedAt: millis(f.LockedAt), Count: f.Count, Locked: f.Locked, Unreported: f.Unreported}
}

func (r *failureRow) failure(ref account.FailureRef) account.FailureCount {
	return account.FailureCount{LockedAt: r.LockedAt.Time(), FailureRef: ref, Count: r.Count, Locked: r.Locked, Unreported: r.Unreported}
}

// secretsRow holds no key that opens anything without the key file: the
// failure key sealed at rest by its Sealer, and the generation the device
// key is derived under.
type secretsRow struct {
	FailureKey       string `json:"failure_key,omitempty"`
	DeviceGeneration string `json:"device_generation,omitempty"`
}

func (*secretsRow) Canonicalize() {}

// totpRow, recoveryCodeRow and tempPasswordRow are keyed by their user's id,
// so no row holds it.
type totpRow struct {
	Sealed    string       `json:"sealed"`
	CreatedAt store.Millis `json:"created_at"`
	LastStep  int64        `json:"last_step,omitempty"`
}

func (*totpRow) Canonicalize() {}

func totpRowOf(t *access.TOTP) totpRow {
	return totpRow{Sealed: t.Sealed, CreatedAt: millis(t.CreatedAt), LastStep: t.LastStep}
}

func (r *totpRow) totp(userID uint64) access.TOTP {
	return access.TOTP{CreatedAt: r.CreatedAt.Time(), Sealed: r.Sealed, UserID: int64(userID), LastStep: r.LastStep} //nolint:gosec // ids stay below 2^53 (newID)
}

type recoveryCodeRow struct {
	Hash      string       `json:"hash"`
	CreatedAt store.Millis `json:"created_at"`
}

func (*recoveryCodeRow) Canonicalize() {}

func recoveryCodeRowOf(c *access.RecoveryCode) recoveryCodeRow {
	return recoveryCodeRow{Hash: c.Hash.Reveal(), CreatedAt: millis(c.CreatedAt)}
}

func (r *recoveryCodeRow) code(userID uint64) access.RecoveryCode {
	return access.RecoveryCode{CreatedAt: r.CreatedAt.Time(), Hash: hashOf(r.Hash), UserID: int64(userID)} //nolint:gosec // ids stay below 2^53 (newID)
}

type tempPasswordRow struct {
	Hash      string       `json:"hash"`
	CreatedAt store.Millis `json:"created_at"`
	ExpiresAt store.Millis `json:"expires_at"`
	Dormant   bool         `json:"dormant,omitempty"`
}

func (*tempPasswordRow) Canonicalize() {}

func tempPasswordRowOf(p *access.TemporaryPassword) tempPasswordRow {
	return tempPasswordRow{
		Hash: p.Hash.Reveal(), CreatedAt: millis(p.CreatedAt), ExpiresAt: millis(p.ExpiresAt),
		Dormant: p.Dormant,
	}
}

func (r *tempPasswordRow) password(userID uint64) access.TemporaryPassword {
	return access.TemporaryPassword{
		CreatedAt: r.CreatedAt.Time(), ExpiresAt: r.ExpiresAt.Time(), Hash: hashOf(r.Hash),
		UserID: int64(userID), Dormant: r.Dormant, //nolint:gosec // ids stay below 2^53 (newID)
	}
}

// ssoModeRow is the one stored SSO mode; the row's presence is the set bit
// (store rule 26), so Mode carries no omitempty.
type ssoModeRow struct {
	Mode int `json:"mode"`
}

func (*ssoModeRow) Canonicalize() {}
