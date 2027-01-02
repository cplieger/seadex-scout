package healthstate

import (
	"cmp"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
)

// CodeAccountsUnavailable is the people's file that cannot be read.
const CodeAccountsUnavailable = "accounts_unavailable"

// AccessCodes are what can be wrong with how people and programs reach the
// app: httpserver's codes and those of the sign-in, but for those of a certificate from
// outside, which nobody can choose yet, and of a login service, which the app does not have,
// the key file and the people's file.
func AccessCodes() health.Codes {
	codes := slices.DeleteFunc(slices.Concat(httpserver.ConditionCodes(), accesswire.ConditionCodes()), func(c health.Code) bool {
		return strings.HasPrefix(c.Name, "tls_files_") || strings.HasPrefix(c.Name, "login_service_")
	})
	return append(codes, health.KeyFileMissing(), health.KeyFileForeign(), health.KeyFileOlder(), health.KeyFileUnusable(), health.KeyFileGone(), health.DataReachWide(), health.Code{
		Name: CodeAccountsUnavailable, Level: health.LevelProblem,
		Meaning: "The accounts are gone, cannot be read or are damaged, or no key file could be made for them, so nobody can sign in and API keys do not work. The checks and the feed go on. The log says what helps.",
	})
}

// AccessFacts are the access component's facts, all held in memory. Certs is
// nil while no certificate is open.
type AccessFacts struct {
	Certs *httpserver.CertFacts
	// AccountsSince is when the people's file was found gone, unreadable or damaged,
	// zero for a sound one.
	AccountsSince time.Time
	Names         httpserver.AuthorityRefusals
	Proxies       httpserver.ProxyRefusals
	// SignIn is what the sign-in says of itself.
	SignIn []health.Condition
}

// Conditions are what is wrong at these facts, in AccessCodes' levels. A
// refused entry is named by its position, never by its text.
func (f *AccessFacts) Conditions() []health.Condition {
	out := slices.Clone(f.SignIn)
	codes := AccessCodes()
	add := func(code, id string, since time.Time) *health.Condition {
		at := slices.IndexFunc(codes, func(c health.Code) bool { return c.Name == code })
		out = append(out, health.Condition{Code: code, ID: id, Since: since.UTC().Truncate(time.Second), Level: codes[at].Level})
		return &out[len(out)-1]
	}
	if !f.AccountsSince.IsZero() {
		add(CodeAccountsUnavailable, "", f.AccountsSince).Unhealthy = true
	}
	if c := f.Certs; c != nil {
		if !c.RootFinalWindowSince.IsZero() {
			root := add("tls_root_expiring", "", c.RootFinalWindowSince)
			root.Facts.SetInstant("not_after_at", c.RootNotAfter)
			root.Facts.SetText("root_fingerprint", health.Text(hex.EncodeToString(c.RootFingerprint[:])))
		}
		for code, since := range map[string]time.Time{
			"tls_reissue_failed": c.ReissueFailedSince, "tls_leaf_file_unwritten": c.LeafFileUnwrittenSince,
			"tls_candidate_root_invalid": c.CandidateInvalidSince,
		} {
			if !since.IsZero() {
				add(code, "", since)
			}
		}
	}
	for _, at := range f.Proxies.Positions {
		add("trusted_proxies_refused", strconv.Itoa(at), f.Proxies.RefusedSince)
	}
	if f.Proxies.RoutesUnreadable {
		add("trusted_proxies_unverifiable", "", f.Proxies.UnreadableSince)
	}
	for _, at := range f.Names.Aliases {
		add("host_list_refused", "alias."+strconv.Itoa(at), f.Names.Since)
	}
	slices.SortStableFunc(out, func(a, b health.Condition) int {
		return cmp.Or(cmp.Compare(rankOf(a.Level), rankOf(b.Level)), strings.Compare(a.Code, b.Code))
	})
	return out
}

func rankOf(l health.Level) int {
	if l == health.LevelProblem {
		return 0
	}
	return 1
}

// Worst is the rule of a component that is a list of conditions: its first problem, else its
// first warning.
func Worst(all []health.Condition) Verdict {
	if i := slices.IndexFunc(all, func(c health.Condition) bool { return c.Level == health.LevelProblem }); i >= 0 {
		return Verdict{State: Failing, Reason: all[i].Code}
	}
	if len(all) > 0 {
		return Verdict{State: Degraded, Reason: all[0].Code}
	}
	return Verdict{State: OK}
}
