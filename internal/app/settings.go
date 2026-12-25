package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/bolttable/v2"
	"github.com/cplieger/bolttable/v2/settings"
	"github.com/cplieger/go/core/masked"
	outbound "github.com/cplieger/go/outbound/httpclient"
	"github.com/cplieger/go/outbound/rest"
	"github.com/cplieger/seadex-scout/internal/tagfilter"
)

// ServerKind is which program a library server is.
type ServerKind string

// The library servers.
const (
	kindSonarr ServerKind = "sonarr"
	kindRadarr ServerKind = "radarr"
)

// Values lists the kinds.
func (ServerKind) Values() []string { return []string{string(kindSonarr), string(kindRadarr)} }

// LibraryServer is a Sonarr or a Radarr.
type LibraryServer struct {
	// Its number here. It stays when the address or the key changes; leave it
	// out for a new server.
	ID   string     `json:"id"`
	Kind ServerKind `json:"kind"`
	// Where this app reaches it, such as http://sonarr:8989.
	URL string `json:"url" min:"1" max:"300" form:"address"`
	// Where a browser reaches it, for links; empty means the same address.
	PublicURL string `json:"public_url" max:"300" form:"address"`
	// Its API key: Settings, General, API Key.
	Key settings.Secret `json:"key,omitempty" for:"url"` //nolint:modernize // the settings library asks for omitempty
	// Look only at titles with one of these tags; none means all titles.
	OnlyTags []string `json:"only_tags" max:"50"`
	// Leave out titles with one of these tags, whatever else they carry.
	SkipTags []string `json:"skip_tags" max:"50"`
}

// ProwlarrAccess is how the feed asks the trackers.
type ProwlarrAccess struct {
	// The Torznab address of Nyaa in Prowlarr, such as
	// http://prowlarr:9696/1/api. Empty switches the feed /nyaa off.
	NyaaURL string `json:"nyaa_url" max:"300" form:"address"`
	// The Torznab address of AnimeBytes in Prowlarr. Empty switches the feed
	// /ab off.
	AnimeBytesURL string          `json:"animebytes_url" max:"300" form:"address"`
	Key           settings.Secret `json:"key,omitempty" for:"nyaa_url animebytes_url"` //nolint:modernize // the settings library asks for omitempty
}

// AnimeBytesAccess is the user's account at AnimeBytes.
type AnimeBytesAccess struct {
	// Whether there is one. Without it no release from there is offered.
	Account bool `json:"account"`
	// The passkey, for the download links of the feed /ab.
	Passkey settings.Secret `json:"passkey,omitempty"` //nolint:modernize // the settings library asks for omitempty
}

// Connections are the other programs this one talks to.
type Connections struct {
	// At most one Sonarr and one Radarr.
	Servers    []LibraryServer  `json:"servers" max:"2"`
	Prowlarr   ProwlarrAccess   `json:"prowlarr"`
	AnimeBytes AnimeBytesAccess `json:"animebytes"`
}

// ids are the servers' numbers.
func (c *Connections) ids() []string {
	out := make([]string, len(c.Servers))
	for i := range c.Servers {
		out[i] = c.Servers[i].ID
	}
	return out
}

// CheckTimes are when the library is compared.
type CheckTimes struct {
	// Hours between two full checks. A full check reads the whole library and
	// all of SeaDex.
	FullHours int `json:"full_hours" min:"6" max:"168" form:"hours"`
	// Minutes between two quick checks, 0 for none. A quick check asks SeaDex
	// for what changed and reads nothing else.
	QuickMinutes int `json:"quick_minutes" min:"0" max:"1440" form:"minutes"`
}

// SkippedTag is a tag of SeaDex, such as broken, whose releases do not count.
type SkippedTag struct {
	Tag string `json:"tag" min:"1" max:"64"`
	// They are no best release in the library list.
	Library bool `json:"library"`
	// They are not offered in the feed.
	Feed bool `json:"feed"`
}

// LibraryFilters say what is left out.
type LibraryFilters struct {
	// Leave out what Sonarr keeps in season 0; films in Radarr stay.
	NoSpecials  bool         `json:"no_specials"`
	SkippedTags []SkippedTag `json:"skipped_tags" max:"32"`
}

func (f *LibraryFilters) tags() tagfilter.Filter {
	surfaces := map[string][]tagfilter.Surface{}
	for _, t := range f.SkippedTags {
		if t.Library {
			surfaces[t.Tag] = append(surfaces[t.Tag], tagfilter.SurfaceReport, tagfilter.SurfaceFindings)
		}
		if t.Feed {
			surfaces[t.Tag] = append(surfaces[t.Tag], tagfilter.SurfaceFeed)
		}
	}
	return tagfilter.New(surfaces)
}

// The app's own words for a faulty field.
const (
	faultNoAnswer = "no_answer"
	faultKey      = "key_refused"
	faultTooOld   = "too_old"
	faultOther    = "other_program"
	faultAddress  = "no_address"
	faultPasskey  = "no_passkey"
	faultOften    = "too_often"
)

var fieldCodes = map[string]string{
	faultOften:    "Ask SeaDex every 15 minutes at most, or never with 0.",
	faultNowhere:  "Name a series at TVDB or a film at TMDB. Without one the entry would leave the list.",
	faultNoAnswer: "Nothing that this app can use answers at this address.",
	faultKey:      "The server refuses this key.",
	faultTooOld:   "This version of the server is too old.",
	faultOther:    "Something answers at this address, but it is not this program.",
	faultPasskey:  "This is no AnimeBytes passkey: those have 32, 48 or 56 characters.",
	faultAddress:  "This is no address: it begins with http:// or https:// and holds no name, password, key or anything else after a question mark. The key has a field of its own.",
}

var (
	connections = define("connections", "The library servers, Prowlarr and the AnimeBytes account.", "connections.edit",
		Connections{Servers: []LibraryServer{}}, tryConnections)
	checkTimes = define("checks", "When the library is compared.", "settings.edit", CheckTimes{FullHours: 24, QuickMinutes: 60}, checkQuick)
	filters    = define("filters", "What is left out.", "settings.edit", LibraryFilters{SkippedTags: []SkippedTag{}}, nil)
)

func define[T any](name, about, edit string, standard T, check func(context.Context, *T, *T) []settings.Fault) *settings.Section[T] {
	return bolttable.Must(settings.Define(allSettings, name, settings.Options[T]{
		About: about, Read: "settings.read", Edit: edit, Default: standard, Check: check,
	}))
}

// tryConnections asks each server that is new or changed whether it answers
// and takes the key.
func tryConnections(ctx context.Context, old, next *Connections) (faults []settings.Fault) {
	if faults = next.unreadable(); len(faults) > 0 {
		return faults // nobody is asked at an address like that
	}
	seen := map[ServerKind]bool{}
	for i := range next.Servers {
		s := &next.Servers[i]
		path := fmt.Sprintf("servers[%d].", i)
		if seen[s.Kind] {
			faults = append(faults, settings.Fault{Path: path + "kind", Code: "repeated"})
			continue
		}
		seen[s.Kind] = true
		same := slices.ContainsFunc(old.Servers, func(o LibraryServer) bool {
			return o.ID == s.ID && o.Kind == s.Kind && o.URL == s.URL && o.Key.Text() == s.Key.Text()
		})
		if same {
			continue
		}
		if field, code := s.answers(ctx); code != "" {
			faults = append(faults, settings.Fault{Path: path + field, Code: code})
		}
	}
	return faults
}

// quickAtLeast is how often SeaDex may be asked at most.
const quickAtLeast = 15

func checkQuick(_ context.Context, _, next *CheckTimes) []settings.Fault {
	if next.QuickMinutes > 0 && next.QuickMinutes < quickAtLeast {
		return []settings.Fault{{Path: "quick_minutes", Code: faultOften}}
	}
	return nil
}

// unreadable names what is wrong without asking anybody.
func (c *Connections) unreadable() (faults []settings.Fault) {
	for path, address := range c.addresses() {
		if address != "" && !plainAddress(address) {
			faults = append(faults, settings.Fault{Path: path, Code: faultAddress})
		}
	}
	if n := len(c.AnimeBytes.Passkey.Text()); n != 0 && n != 32 && n != 48 && n != 56 {
		faults = append(faults, settings.Fault{Path: "animebytes.passkey", Code: faultPasskey})
	}
	slices.SortFunc(faults, func(a, b settings.Fault) int { return strings.Compare(a.Path, b.Path) })
	return faults
}

// addresses are all of them by their path.
func (c *Connections) addresses() map[string]string {
	out := map[string]string{"prowlarr.nyaa_url": c.Prowlarr.NyaaURL, "prowlarr.animebytes_url": c.Prowlarr.AnimeBytesURL}
	for i := range c.Servers {
		out[fmt.Sprintf("servers[%d].url", i)] = c.Servers[i].URL
		out[fmt.Sprintf("servers[%d].public_url", i)] = c.Servers[i].PublicURL
	}
	return out
}

// plainAddress reports whether s is an address without a secret in it. An
// address is shown, exported and written into the history; a key is not.
func plainAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// serverPatience is how long a server may take to answer one request.
const serverPatience = 30 * time.Second

const fieldURL = "url"

// answers asks the server who it is; field and code name what is wrong.
func (s *LibraryServer) answers(ctx context.Context) (field, code string) {
	ctx, cancel := context.WithTimeout(ctx, serverPatience)
	defer cancel()
	var err error
	if s.Kind == kindSonarr {
		c, bad := s.sonarr(1)
		if bad != nil {
			return fieldURL, faultAddress
		}
		_, err = c.Info(ctx)
	} else {
		c, bad := s.radarr(1)
		if bad != nil {
			return fieldURL, faultAddress
		}
		_, err = c.Info(ctx)
	}
	switch missed(err) {
	case "":
		return "", ""
	case missedKey:
		return "key", faultKey
	case missedOld:
		return fieldURL, faultTooOld
	case missedOther:
		return fieldURL, faultOther
	}
	return fieldURL, faultNoAnswer
}

func (s *LibraryServer) sonarr(attempts int) (*sonarr.Client, error) {
	return s.sonarrFor(serverPatience, attempts)
}

func (s *LibraryServer) radarr(attempts int) (*radarr.Client, error) {
	return s.radarrFor(serverPatience, attempts)
}

// sonarrFor is the server for requests that may take as long as patience.
func (s *LibraryServer) sonarrFor(patience time.Duration, attempts int) (*sonarr.Client, error) {
	return sonarr.New(s.URL, masked.NewSecret(s.Key.Text()), outbound.New(patience), outbound.WithMaxAttempts(attempts), outbound.WithBaseDelay(time.Second))
}

func (s *LibraryServer) radarrFor(patience time.Duration, attempts int) (*radarr.Client, error) {
	return radarr.New(s.URL, masked.NewSecret(s.Key.Text()), outbound.New(patience), outbound.WithMaxAttempts(attempts), outbound.WithBaseDelay(time.Second))
}

// linkBase is where links to the server lead.
func (s *LibraryServer) linkBase() string { return cmp.Or(s.PublicURL, s.URL) }

// Why a source's last reading did not count.
const (
	missedAway   = "away"
	missedKey    = "key_refused"
	missedOld    = "too_old"
	missedOther  = "other_program"
	missedShrunk = "too_small"
	missedPart   = "in_part"
	missedTags   = "tags_leave_nothing"
)

// missed names err for a person, "" for nil.
func missed(err error) string {
	if err == nil {
		return ""
	}
	if other, ok := errors.AsType[*rest.AnswerError](err); ok {
		if other.Field == "/version" {
			return missedOld
		}
		return missedOther
	}
	if status, ok := errors.AsType[*outbound.StatusError](err); ok {
		switch status.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return missedKey
		case http.StatusNotFound: // a web server with another path
			return missedOther
		}
	}
	return missedAway
}
