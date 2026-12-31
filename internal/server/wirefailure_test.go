package server

import (
	"testing"
	"time"

	"github.com/cplieger/seadex-scout/internal/arrtext"
	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func TestWireFailure(t *testing.T) {
	const sentinel = "pk-5e81d0"
	r := arrtext.New(sentinel)
	until := time.Date(2026, 12, 14, 14, 5, 0, 0, time.UTC)
	unsupported := arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported, Reason: "wrong_app", App: "Radarr", Version: "4.0.21.1", Current: "v3"}
	cases := []struct {
		name string
		in   arrwalk.ArrFailure
		want wire.ArrFailure
		ok   bool
	}{
		// What ClassifyCommand answers for each command outcome.
		{name: "a command's header-less 2xx", in: arrwalk.ArrFailure{Code: arrwalk.FailureOutcomeUnknown, MayHaveRun: true}},
		{name: "a command's timeout after its request", in: arrwalk.ArrFailure{Code: arrwalk.FailureOutcomeUnknown, MayHaveRun: true}},
		{name: "a command's header-less 503", in: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 503, Transient: true, MayHaveRun: true}, want: wire.ArrFailure{Code: wire.ArrStatus, Status: 503, Transient: true, MayHaveRun: true}, ok: true},
		{name: "a command's header-less 502", in: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 502, Transient: true, MayHaveRun: true}, want: wire.ArrFailure{Code: wire.ArrStatus, Status: 502, Transient: true, MayHaveRun: true}, ok: true},
		{name: "a command's 400", in: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 400}, want: wire.ArrFailure{Code: wire.ArrStatus, Status: 400}, ok: true},
		{name: "a command's 404", in: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 404}, want: wire.ArrFailure{Code: wire.ArrStatus, Status: 404}, ok: true},
		{name: "a command's 401", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: 401}, want: wire.ArrFailure{Code: wire.ArrUnauthorized, Status: 401}, ok: true},
		{name: "a command's 500 under another version", in: arrwalk.ArrFailure{Code: arrwalk.FailureChanged}, want: wire.ArrFailure{Code: wire.ArrChanged}, ok: true},
		{name: "a command's unsupported detection", in: unsupported, want: wire.ArrFailure{Code: wire.ArrUnsupported, Reason: wire.ReasonWrongApp, App: "Radarr", Version: "4.0.21.1", Current: "v3"}, ok: true},
		{name: "a command's dns failure", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "dns"}, want: wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseDNS}, ok: true},
		{name: "a redirect with where it leads", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "redirect", Detail: "https://auth.example"}, want: wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRedirect, Detail: "https://auth.example"}, ok: true},
		{name: "a command's refused dial", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "refused"}, want: wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseRefused}, ok: true},

		// The read classes.
		{name: "a 403 whose detail quotes a passkey URL", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: 403, Detail: "blocked: https://tracker.example/rss/" + sentinel + "/feed"}, want: wire.ArrFailure{Code: wire.ArrUnauthorized, Status: 403, Detail: "blocked: https://tracker.example…"}, ok: true},
		{name: "a 500 whose detail quotes a passkey URL", in: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 500, Transient: true, Detail: "indexer failed: https://tracker.example/rss/" + sentinel + "/feed"}, want: wire.ArrFailure{Code: wire.ArrStatus, Status: 500, Transient: true, Detail: "indexer failed: https://tracker.example…"}, ok: true},
		{name: "a detail naming the secret outside a URL", in: arrwalk.ArrFailure{Code: arrwalk.FailureStatus, Status: 400, Detail: "key " + sentinel + " refused"}, want: wire.ArrFailure{Code: wire.ArrStatus, Status: 400, Detail: "key [redacted] refused"}, ok: true},
		{name: "an unsupported version with a line break", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported, Reason: "unsupported_version", App: "Sonarr", Version: "3.0.10\n.1"}, want: wire.ArrFailure{Code: wire.ArrUnsupported, Reason: wire.ReasonUnsupportedVersion, App: "Sonarr", Version: "3.0.10 .1"}, ok: true},
		{name: "an unsupported arr's own words through the arr text rule", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnsupported, Reason: "wrong_app", App: "Sonarr " + sentinel, Version: "https://tracker.example/rss/x", Current: "v3"}, want: wire.ArrFailure{Code: wire.ArrUnsupported, Reason: wire.ReasonWrongApp, App: "Sonarr [redacted]", Version: "https://tracker.example…", Current: "v3"}, ok: true},
		{name: "a bad answer", in: arrwalk.ArrFailure{Code: arrwalk.FailureBadAnswer}, want: wire.ArrFailure{Code: wire.ArrBadAnswer}, ok: true},
		{name: "a timeout past the caller's deadline", in: arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 10000}, want: wire.ArrFailure{Code: wire.ArrTimeout, DeadlineMS: 10000}, ok: true},
		{name: "a walk's episode budget", in: arrwalk.ArrFailure{Code: arrwalk.FailureEpisodesFailed, Failed: 5, Kept: 40}, want: wire.ArrFailure{Code: wire.ArrEpisodesFailed, Failed: 5, Kept: 40}, ok: true},
		{name: "a call the arr's gate held", in: arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "upstream_held", Until: until}, want: wire.ArrFailure{Code: wire.ArrNotSent, Reason: wire.ReasonHeld, Until: until}, ok: true},
		{name: "an arr without a usable key", in: arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "key_missing"}, want: wire.ArrFailure{Code: wire.ArrNotSent, Reason: wire.ReasonKeyMissing}, ok: true},
		{name: "a call outside the arr's URL", in: arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "destination_refused"}, want: wire.ArrFailure{Code: wire.ArrNotSent, Reason: wire.ReasonDestinationRefused}, ok: true},

		// The bit, and any field another class carries, cross on no other class.
		{name: "the bit is dropped on arr_changed", in: arrwalk.ArrFailure{Code: arrwalk.FailureChanged, MayHaveRun: true, Status: 500}, want: wire.ArrFailure{Code: wire.ArrChanged}, ok: true},
		{name: "the bit is dropped on arr_unsupported", in: withBit(unsupported), want: wire.ArrFailure{Code: wire.ArrUnsupported, Reason: wire.ReasonWrongApp, App: "Radarr", Version: "4.0.21.1", Current: "v3"}, ok: true},
		{name: "the bit is dropped on arr_unauthorized", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnauthorized, Status: 401, Transient: true, MayHaveRun: true}, want: wire.ArrFailure{Code: wire.ArrUnauthorized, Status: 401}, ok: true},
		{name: "the bit is dropped on arr_bad_answer", in: arrwalk.ArrFailure{Code: arrwalk.FailureBadAnswer, MayHaveRun: true, Detail: "x"}, want: wire.ArrFailure{Code: wire.ArrBadAnswer}, ok: true},
		{name: "the bit is dropped on arr_timeout", in: arrwalk.ArrFailure{Code: arrwalk.FailureTimeout, DeadlineMS: 180000, Status: 504, MayHaveRun: true}, want: wire.ArrFailure{Code: wire.ArrTimeout, DeadlineMS: 180000}, ok: true},
		{name: "the bit is dropped on arr_unreachable", in: arrwalk.ArrFailure{Code: arrwalk.FailureUnreachable, Cause: "reset", MayHaveRun: true, DeadlineMS: 10000}, want: wire.ArrFailure{Code: wire.ArrUnreachable, Cause: wire.CauseReset}, ok: true},
		{name: "the bit and the status are dropped on arr_not_sent", in: arrwalk.ArrFailure{Code: arrwalk.FailureNotSent, Reason: "upstream_cooling", Until: until, Status: 503, MayHaveRun: true}, want: wire.ArrFailure{Code: wire.ArrNotSent, Reason: wire.ReasonCooling, Until: until}, ok: true},
		{name: "the bit is dropped on arr_episodes_failed", in: arrwalk.ArrFailure{Code: arrwalk.FailureEpisodesFailed, Failed: 3, Kept: 3, MayHaveRun: true, Cause: "unknown"}, want: wire.ArrFailure{Code: wire.ArrEpisodesFailed, Failed: 3, Kept: 3}, ok: true},

		{name: "a failure with no class", in: arrwalk.ArrFailure{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.want.Sentence = tc.in.Says() // arrwalk's TestSays holds its words
			got, ok := wireFailure(r, &tc.in)
			if ok != tc.ok {
				t.Errorf("wireFailure(%+v) ok = %v, want %v", tc.in, ok, tc.ok)
			}
			if got != tc.want {
				t.Errorf("wireFailure(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func withBit(f arrwalk.ArrFailure) arrwalk.ArrFailure {
	f.MayHaveRun = true
	return f
}
