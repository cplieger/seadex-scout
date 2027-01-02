package healthstate

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/access/accesswire"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/httpserver/v3"
)

// CodeAccountsUnavailable is the people's file that cannot be read.
const CodeAccountsUnavailable = "accounts_unavailable"

// AccessCodes are what can be wrong with how people and programs reach the
// app: httpserver's codes and those of the sign-in, but for those of a login service, which the
// app does not have, the key file and the people's file.
func AccessCodes() health.Codes {
	codes := slices.DeleteFunc(slices.Concat(httpserver.ConditionCodes(), accesswire.ConditionCodes()), func(c health.Code) bool {
		return strings.HasPrefix(c.Name, "login_service_")
	})
	return append(codes, health.KeyFileMissing(), health.KeyFileForeign(), health.KeyFileOlder(), health.KeyFileUnusable(), health.KeyFileGone(), health.DataReachWide(), health.Code{
		Name: CodeAccountsUnavailable, Level: health.LevelProblem,
		Meaning: "The accounts are gone, cannot be read or are damaged, or no key file could be made for them, so nobody can sign in and API keys do not work. The checks and the feed go on, by the IP address alone after a restart. The log says what helps.",
	})
}

// AccessConditions are all, and that nobody can sign in since accounts, zero for never: the
// problems first, then by their codes. A refused entry is named by its position, never by its text.
func AccessConditions(accounts time.Time, all []health.Condition) []health.Condition {
	if !accounts.IsZero() {
		all = append(all, health.Condition{Code: CodeAccountsUnavailable, Since: accounts.UTC().Truncate(time.Second), Level: health.LevelProblem, Unhealthy: true})
	}
	slices.SortStableFunc(all, func(a, b health.Condition) int {
		return cmp.Or(cmp.Compare(rankOf(a.Level), rankOf(b.Level)), strings.Compare(a.Code, b.Code))
	})
	return all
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
