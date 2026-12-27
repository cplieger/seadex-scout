package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"time"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
)

// goldenAccounts are one record of each kind the accounts tables hold,
// every field set: a hash in each hashed field and Enabled=false among them.
type goldenAccounts struct {
	user        access.User
	session     access.Session
	passkey     access.PasskeyCredential
	key         access.Key
	token       access.OneTimeToken
	attribution access.KeyAttribution
	failure     account.FailureCount
}

// writeAccountsFixture writes the golden records through s and returns them
// as s's reads must give them back.
func writeAccountsFixture(ctx context.Context, s *accounts.Store) (goldenAccounts, error) {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	var g goldenAccounts
	g.user = access.User{
		CreatedAt: at, UpdatedAt: at.Add(time.Second), Username: "owner", Email: "owner@example.org", DisplayName: "Owner",
		PasswordHash: access.NewHash("$argon2id$golden"), Role: access.RoleAdmin,
		OIDC:           access.OIDCIdentity{Issuer: "https://idp.example.org", Subject: "subject-1"},
		WebAuthnHandle: []byte("golden-handle"), Enabled: false,
	}
	if err := s.CreateInitialUser(ctx, &g.user); err != nil {
		return g, err
	}
	g.key = access.Key{
		CreatedAt: at, ExpiresAt: at.Add(24 * time.Hour), KeyHash: access.NewHash("golden-key-hash"),
		KeyPrefix: "sxk_", KeySuffix: "a1b2", Label: "script", Scopes: []string{"read", "operate"}, UserID: g.user.ID,
	}
	if err := s.CreateAPIKey(ctx, &g.key); err != nil {
		return g, err
	}
	if err := s.TouchAPIKey(ctx, g.key.ID, g.key.KeyHash, at.Add(time.Hour)); err != nil {
		return g, err
	}
	g.key.LastUsedAt = at.Add(time.Hour)
	g.session = access.Session{
		CreatedAt: at, LastActivity: at.Add(time.Minute), AuthTime: at, ID: "00112233445566778899aabbccddeeff",
		TokenHash: access.NewHash("golden-session-hash"), AuthMethod: access.MethodPasskey,
		UserAgent: "golden agent", Label: "laptop", LastIP: "192.0.2.1", UserID: g.user.ID,
		IdleCap: time.Hour, AbsoluteCap: 2 * time.Hour, StepUpTime: at.Add(time.Minute), MultiFactor: true,
	}
	if err := s.CreateSession(ctx, &g.session); err != nil {
		return g, err
	}
	g.passkey = access.PasskeyCredential{
		CreatedAt: at, LastUsedAt: at.Add(time.Minute), Discoverable: new(true),
		RPID: "scout.example.org", Transport: "internal", Name: "phone", Attachment: access.AttachmentPlatform,
		CredentialID: []byte("golden-credential"), PublicKey: []byte{1, 2, 3}, AAGUID: make([]byte, 16),
		UserID: g.user.ID, SignCount: 7, RawFlags: 0x1D, BackupEligible: true, BackupState: true, UserPresent: true, UserVerified: true,
		CloneWarning: true,
	}
	if err := s.CreatePasskey(ctx, &g.passkey); err != nil {
		return g, err
	}
	g.token = access.OneTimeToken{
		CreatedAt: at, ExpiresAt: at.Add(time.Hour), Hash: access.NewHash("golden-token-hash"), Purpose: access.PurposeInvite,
		Role: access.RoleAdmin, Username: "invitee", IssuedByKey: g.key.ID,
	}
	if err := s.CreateOneTimeToken(ctx, g.token); err != nil {
		return g, err
	}
	g.attribution = access.KeyAttribution{At: at, Action: access.AttributionCreated, KeyLineage: g.key.LineageIDs, UserID: g.user.ID}
	if err := s.CreateKeyAttribution(ctx, &g.attribution); err != nil {
		return g, err
	}
	ref := account.FailureRef{Name: "a1b2c3", Method: access.MethodPassword, Trusted: true}
	g.failure = account.FailureCount{LockedAt: at, FailureRef: ref, Count: 5, Locked: true, Unreported: true}
	return g, s.PutAuthFailure(ctx, g.failure)
}

// goldenMethods are one record of each kind the account_methods tables
// hold, every field set, for the user userID.
type goldenMethods struct {
	totp     access.TOTP
	recovery access.RecoveryCode
	temp     access.TemporaryPassword
	mode     account.SSOMode
}

// writeMethodsFixture writes the golden account_methods records for userID
// through s.
func writeMethodsFixture(ctx context.Context, s *accounts.Store, userID int64) (goldenMethods, error) {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	g := goldenMethods{
		totp:     access.TOTP{CreatedAt: at, Sealed: "golden-sealed-totp", UserID: userID, LastStep: 31556926},
		recovery: access.RecoveryCode{CreatedAt: at, Hash: access.NewHash("golden-recovery-hash"), UserID: userID},
		temp: access.TemporaryPassword{
			CreatedAt: at, ExpiresAt: at.Add(time.Hour), Hash: access.NewHash("golden-temporary-hash"),
			UserID: userID, Dormant: true,
		},
		mode: account.SSOForLinked,
	}
	return g, errors.Join(
		s.SetTOTP(ctx, g.totp), s.SetRecoveryCode(ctx, g.recovery),
		s.SetTemporaryPassword(ctx, g.temp), s.SetSSOMode(ctx, g.mode),
	)
}

// readMethodsFixture reads w's records back through s and names the first
// field that differs, or "" when every one reads back as written.
func readMethodsFixture(ctx context.Context, s *accounts.Store, w *goldenMethods) (string, error) {
	totp, _, err := s.TOTPByUserID(ctx, w.totp.UserID)
	if err != nil {
		return "", err
	}
	recovery, _, err := s.RecoveryCodeByUserID(ctx, w.recovery.UserID)
	if err != nil {
		return "", err
	}
	temp, _, err := s.TemporaryPasswordByUserID(ctx, w.temp.UserID)
	if err != nil {
		return "", err
	}
	mode, set, err := s.SSOMode(ctx)
	if err != nil {
		return "", err
	}
	if mode != w.mode || !set {
		return fmt.Sprintf("SSOMode = %v, set %t; want %v, set", mode, set, w.mode), nil
	}
	for _, p := range []struct{ want, got any }{{&w.totp, &totp}, {&w.recovery, &recovery}, {&w.temp, &temp}} {
		want, got := reflect.ValueOf(p.want), reflect.ValueOf(p.got)
		if d := recordDiff(want.Elem(), got.Elem(), want.Elem().Type().Name()); d != "" {
			return d, nil
		}
	}
	return "", nil
}

// readAccountsFixture reads each of w's records back through s and names
// the first field that differs, or "" when every one reads back as written.
func readAccountsFixture(ctx context.Context, s *accounts.Store, w *goldenAccounts) (string, error) {
	user, _, err := s.UserByID(ctx, w.user.ID)
	if err != nil {
		return "", err
	}
	session, _, err := s.SessionByHash(ctx, w.session.TokenHash)
	if err != nil {
		return "", err
	}
	key, _, err := s.APIKeyByHash(ctx, w.key.KeyHash)
	if err != nil {
		return "", err
	}
	passkeys, err := s.PasskeysByUserID(ctx, w.user.ID)
	if err != nil {
		return "", err
	}
	token, _, err := s.OneTimeTokenByHash(ctx, w.token.Hash)
	if err != nil {
		return "", err
	}
	attributions, err := s.ListKeyAttributions(ctx)
	if err != nil {
		return "", err
	}
	failure, _, err := s.AuthFailure(ctx, w.failure.FailureRef)
	if err != nil {
		return "", err
	}
	if len(passkeys) != 1 || len(attributions) != 1 {
		return fmt.Sprintf("%d passkeys and %d attributions, want one each", len(passkeys), len(attributions)), nil
	}
	for _, p := range []struct{ want, got any }{
		{&w.user, user},
		{&w.session, session},
		{&w.key, key},
		{&w.passkey, &passkeys[0]},
		{&w.token, &token},
		{&w.attribution, &attributions[0]},
		{&w.failure, &failure},
	} {
		want, got := reflect.ValueOf(p.want), reflect.ValueOf(p.got)
		if got.IsNil() {
			return want.Elem().Type().Name() + " not found", nil
		}
		if d := recordDiff(want.Elem(), got.Elem(), want.Elem().Type().Name()); d != "" {
			return d, nil
		}
	}
	return "", nil
}

var (
	hashType = reflect.TypeFor[access.Hash]()
	timeType = reflect.TypeFor[time.Time]()
)

// recordDiff is the path of the first exported field where got differs from
// want; a hash compares by Equal and a time by instant.
func recordDiff(want, got reflect.Value, path string) string {
	switch want.Type() {
	case hashType:
		w, _ := reflect.TypeAssert[access.Hash](want)
		g, _ := reflect.TypeAssert[access.Hash](got)
		return diffAt(!w.Equal(g), path)
	case timeType:
		w, _ := reflect.TypeAssert[time.Time](want)
		g, _ := reflect.TypeAssert[time.Time](got)
		return diffAt(!w.Equal(g), path)
	}
	switch want.Kind() {
	case reflect.Struct:
		for i := range want.NumField() {
			if f := want.Type().Field(i); f.IsExported() {
				if d := recordDiff(want.Field(i), got.Field(i), path+"."+f.Name); d != "" {
					return d
				}
			}
		}
		return ""
	case reflect.Pointer:
		if want.IsNil() || got.IsNil() {
			return diffAt(want.IsNil() != got.IsNil(), path)
		}
		return recordDiff(want.Elem(), got.Elem(), path)
	case reflect.Slice:
		if want.Len() != got.Len() {
			return path
		}
		for i := range want.Len() {
			if d := recordDiff(want.Index(i), got.Index(i), fmt.Sprintf("%s[%d]", path, i)); d != "" {
				return d
			}
		}
		return ""
	default:
		return diffAt(!want.Equal(got), path)
	}
}

func diffAt(differs bool, path string) string {
	if differs {
		return path
	}
	return ""
}

// goldenLog is the security log fixture: the entries kept, oldest first,
// and each class's stats after one cap eviction.
type goldenLog struct {
	entries []account.LogEntry
	stats   []account.LogClassStats
}

// writeSecurityLogFixture appends, through s, an entry of each class and of
// each app kind, every field set across them, then evicts the oldest change
// entry by a cap prune so the change class's evicted is non-zero.
func writeSecurityLogFixture(ctx context.Context, s *accounts.Store) (goldenLog, error) {
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	evicted := account.LogEntry{At: at, Class: account.LogClassChange, Event: account.Event{At: at, Kind: account.EventPasswordSet, UserID: 1}}
	signedIn := account.LogEntry{
		At: at.Add(time.Second), IP: netip.MustParseAddr("192.0.2.7"), Class: account.LogClassSession,
		ActorLabel: "laptop", ActorUserAgent: "golden agent", ActorKeySuffix: "a1b2",
		Event: account.Event{
			At: at.Add(time.Second), Kind: account.EventSignedIn, Method: access.MethodPassword, Role: access.RoleAdmin,
			SessionIDs: []string{"s2", "s1"}, Actor: account.EventActor{SessionID: "s1", UserID: 1, KeyID: 2},
			UserID: 1, KeyID: 2, PasskeyID: 3, Trusted: true,
		},
	}
	g := goldenLog{entries: []account.LogEntry{signedIn}}
	for i, kind := range []account.EventKind{
		"seadexscout.public_url_changed", "seadexscout.oidc_provider_changed",
	} {
		when := at.Add(time.Duration(2+i) * time.Second)
		g.entries = append(g.entries, account.LogEntry{
			At: when, Class: account.LogClassChange, Detail: "golden detail " + string(kind),
			Event: account.Event{At: when, Kind: kind, Actor: account.EventActor{OutOfBand: "admin-socket"}},
		})
	}
	if err := s.AppendLog(ctx, &evicted); err != nil {
		return g, err
	}
	for i := range g.entries {
		if err := s.AppendLog(ctx, &g.entries[i]); err != nil {
			return g, err
		}
	}
	if _, err := s.PruneLog(ctx, account.LogPrune{Class: account.LogClassChange, Keep: 2, Limit: 10}); err != nil {
		return g, err
	}
	g.stats = []account.LogClassStats{
		{Class: account.LogClassChange, Count: 2, Evicted: 1},
		{Class: account.LogClassSession, Count: 1},
	}
	return g, nil
}

// readSecurityLogFixture reads w's entries and stats back through s and
// names the first field that differs, or "" when every one reads back as
// written.
func readSecurityLogFixture(ctx context.Context, s *accounts.Store, w *goldenLog) (string, error) {
	entries, err := s.ListLog(ctx, account.LogRange{Limit: 100})
	if err != nil {
		return "", err
	}
	stats, err := s.LogStats(ctx)
	if err != nil {
		return "", err
	}
	if d := recordDiff(reflect.ValueOf(w.entries), reflect.ValueOf(entries), "LogEntry"); d != "" {
		return d, nil
	}
	return recordDiff(reflect.ValueOf(w.stats), reflect.ValueOf(stats), "LogClassStats"), nil
}
