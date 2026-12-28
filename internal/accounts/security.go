package accounts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/cplieger/access"
	"github.com/cplieger/access/account"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/seadex-scout/internal/settings"
	store "github.com/cplieger/seadex-scout/internal/boltstore"
)

// ErrLastMethod matches a Security save refused because the owner would
// keep no working sign-in method; the error is a *LastMethodError.
var ErrLastMethod = errors.New("accounts: the save would leave no working sign-in method")

// ErrRPIDMoves matches a Security save refused because it would end the
// owner's passkeys and was not confirmed; the error is an *RPIDMoveError.
var ErrRPIDMoves = errors.New("accounts: the save moves the passkeys' relying party")

// The Security fields a working-method refusal names, in the order a save
// changing several names them.
const (
	FieldOIDC      = "oidc"
	FieldPublicURL = "public_url"
)

// LastMethodError names the field whose change removed the owner's last
// working sign-in method.
type LastMethodError struct{ Field string }

func (e *LastMethodError) Error() string {
	return "accounts: changing " + e.Field + " would leave no working sign-in method"
}

// Is reports ErrLastMethod.
func (*LastMethodError) Is(target error) bool { return target == ErrLastMethod }

// RPIDMoveError is the passkeys a save would end: those registered under
// From, which stop working at To, or, with To empty, because passkeys turn
// off for the reason Off.
type RPIDMoveError struct {
	From, To, Off string
	Passkeys      int
}

func (e *RPIDMoveError) Error() string {
	return fmt.Sprintf("accounts: %d passkeys registered for %s stop working", e.Passkeys, e.From)
}

// Is reports ErrRPIDMoves.
func (*RPIDMoveError) Is(target error) bool { return target == ErrRPIDMoves }

// SecuritySave is one Security save's candidate: what the validated part
// publishes once its commit succeeds. It is built before the commit and
// never changes.
type SecuritySave struct {
	pub  *published
	part settings.Security
}

// PrepareSecurity builds what part publishes over prior, the stored part,
// for by. A refused public URL or multi-factor claim is a
// *settings.InvalidError on its field; other refused rules are
// CheckRules' *account.RulesError; turning the second factor on answers
// CheckSecondFactorReady's error. An API key skips both checks, so the key
// guard answers its save. It reads the store, so it runs before the save's
// transaction opens.
func (a *Auth) PrepareSecurity(ctx context.Context, part, prior *settings.Security, by access.Principal) (*SecuritySave, error) { //nolint:gocritic // hugeParam: the Principal Authenticate returned
	key := by.IsAPIKey()
	if !key && turnsSecondFactorOn(prior, part) {
		c := account.Client{Secure: by.Secure}
		if err := a.svc.CheckSecondFactorReady(ctx, c, by); err != nil {
			return nil, err
		}
	}
	pub, err := a.publish(part)
	if err != nil {
		a.log.Warn("a Security save's public URL gives no relying party", "error", err)
		return nil, &settings.InvalidError{Part: settings.PartSecurity, Fields: []settings.FieldError{{
			Path: "public_url", Code: settings.CodeInvalidURL, Message: "Passkeys cannot use this address",
		}}}
	}
	if key {
		return &SecuritySave{pub: pub, part: *part}, nil
	}
	if err := a.svc.CheckRules(ctx, pub.rules); err != nil {
		return nil, multiFactorRefusal(err, &part.OIDC)
	}
	return &SecuritySave{pub: pub, part: *part}, nil
}

// The Security fields Rules.OIDCMultiFactor's refusals name.
const (
	fieldMultiFactorClaim  = "oidc.multi_factor_claim"
	fieldMultiFactorValues = "oidc.multi_factor_values"
)

// multiFactorRefusal is err, CheckRules' refusal of the rules oidc
// publishes, as a *settings.InvalidError when it names
// Rules.OIDCMultiFactor, on the field oidc's shape leaves wrong: the claim
// is required for values with none and while a second factor is required,
// the values for a claim with none, and any other claim than amr or acr is
// invalid. Any other error comes back as given.
func multiFactorRefusal(err error, oidc *settings.OIDC) error {
	re, ok := errors.AsType[*account.RulesError](err)
	if !ok || re.Field != "OIDCMultiFactor" {
		return err
	}
	f := settings.FieldError{Path: fieldMultiFactorClaim, Code: settings.CodeRequired}
	switch {
	case oidc.MultiFactorClaim == "" && len(oidc.MultiFactorValues) > 0:
		f.Message = "Name the claim these values belong to"
	case oidc.MultiFactorClaim == "":
		f.Message = "Name the provider's multi-factor claim while a second factor is required"
	case len(oidc.MultiFactorValues) == 0:
		f.Path, f.Message = fieldMultiFactorValues, "Name the values the provider gives a multi-factor sign-in"
	default:
		f.Code, f.Message = settings.CodeInvalid, "Single sign-on's multi-factor claim is amr or acr, with the values the provider gives a multi-factor sign-in"
	}
	return &settings.InvalidError{Part: settings.PartSecurity, Fields: []settings.FieldError{f}}
}

// CheckSecurity is the save's check in its own transaction tx, after s's
// row is written and before the commit: the working-method rule over the
// owner's credentials as tx reads them, then the RP-move check against
// prior, the part as stored before the write. owner is the saving
// principal's user, 0 for none: a save by no user strands no one.
func (a *Auth) CheckSecurity(ctx context.Context, tx *store.Tx, owner int64, prior *settings.Security, s *SecuritySave, confirmRPMove bool) error {
	from := rpIDOf(prior.PublicURL)
	view := a.store.TxFor(tx)
	if field := shrinking(prior, &s.part, from, s.pub.rp.id()); field != "" {
		avail, err := a.svc.UsableMethods(ctx, view, owner, account.MethodState{
			Rules: s.pub.rules, RPID: s.pub.rp.id(), OIDCIssuer: issuerOf(&s.part),
		})
		switch {
		case errors.Is(err, account.ErrNotFound):
			return nil
		case err != nil:
			return err
		case !avail.HasPassword && avail.PasskeyCount == 0 && (!avail.OIDCEnabled || !avail.OIDCLinked):
			return &LastMethodError{Field: field}
		}
	}
	if from == "" || from == s.pub.rp.id() || confirmRPMove {
		return nil
	}
	return rpMoveFree(ctx, view, owner, from, s)
}

// rpMoveFree refuses with an *RPIDMoveError while owner holds a passkey
// registered for from, the relying party ID s moves the app away from.
func rpMoveFree(ctx context.Context, tx account.Tx, owner int64, from string, s *SecuritySave) error {
	passkeys, err := tx.PasskeysByUserID(ctx, owner)
	if err != nil {
		return err
	}
	n := 0
	for i := range passkeys {
		if passkeys[i].RPID == from {
			n++
		}
	}
	if n == 0 {
		return nil
	}
	return &RPIDMoveError{From: from, To: s.pub.rp.id(), Off: s.pub.rp.off, Passkeys: n}
}

func turnsSecondFactorOn(prior, next *settings.Security) bool {
	return prior.SecondFactorOff && !next.SecondFactorOff
}

// shrinking is the first field of next that can take a working method away
// from prior: OIDC turned off or its issuer changed, or a public URL whose
// relying party ID differs; "" for a save that takes none away.
func shrinking(prior, next *settings.Security, fromRP, toRP string) string {
	switch {
	case prior.OIDC.Enabled && issuerOf(next) != prior.OIDC.Issuer:
		return FieldOIDC
	case fromRP != toRP:
		return FieldPublicURL
	}
	return ""
}

// The security log kinds of a Security save, one entry per changed field.
const (
	kindPublicURL     = "seadexscout.public_url_changed"
	kindOIDCProvider  = "seadexscout.oidc_provider_changed"
	kindSecondFactor  = "seadexscout.second_factor_changed"
	kindSessionLimits = "seadexscout.session_limits_changed"
)

// securityKinds is every kind securityEntries appends; the wire's
// SecurityLogKind enum must hold each without its prefix.
var securityKinds = []account.EventKind{kindPublicURL, kindOIDCProvider, kindSecondFactor, kindSessionLimits}

// SecurityKinds is every security log kind a Security save appends; the
// census and the security-log tests read it.
func SecurityKinds() []account.EventKind { return slices.Clone(securityKinds) }

// LogSecurity appends to the security log, in the save's own transaction
// tx and after CheckSecurity passed, one entry naming actor per security
// field s changes from prior, the part as stored before the write. Its
// error is the save's: the save returns it from its callback, so nothing
// commits without its entries.
func (a *Auth) LogSecurity(ctx context.Context, tx *store.Tx, actor *account.Actor, prior *settings.Security, s *SecuritySave) error {
	entries := securityEntries(prior, &s.part)
	view := a.store.TxFor(tx)
	for i := range entries {
		entries[i].Actor = *actor
		if _, err := a.svc.AppendLog(ctx, view, entries[i]); err != nil {
			return err
		}
	}
	return nil
}

func securityEntries(prior, next *settings.Security) []account.AppEntry {
	var out []account.AppEntry
	if prior.PublicURL != next.PublicURL {
		out = append(out, account.AppEntry{Kind: kindPublicURL, Detail: logDetail("", prior.PublicURL, next.PublicURL)})
	}
	if word := oidcChange(&prior.OIDC, &next.OIDC); word != "" {
		out = append(out, account.AppEntry{Kind: kindOIDCProvider, Detail: logDetail(word+": ", issuerOf(prior), issuerOf(next))})
	}
	if prior.SecondFactorOff != next.SecondFactorOff {
		out = append(out, account.AppEntry{Kind: kindSecondFactor, Detail: secondFactorWord(prior) + " -> " + secondFactorWord(next)})
	}
	if prior.SessionIdleMinutes != next.SessionIdleMinutes || prior.SessionAbsoluteMinutes != next.SessionAbsoluteMinutes {
		out = append(out, account.AppEntry{Kind: kindSessionLimits, Detail: fmt.Sprintf("idle %d -> %d minutes, absolute %d -> %d minutes",
			prior.SessionIdleMinutes, next.SessionIdleMinutes, prior.SessionAbsoluteMinutes, next.SessionAbsoluteMinutes)})
	}
	return out
}

func secondFactorWord(sec *settings.Security) string {
	if sec.SecondFactorOff {
		return "off"
	}
	return "required"
}

// oidcChange is how next's provider differs from prior's: "set", "removed",
// "changed" for an issuer, client id, label or multi-factor evidence edit,
// or "" for none.
func oidcChange(prior, next *settings.OIDC) string {
	switch {
	case !prior.Enabled && next.Enabled:
		return "set"
	case prior.Enabled && !next.Enabled:
		return "removed"
	case next.Enabled && (prior.Issuer != next.Issuer || prior.ClientID != next.ClientID || prior.Label != next.Label ||
		prior.MultiFactorClaim != next.MultiFactorClaim || !slices.Equal(prior.MultiFactorValues, next.MultiFactorValues)):
		return "changed"
	}
	return ""
}

// logValueMax bounds each value in a security log detail, so a detail
// stays within the 256 bytes AppendLog takes: 2 × 120, the arrow and the
// longest OIDC prefix make 253.
const logValueMax = 120

// logDetail is a security log entry's detail: prefix, then before and
// after, each quoted to printable ASCII and cut to logValueMax bytes, the
// cut ending in "...".
func logDetail(prefix, before, after string) string {
	return prefix + logValue(before) + " -> " + logValue(after)
}

func logValue(v string) string {
	q := strconv.QuoteToASCII(v)
	if len(q) > logValueMax {
		q = q[:logValueMax-3] + "..."
	}
	return q
}

// PublishSecurity makes s what every later operation reads: the rules, the
// relying party and the session timeouts in one swap, and, when the OIDC
// spec or its client secret changed, that spec with no provider and no
// refusal yet, waking the builder. The save calls it from its after-commit
// only, so nothing published describes a rolled-back write.
func (a *Auth) PublishSecurity(s *SecuritySave, clientSecret masked.Secret) {
	a.security.Store(s.pub)
	if next := stateOf(&s.part, clientSecret); next.spec != a.oidc.Load().spec {
		a.oidc.Store(next)
		a.builder.signal()
	}
}

// rpIDOf is the relying party ID publicURL gives, "" while passkeys are off
// or the URL is no origin.
func rpIDOf(publicURL string) string {
	cfg, off, err := rpConfig(publicURL)
	if err != nil || off != "" {
		return ""
	}
	return cfg.ID
}

// usableMethod reports whether sec, as a transaction read it, lets m sign
// in under the published relying party and OIDC spec.
func (a *Auth) usableMethod(sec *settings.Security, m access.Method) bool {
	switch m {
	case access.MethodPassword:
		return true
	case access.MethodPasskey:
		id := rpIDOf(sec.PublicURL)
		return id != "" && id == a.security.Load().rp.id()
	case access.MethodOIDC:
		return sec.OIDC.Enabled && sec.OIDC.Issuer == a.oidc.Load().spec.issuer
	default:
	}
	return false
}
