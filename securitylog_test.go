package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/cplieger/access/accesshttp"
	"github.com/cplieger/access/account"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/accounts/authmount"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/wire"
)

// securityEntries is every entry of the Security save's kinds, oldest
// first; the harness's own setup save appends the first ones.
func (p *passHarness) securityEntries(t *testing.T) []account.LogEntry {
	t.Helper()
	page, err := p.c.auth.Service().SecurityLog(t.Context(), p.ownerPrincipal(t),
		account.LogFilter{Kinds: accounts.SecurityKinds(), OldestFirst: true})
	if err != nil {
		t.Fatalf("SecurityLog: %v", err)
	}
	return page.Entries
}

// appended is the kind and detail of one entry.
type appended struct{ kind, detail string }

func appendedOf(es []account.LogEntry) []appended {
	out := make([]appended, 0, len(es))
	for i := range es {
		out = append(out, appended{kind: string(es[i].Event.Kind), detail: es[i].Detail})
	}
	return out
}

func sameAppended(t *testing.T, got []account.LogEntry, want ...appended) {
	t.Helper()
	if g := appendedOf(got); !slices.Equal(g, want) {
		t.Errorf("entries = %q, want %q", g, want)
	}
}

// printableLine reports whether s is what AppendLog takes as a Detail and a
// log viewer shows as written: at most 256 bytes of printable ASCII.
func printableLine(s string) bool {
	if len(s) > 256 {
		return false
	}
	for _, r := range s {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func TestSecurityLogAppend(t *testing.T) {
	t.Run("a save changing two fields appends one entry for each", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.registerPasskey(t, localURL)
		before := len(p.securityEntries(t))
		next := with(sec, func(s *settings.Security) {
			s.PublicURL, s.OIDC.Issuer = domainURL, "https://id2.example.com"
		})
		if _, err := p.trySaveAs(t, next, saveBy{actor: p.ownerActor(t), confirmRPIDMove: true}); err != nil {
			t.Fatalf("save: %v", err)
		}
		es := p.securityEntries(t)[before:]
		sameAppended(t, es,
			appended{"seadexscout.public_url_changed", `"https://localhost:9118" -> "https://seadex.example.com"`},
			appended{"seadexscout.oidc_provider_changed", `changed: "https://id.example.com" -> "https://id2.example.com"`},
		)
		for i := range es {
			if a := es[i].Event.Actor; a.UserID != p.owner(t).ID || a.OutOfBand != "" {
				t.Errorf("%s actor = %+v, want the owner's request", es[i].Event.Kind, a)
			}
		}
	})
	t.Run("OIDC turned on and off is set and removed", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		before := len(p.securityEntries(t))
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Enabled = false }))
		p.saveSettings(t, sec)
		sameAppended(t, p.securityEntries(t)[before:],
			appended{"seadexscout.oidc_provider_changed", `removed: "https://id.example.com" -> ""`},
			appended{"seadexscout.oidc_provider_changed", `set: "" -> "https://id.example.com"`},
		)
	})
	t.Run("a client id or label edit is a change", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		before := len(p.securityEntries(t))
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.ClientID = "scout-2" }))
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.ClientID, s.OIDC.Label = "scout-2", "Authelia" }))
		sameAppended(t, p.securityEntries(t)[before:],
			appended{"seadexscout.oidc_provider_changed", `changed: "https://id.example.com" -> "https://id.example.com"`},
			appended{"seadexscout.oidc_provider_changed", `changed: "https://id.example.com" -> "https://id.example.com"`},
		)
	})
	t.Run("a save changing nothing appends nothing", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		before := len(p.securityEntries(t))
		p.saveSettings(t, sec)
		sameAppended(t, p.securityEntries(t)[before:])
	})
	t.Run("a save re-ordering or repeating the multi-factor values appends nothing", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		claimed := with(sec, func(s *settings.Security) {
			s.OIDC.MultiFactorClaim, s.OIDC.MultiFactorValues = "amr", []string{"mfa", "otp"}
		})
		p.saveSettings(t, claimed)
		before := len(p.securityEntries(t))
		p.saveSettings(t, with(claimed, func(s *settings.Security) { s.OIDC.MultiFactorValues = []string{"otp", "mfa", "mfa"} }))
		sameAppended(t, p.securityEntries(t)[before:])
	})
	t.Run("the second factor switch is logged each way", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		before := len(p.securityEntries(t))
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.SecondFactorOff = true }))
		sameAppended(t, p.securityEntries(t)[before:],
			appended{"seadexscout.second_factor_changed", "required -> off"},
		)
	})
	t.Run("each value is quoted to ASCII and cut to 120 bytes ending in ...", func(t *testing.T) {
		const harnessIssuer = `"https://id.example.com"`
		longIssuer := func(n int) string {
			return "https://id.example.com/" + strings.Repeat("a", n-len("https://id.example.com/"))
		}
		for _, c := range []struct{ name, issuer, logged string }{
			{"a 300-byte issuer", longIssuer(300), `"` + longIssuer(300)[:116] + "..."},
			{"a value quoted to exactly 120 bytes stays whole", longIssuer(118), `"` + longIssuer(118) + `"`},
			{"a value quoted to 121 bytes is cut", longIssuer(119), `"` + longIssuer(119)[:116] + "..."},
			{"a bidi control in the path", "https://id.example.com/\u202Egnp.exe", `"https://id.example.com/\u202egnp.exe"`},
		} {
			t.Run(c.name, func(t *testing.T) {
				p, sec := securityHarness(t, localURL, harnessOptions{})
				before := len(p.securityEntries(t))
				p.saveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Issuer = c.issuer }))
				p.saveSettings(t, sec)
				es := p.securityEntries(t)[before:]
				sameAppended(t, es,
					appended{"seadexscout.oidc_provider_changed", "changed: " + harnessIssuer + " -> " + c.logged},
					appended{"seadexscout.oidc_provider_changed", "changed: " + c.logged + " -> " + harnessIssuer},
				)
				for i := range es {
					if d := es[i].Detail; !printableLine(d) {
						t.Errorf("detail %q (%d bytes) is not one printable line of at most 256 bytes", d, len(d))
					}
				}
			})
		}
	})
}

func TestSecurityLogRefusedSaveAppendsNothing(t *testing.T) {
	var failSaves atomic.Bool
	fault := harnessOptions{commitFault: func(ctx context.Context) error {
		if op, _ := store.OpOf(ctx); op == settings.OpSave.Name && failSaves.Load() {
			return errors.New("test: the save's commit fails")
		}
		return nil
	}}
	moved := func(s *settings.Security) { s.PublicURL = domainURL }
	t.Run("last_method", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.noPassword(t, sec.OIDC.Issuer)
		before := len(p.securityEntries(t))
		if _, err := p.trySaveSettings(t, with(sec, func(s *settings.Security) { s.OIDC.Enabled = false })); refusedField(err) == "" {
			t.Fatalf("save = %v, want last_method", err)
		}
		sameAppended(t, p.securityEntries(t)[before:])
	})
	t.Run("rp_id_moves", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		p.registerPasskey(t, localURL)
		before := len(p.securityEntries(t))
		if _, err := p.trySaveSettings(t, with(sec, moved)); err == nil {
			t.Fatal("the save committed")
		}
		sameAppended(t, p.securityEntries(t)[before:])
	})
	t.Run("stale_version", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, harnessOptions{})
		loaded := p.settingsMeta(t, settings.PartSecurity).Version
		p.saveSettings(t, with(sec, func(s *settings.Security) { s.SessionIdleMinutes = 90 }))
		before := len(p.securityEntries(t))
		_, err := p.c.saveSettings(t.Context(), with(sec, moved), settings.SecretEdit{}, loaded, &saveBy{actor: p.ownerActor(t)})
		if !errors.Is(err, settings.ErrStaleVersion) {
			t.Fatalf("save = %v, want stale_version", err)
		}
		sameAppended(t, p.securityEntries(t)[before:])
	})
	t.Run("a failed commit", func(t *testing.T) {
		p, sec := securityHarness(t, localURL, fault)
		before := len(p.securityEntries(t))
		failSaves.Store(true)
		_, err := p.trySaveSettings(t, with(sec, moved))
		failSaves.Store(false)
		if err == nil {
			t.Fatal("the save committed")
		}
		// The failed commit stopped the store; the log is read after the
		// restart, from the file the next start opens.
		restart := fault
		restart.noSeed = true
		p.reopen(t, restart)
		sameAppended(t, p.securityEntries(t)[before:])
	})
}

func TestSecurityLogChangedFrame(t *testing.T) {
	// settingsFrame is the next changed frame naming settings: the save's own
	// commit, which also holds its appends.
	settingsFrame := func(t *testing.T, s *harnessStream) []wire.ChangeKind {
		t.Helper()
		for {
			c, _ := s.nextChanged(t, 5*time.Second)
			if slices.Contains(c.Kinds, wire.KindSettings) {
				return c.Kinds
			}
		}
	}
	p, sec := securityHarness(t, localURL, harnessOptions{})
	s := p.openStream(t, p.ownerSession(t, time.Now()))
	p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }))
	if kinds := settingsFrame(t, s); !slices.Contains(kinds, wire.KindSecurityLog) {
		t.Errorf("a save appending an entry sent kinds %v, want security_log among them", kinds)
	}
	p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL, s.SessionIdleMinutes = domainURL, 60 }))
	if kinds := settingsFrame(t, s); slices.Contains(kinds, wire.KindSecurityLog) {
		t.Errorf("a save appending nothing sent kinds %v, want no security_log", kinds)
	}
}

func TestSecurityLogRoute(t *testing.T) {
	p, sec := securityHarness(t, localURL, harnessOptions{})
	p.saveSettings(t, with(sec, func(s *settings.Security) { s.PublicURL = domainURL }))
	get := func(t *testing.T, c credential) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "https://192.0.2.10:9118"+authmount.Prefix+"/security-log?kinds="+strings.Join(kindNames(), ","), nil)
		c.apply(p, r)
		return p.serveDaemon(r)
	}
	t.Run("the owner's session reads the appended entries and each class", func(t *testing.T) {
		w := get(t, p.ownerSession(t, time.Now()))
		if w.Code != http.StatusOK {
			t.Fatalf("= %d %s, want 200", w.Code, w.Body)
		}
		var page accesshttp.SecurityLogView
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		want := p.securityEntries(t)
		if len(page.Entries) != len(want) || len(want) == 0 {
			t.Fatalf("entries = %d, want the %d the saves appended", len(page.Entries), len(want))
		}
		for i := range want {
			got := page.Entries[len(want)-1-i]
			if got.Kind != string(want[i].Event.Kind) || got.Detail != want[i].Detail || uint64(got.Seq) != want[i].Event.Seq {
				t.Errorf("entry %d = %s %q seq %d, want %s %q seq %d", i, got.Kind, got.Detail, got.Seq, want[i].Event.Kind, want[i].Detail, want[i].Event.Seq)
			}
		}
		stats, err := p.c.accounts.LogStats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		classes := map[account.LogClass]accesshttp.LogClassView{}
		for _, c := range page.Classes {
			classes[c.Class] = c
		}
		for _, s := range stats {
			if c := classes[s.Class]; c.Count != int64(s.Count) || c.Evicted != int64(s.Evicted) {
				t.Errorf("class %s = count %d evicted %d, want %d and %d", s.Class, c.Count, c.Evicted, s.Count, s.Evicted)
			}
		}
		if len(page.Classes) != len(account.LogClasses()) {
			t.Errorf("classes = %+v, want one per log class", page.Classes)
		}
	})
	for _, scope := range []string{"read", "operate", "admin"} {
		t.Run("a "+scope+" key is refused", func(t *testing.T) {
			as := p.ownerPrincipal(t)
			k, err := p.c.auth.Service().CreateAPIKey(t.Context(), account.As(as), as.User.ID, account.NewKey{Label: scope, Scopes: []string{scope}})
			if err != nil {
				t.Fatalf("CreateAPIKey: %v", err)
			}
			w := get(t, credential{key: k.Plaintext})
			if env := envelopeOf(w); w.Code != http.StatusForbidden || env.Code != wire.CodePersonRequired {
				t.Errorf("= %d %s, want 403 person_required", w.Code, w.Body)
			}
		})
	}
}

func kindNames() []string {
	kinds := accounts.SecurityKinds()
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, string(k))
	}
	return out
}
