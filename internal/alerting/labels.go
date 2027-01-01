package alerting

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/seadex-scout/internal/logattr"
)

// Class is one release finding class, the value of the class label.
type Class string

// The release finding classes.
const (
	betterRelease Class = "better_release"
	mixedGroup    Class = "mixed_group"
	Unverifiable  Class = "unverifiable"
)

// labelNames returns the release family's 18 label names in the order
// labels.Values gives their values.
func labelNames() []string {
	return []string{
		"class", "al_id", "arr", "season", "finding_id", "title", "recommended_group",
		"public_tracker", "ab_tracker", "seadex_url", "arr_url", "nyaa_url", "public_url",
		"ab_url", "entry_url", "seadex_tags", "cause", "order",
	}
}

// labels is one finding's 18 label values. An absent value is "".
type labels struct {
	Class            string
	AniListID        string
	Arr              string
	Season           string
	Finding          string
	Title            string
	RecommendedGroup string
	PublicTracker    string
	ABTracker        string
	SeadexURL        string
	ArrURL           string
	NyaaURL          string
	PublicURL        string
	ABURL            string
	EntryURL         string
	SeadexTags       string
	Cause            string
	Order            string
}

// values returns l's values in labelNames order.
func (l *labels) values() []string {
	return []string{
		l.Class, l.AniListID, l.Arr, l.Season, l.Finding, l.Title, l.RecommendedGroup,
		l.PublicTracker, l.ABTracker, l.SeadexURL, l.ArrURL, l.NyaaURL, l.PublicURL,
		l.ABURL, l.EntryURL, l.SeadexTags, l.Cause, l.Order,
	}
}

// Release is the facts of one release finding as the caller judged them, frozen
// in its alerts row when it is first told. Title, RecommendedGroup and the
// tracker names are untrusted upstream text, and every URL is untrusted; Labels
// makes each safe. EntryURL is set only when the public URL is. Tags are what
// the recommended release is: a newer revision's name, its kind, its
// resolution and dual-audio. Cause and Order are read for Unverifiable only.
type Release struct {
	Class            Class  `json:"class,omitempty"`
	Action           string `json:"action,omitempty"`
	Arr              string `json:"arr,omitempty"`
	Title            string `json:"title,omitempty"`
	RecommendedGroup string `json:"recommended_group,omitempty"`
	PublicTracker    string `json:"public_tracker,omitempty"`
	ABTracker        string `json:"ab_tracker,omitempty"`
	SeadexURL        string `json:"seadex_url,omitempty"`
	ArrURL           string `json:"arr_url,omitempty"`
	NyaaURL          string `json:"nyaa_url,omitempty"`
	PublicURL        string `json:"public_url,omitempty"`
	ABURL            string `json:"ab_url,omitempty"`
	EntryURL         string `json:"entry_url,omitempty"`
	Cause            string `json:"cause,omitempty"`
	Order            string `json:"order,omitempty"`
	// ReleaseKey digests the releases that the finding recommends, "" for none.
	ReleaseKey string   `json:"-"`
	Tags       []string `json:"tags,omitempty"`
	// HeldGroups are the groups of the files the copy held.
	HeldGroups []string `json:"held_groups,omitempty"`
	// Match is how the copy was matched and judged, for the finding's lines alone.
	Match Match `json:"match,omitzero"`
	// InfoHash is the recommended torrent's, "" where SeaDex has none.
	InfoHash string `json:"info_hash,omitempty"`
	// Releases are the release identities the finding names, in the form
	// inputs.Gone decides on.
	Releases  []string `json:"-"`
	AniListID int      `json:"al_id,omitempty"`
	Season    int      `json:"season,omitempty"`
}

// Match is what tells a person why a finding is one: what the copy covers and who said so, what
// it holds, and every release SeaDex lists for it. Codec and Reason are of the recommended one.
type Match struct {
	Scope               string   `json:"scope,omitempty"`
	Episodes            string   `json:"episodes,omitempty"`
	MatchedBy           string   `json:"matched_by,omitempty"`
	Tier                string   `json:"tier,omitempty"`
	Revision            string   `json:"revision,omitempty"`
	RecommendedRevision string   `json:"recommended_revision,omitempty"`
	Tracker             string   `json:"tracker,omitempty"`
	URL                 string   `json:"url,omitempty"`
	Resolution          string   `json:"resolution,omitempty"`
	Kind                string   `json:"kind,omitempty"`
	Codec               string   `json:"codec,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	Groups              []string `json:"groups,omitempty"`
	AltGroups           []string `json:"alt_groups,omitempty"`
	URLs                []string `json:"urls,omitempty"`
	Bytes               int64    `json:"bytes,omitempty"`
	CurrentBytes        int64    `json:"current_bytes,omitempty"`
	EpisodesCount       int      `json:"episodes_count,omitempty"`
	Approx              bool     `json:"approx,omitempty"`
}

// lineArgs are m's attributes of a line of its finding.
func (m *Match) lineArgs(action string) []any {
	out := []any{
		"status", action, "scope", m.Scope, "episodes", m.Episodes, "approx", m.Approx, "matched_by", m.MatchedBy, "current_tier", m.Tier,
		"current_revision", m.Revision, "recommended_revision", m.RecommendedRevision,
		"recommended_groups", logattr.Texts(m.Groups), "alt_groups", logattr.Texts(m.AltGroups), "tracker", logattr.Text(m.Tracker),
		"resolution", m.Resolution, "kind", m.Kind, "codec", m.Codec, "classification_reason", logattr.Text(m.Reason),
		"release_url", alertURL(m.URL), "release_urls", logattr.Texts(m.URLs),
	}
	if m.EpisodesCount > 0 {
		out = append(out, "episodes_count", m.EpisodesCount)
	}
	if m.Bytes > 0 {
		out = append(out, "recommended_bytes", m.Bytes)
		if m.CurrentBytes > 0 {
			out = append(out, "size_change_bytes", m.Bytes-m.CurrentBytes)
		}
	}
	return out
}

// Finding is the finding's id, which its series carries as finding: 12 hex
// digits over its class, its copy and what it recommends, so two copies with one
// recommendation have two. What the copy holds is no part of it: another file
// that is no better is no news.
func (r *Release) Finding() string {
	sum := sha256.Sum256([]byte(keyenc.Join(string(r.Class), strconv.Itoa(r.AniListID), r.Arr, r.ReleaseKey)))
	return hex.EncodeToString(sum[:6])
}

// labels returns the label values of r, whose id is finding: community text
// through alertText, URLs through alertURL, and "" for a season of 0 and for
// cause and order outside Unverifiable.
func (r *Release) labels(finding string) labels {
	l := labels{
		Class:            string(r.Class),
		AniListID:        strconv.Itoa(r.AniListID),
		Arr:              logattr.Cap(r.Arr),
		Finding:          finding,
		Title:            alertText(r.Title),
		RecommendedGroup: alertText(r.RecommendedGroup),
		PublicTracker:    alertText(r.PublicTracker),
		ABTracker:        alertText(r.ABTracker),
		SeadexURL:        alertURL(r.SeadexURL),
		ArrURL:           alertURL(r.ArrURL),
		NyaaURL:          alertURL(r.NyaaURL),
		PublicURL:        alertURL(r.PublicURL),
		ABURL:            alertURL(r.ABURL),
		EntryURL:         alertURL(r.EntryURL),
		SeadexTags:       logattr.Cap(strings.Join(append([]string{statusWord(r.Action)}, r.Tags...), " · ")),
	}
	if r.Season != 0 {
		l.Season = strconv.Itoa(r.Season)
	}
	if r.Class == Unverifiable {
		l.Cause, l.Order = logattr.Cap(r.Cause), logattr.Cap(r.Order)
	}
	return l
}

// maxAlertTextBytes and maxAlertURLBytes bound a label interpolated into a
// receiver's message, far below logattr.MaxBytes.
const (
	maxAlertTextBytes = 512
	maxAlertURLBytes  = 256
)

// mdTextEscaper neutralizes the characters untrusted text must not carry into
// a Markdown message body. CR and LF become spaces: the body is one line, and
// a newline re-opens the line-start constructs inline escaping cannot reach.
var mdTextEscaper = strings.NewReplacer(
	"\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]",
	"(", "\\(", ")", "\\)", "~", "\\~", "|", "\\|",
	"\r", " ", "\n", " ",
)

// alertText is the Markdown-safe label form of untrusted text, at most
// maxAlertTextBytes.
func alertText(s string) string {
	capped := rebound(logattr.Cap(s), maxAlertTextBytes)
	return trimOrphanedEscape(rebound(mdTextEscaper.Replace(capped), maxAlertTextBytes))
}

// alertURL is the link-destination-safe label form of an untrusted URL, at most
// maxAlertURLBytes.
func alertURL(s string) string {
	return rebound(logattr.EscapeLinkDestination(logattr.Cap(s)), maxAlertURLBytes)
}

func rebound(s string, budget int) string {
	text, _ := textsafe.SanitizeCapped(s, budget, logattr.TruncMarker)
	return text
}

// trimOrphanedEscape drops a trailing backslash the cut separated from the
// character it escaped.
func trimOrphanedEscape(s string) string {
	body, truncated := strings.CutSuffix(s, logattr.TruncMarker)
	if !truncated {
		return s
	}
	run := len(body) - len(strings.TrimRight(body, `\`))
	if run%2 == 1 {
		body = body[:len(body)-1]
	}
	return body + logattr.TruncMarker
}
