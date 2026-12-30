package healthstate

import (
	"cmp"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
)

// CodeAccountsUnavailable is the people's file that cannot be read.
const CodeAccountsUnavailable = "accounts_unavailable"

// AccessCodes are what can be wrong with how people and programs reach the
// app: httpserver's codes, but for those of a certificate from outside, which
// nobody can choose yet, and the people's file.
func AccessCodes() health.Codes {
	codes := slices.DeleteFunc(httpserver.ConditionCodes(), func(c health.Code) bool { return strings.HasPrefix(c.Name, "tls_files_") })
	return append(codes, health.Code{
		Name: CodeAccountsUnavailable, Level: health.LevelProblem,
		Meaning: "The accounts cannot be read or are damaged, or their key file is not the right one, so nobody can sign in and API keys do not work. The checks and the feed go on.",
	})
}

// AccessFacts are the access component's facts, all held in memory. Certs is
// nil while no certificate is open.
type AccessFacts struct {
	Certs *httpserver.CertFacts
	// AccountsSince is when the people's file was found unreadable or damaged,
	// zero for a sound one.
	AccountsSince time.Time
	Names         httpserver.AuthorityRefusals
	Proxies       httpserver.ProxyRefusals
}

// Conditions are what is wrong at these facts, in AccessCodes' levels. A
// refused entry is named by its position, never by its text.
func (f *AccessFacts) Conditions() []health.Condition {
	var out []health.Condition
	codes := AccessCodes()
	add := func(code, id string, since time.Time) *health.Condition {
		at := slices.IndexFunc(codes, func(c health.Code) bool { return c.Name == code })
		out = append(out, health.Condition{Code: code, ID: id, Since: since.UTC().Truncate(time.Second), Level: codes[at].Level})
		return &out[len(out)-1]
	}
	if !f.AccountsSince.IsZero() {
		add(CodeAccountsUnavailable, "", f.AccountsSince)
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

// Access is the access component's rule: the first problem, else the first
// warning.
func Access(conditions []health.Condition) Verdict {
	if len(conditions) == 0 {
		return Verdict{State: OK}
	}
	state := Degraded
	if conditions[0].Level == health.LevelProblem {
		state = Failing
	}
	return Verdict{State: state, Reason: conditions[0].Code}
}
