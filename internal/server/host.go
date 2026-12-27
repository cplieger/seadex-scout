package server

import (
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/seadex-scout/internal/indexer"
	"github.com/cplieger/seadex-scout/internal/wire"
)

const hostNotAllowedMessage = "seadex-scout does not answer on this address. Open it by IP address, " +
	"save this name as the public URL in Settings → Security, or add it to " + wire.AllowedHostsVar + "."

// feedHostNotAllowedMessage is the Torznab tree's refusal, the same in the
// hold state: an arr's feed URL names the host, so the remedies are the
// address and the variable, never a settings page.
const feedHostNotAllowedMessage = "seadex-scout does not answer on this address. Use its IP address in the feed URL, " +
	"or add this host name to " + wire.AllowedHostsVar + " and restart."

// holdHostNotAllowedMessage names no settings remedy: the hold state serves
// no settings, and the stored public URL is not admitted.
const holdHostNotAllowedMessage = "seadex-scout does not answer on this address. Open it by IP address " +
	"or add it to " + wire.AllowedHostsVar + "."

// Hosts is the host check's admitted names: SEADEX_SCOUT_ALLOWED_HOSTS'
// entries plus the public URL's host, rebuilt whole by each Security save.
// The ops listener reads the same set, so the two checks never disagree.
type Hosts struct {
	cur     atomic.Pointer[hostState]
	log     *slog.Logger
	refusal string
	allowed []string
	refused []int
}

// HostsConfig is what [NewHosts] builds from.
type HostsConfig struct {
	Log *slog.Logger
	// PublicURL is the stored public URL; later saves arrive through
	// [Hosts.SetPublicURL].
	PublicURL string
	// Allowed is SEADEX_SCOUT_ALLOWED_HOSTS' entries.
	Allowed []string
	// Hold names no settings remedy in a refusal: the hold state serves no
	// settings, and the stored public URL is not admitted.
	Hold bool
}

// hostRefusedLine is the start's ERROR for an allowed entry no Host can
// match. It names the variable and the entry's position, never its text,
// which may be a credential miswired into the variable.
const hostRefusedLine = "ignored an allowed host entry that no host name can match"

// NewHosts admits c's allowed entries plus the public URL's host. Each
// entry no Host can match is ignored with an ERROR naming its position, and
// [Hosts.Refused] lists it: ignoring one only narrows what is admitted, so a
// bad entry never stops the listener.
func NewHosts(c HostsConfig) *Hosts {
	h := &Hosts{log: c.Log, refusal: hostNotAllowedMessage, allowed: c.Allowed}
	if h.log == nil {
		h.log = slog.Default()
	}
	if c.Hold {
		h.refusal = holdHostNotAllowedMessage
	}
	st, refusals := h.state(c.PublicURL, 0)
	h.cur.Store(st)
	for _, i := range refusals.Setting {
		h.refused = append(h.refused, i+1)
		h.log.Error(hostRefusedLine, "variable", wire.AllowedHostsVar, "position", i+1)
	}
	return h
}

// hostState is one admitted set and the Security part version it follows.
type hostState struct {
	policy  *httpserver.HostPolicy
	version uint64
}

// state's policy carries this mode's logger, which
// [httpserver.HostPolicy.LogRefusal] writes to; it admits the name
// localhost after the allowed entries, so their positions are the
// variable's. A public URL host no Host can match is not admitted; only the
// allowed entries' refusals are kept.
func (h *Hosts) state(publicURL string, version uint64) (*hostState, httpserver.HostSettingRefusals) {
	var public []string
	if u, err := url.Parse(strings.TrimSpace(publicURL)); err == nil && u.Host != "" {
		public = []string{u.Host}
	}
	policy, refusals := httpserver.ParseHostSetting(wire.AllowedHostsVar, append(slices.Clip(h.allowed), "localhost"),
		httpserver.WithHostSource(wire.PublicURLPlace, public),
		httpserver.WithIPLiteralHosts(true),
		httpserver.WithLoopbackExempt(true),
		httpserver.WithHostAllowlistLogger(h.log))
	return &hostState{policy: policy, version: version}, refusals
}

// SetPublicURL makes raw's host the admitted public URL from the next
// request. version is the Security part's saved version: a save older than
// the one in force, committing late, changes nothing.
func (h *Hosts) SetPublicURL(raw string, version uint64) {
	next, _ := h.state(raw, version)
	for {
		cur := h.cur.Load()
		if version <= cur.version || h.cur.CompareAndSwap(cur, next) {
			return
		}
	}
}

// Refused is the positions, counted from 1, of the allowed entries start
// ignored, in the variable's order. They stand until a restart, since the
// variable is read once.
func (h *Hosts) Refused() []int { return slices.Clone(h.refused) }

// hostCheck is the one host check, in front of each tree: a request whose
// Host the admitted set does not name is logged once and answered by
// refuse, the tree's own refusal.
func (s *Server) hostCheck(refuse http.HandlerFunc) httpserver.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if st := s.hosts.cur.Load(); !st.policy.Allows(r) {
				st.policy.LogRefusal(r)
				refuse(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// refuseUIHost is the UI tree's refusal: 403 host_not_allowed naming this
// mode's remedies.
func (s *Server) refuseUIHost(w http.ResponseWriter, r *http.Request) {
	setAPIPolicy(w)
	writeError(w, r, &httpwire.Error{Code: wire.CodeHostNotAllowed, Message: s.hosts.refusal})
}

// refuseFeedHost is the Torznab tree's refusal, in the error an arr shows.
func refuseFeedHost(w http.ResponseWriter, _ *http.Request) {
	indexer.WriteError(w, feedHostNotAllowedMessage)
}
