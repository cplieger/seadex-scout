// SPDX-License-Identifier: GPL-3.0-or-later AND GPL-3.0-only
// SPDX-FileCopyrightText: 2026 cplieger
// SPDX-FileCopyrightText: Sonarr contributors

package episode

import (
	"context"
	"testing"
)

// TestTitleKey pins each line's CleanSeriesTitle on series text: the percent
// rewrite on both, then v4's RemoveAccent (FormD, the nonspacing marks
// dropped), which keeps a letter with no decomposition, and v5's
// RemoveDiacritics, which maps it through Diacritical.Net's provider (æ, đ,
// ł, ß) and Sonarr's own (ð, þ). The fold runs after ToLowerInvariant, so a
// lower-case letter it maps to a capital keeps the capital (ɢ to G,
// DefaultDiacriticProvider.cs:360).
func TestTitleKey(t *testing.T) {
	for _, tc := range []struct{ title, v4, v5 string }{
		{"3% (2016)", "3percent2016", "3percent2016"},
		{"Æon Flux", "æonflux", "aeonflux"},
		{"Đaka", "đaka", "daka"},
		{"Łódź", "łodz", "lodz"},
		{"Straße", "straße", "strasse"},
		{"Ðoom", "ðoom", "doom"},
		{"Þór", "þor", "thor"},
		{"vɢ", "vɢ", "vG"},
	} {
		t.Run(tc.title, func(t *testing.T) {
			for set, want := range map[Set]string{SetSonarrV4: tc.v4, SetSonarrV5: tc.v5} {
				if got, err := unboundedRules(set).cleanSeriesTitle(newClock(t.Context(), 0), tc.title); err != nil || got != want {
					t.Errorf("%v: %q, %v; want %q", set, got, err, want)
				}
			}
		})
	}
}

// TestReadStopsWithItsContext: a context done before the read refuses it before
// the rules compile, and one done during the work refuses its result.
func TestReadStopsWithItsContext(t *testing.T) {
	done, cancel := context.WithCancel(t.Context())
	cancel()
	cold := &fakePort{}
	if got := readSet(done, SetSonarrV4, cold, "Show", setBudget); got.Refusal != ReasonCanceled || cold.readied {
		t.Errorf("a done context: %v %v, rules compiled %t; want refused for canceled before the compile", got.Outcome, got.Refusal, cold.readied)
	}
	during, stop := context.WithCancel(t.Context())
	defer stop()
	if got := readSet(during, SetSonarrV4, &fakePort{work: stop}, "Show", setBudget); got.Refusal != ReasonCanceled {
		t.Errorf("a context done during the work: %v %v, want refused for canceled", got.Outcome, got.Refusal)
	}
}

// TestRemoveDiacritics: a rune outside the BMP is kept, as the package's
// UTF-16 walk keeps both surrogates, which no key matches.
func TestRemoveDiacritics(t *testing.T) {
	if got := unboundedRules(SetSonarrV5).removeDiacritics("a😀ð"); got != "a😀d" {
		t.Errorf("removeDiacritics: %q, want a😀d", got)
	}
}

// fakePort records whether a call compiled its rules and runs work inside
// a read, with no engine call.
type fakePort struct {
	work    func()
	readied bool
}

func (*fakePort) commit() string { return "" }
func (p *fakePort) ready()       { p.readied = true }
func (p *fakePort) read(*clock, string) (SetReading, error) {
	p.run()
	return SetReading{Outcome: OutcomeRead}, nil
}

func (p *fakePort) run() {
	if p.work != nil {
		p.work()
	}
}
