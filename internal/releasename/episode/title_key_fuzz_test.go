// SPDX-License-Identifier: GPL-3.0-or-later
// SPDX-FileCopyrightText: 2026 cplieger

package episode

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzTitleKey_keyOrRefusal: on both sets TitleKey never panics and returns
// a key or a *RefusalError for one of its reasons, and a key is valid UTF-8;
// what Refuses refuses, TitleKey and Read refuse with the same reason. A key
// is no fixed point: v5's fold runs after the lower-casing and can write a
// capital (TestTitleKey, ɢ).
func FuzzTitleKey_keyOrRefusal(f *testing.F) {
	for _, s := range []string{"3% (2016)", "Æon Flux", "Straße", "The Show and the Movie", "-123", "Show\u212a", "\xff", strings.Repeat("a", MaxNameLen+1)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, title string) {
		upFront, refused := Refuses(title)
		for _, set := range []Set{SetSonarrV4, SetSonarrV5} {
			key, err := TitleKey(t.Context(), set, title)
			if refused {
				re, ok := errors.AsType[*RefusalError](err)
				got := Read(t.Context(), set, title)
				if !ok || re.Reason != upFront || got.Outcome != OutcomeRefused || got.Refusal != upFront {
					t.Fatalf("%v %q: Refuses gives %v; TitleKey %v, Read %v %v", set, title, upFront, err, got.Outcome, got.Refusal)
				}
				continue
			}
			if err != nil {
				var re *RefusalError
				if !errors.As(err, &re) || re.Reason == ReasonCanceled || re.Reason.String() == none {
					t.Fatalf("%v %q: error %v, want a refusal for a reason TitleKey gives", set, title, err)
				}
				continue
			}
			if !utf8.ValidString(key) {
				t.Fatalf("%v %q: key %q is not UTF-8", set, title, key)
			}
		}
	})
}
