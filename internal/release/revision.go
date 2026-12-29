package release

import (
	"encoding"
	"fmt"
	"strconv"
	"strings"

	"github.com/cplieger/releasename"
	"github.com/cplieger/releasename/upstream"
)

type revisionMarker uint8

const (
	// revisionUnknown means no revision evidence was read at all. It is the zero
	// value, so a reading nobody took never compares as an original release.
	revisionUnknown revisionMarker = iota
	// revisionNone means evidence was read and carries no revision token: an
	// original release, Version 1 in the arrs' numbering.
	revisionNone
	// revisionVersion means an explicit vN token (v0 to v9) and nothing else.
	revisionVersion
	// revisionRepack means a REPACK, REPACKn, RERIP or RERIPn word, with or
	// without a vN token.
	revisionRepack
	// revisionProper means a PROPER word, with or without a vN token, and no
	// repack word.
	revisionProper
)

// revisionMarkerNames is indexed by revisionMarker and is the persisted text of
// each marker.
var revisionMarkerNames = [...]string{
	revisionUnknown: "unknown",
	revisionNone:    "none",
	revisionVersion: "version",
	revisionRepack:  "repack",
	revisionProper:  "proper",
}

var (
	_ encoding.TextMarshaler   = revisionMarker(0)
	_ encoding.TextUnmarshaler = (*revisionMarker)(nil)
	_ fmt.Stringer             = Revision{}
)

// MarshalText renders the marker under its persisted name. It fails only for a
// value outside the declared constants.
func (m revisionMarker) MarshalText() ([]byte, error) {
	if int(m) >= len(revisionMarkerNames) {
		return nil, fmt.Errorf("release: revision marker %d is not a declared marker", m)
	}
	return []byte(revisionMarkerNames[m]), nil
}

// UnmarshalText decodes a persisted marker name. An unrecognized name decodes
// to revisionUnknown with a nil error: a decode error in a persisted snapshot
// quarantines the whole file, and an unknown reading never claims anything.
func (m *revisionMarker) UnmarshalText(text []byte) error {
	*m = revisionUnknown
	for marker, name := range revisionMarkerNames {
		if string(text) == name {
			*m = revisionMarker(marker)
			break
		}
	}
	return nil
}

// Revision is one release-revision reading in the arrs' numbering (Sonarr and
// Radarr's Revision.Version): an original release is Version 1, and a vN token,
// a PROPER or a REPACK raises it. The zero value is an unknown reading.
type Revision struct {
	Version int            `json:"version,omitempty"`
	Marker  revisionMarker `json:"marker,omitempty"`
}

// Known reports whether the reading rests on any evidence at all, including
// evidence of an original release.
func (r Revision) Known() bool { return r.Marker != revisionUnknown }

// Explicit reports whether the reading rests on a revision token rather than
// on the absence of one.
func (r Revision) Explicit() bool {
	switch r.Marker {
	case revisionVersion, revisionRepack, revisionProper:
		return true
	case revisionUnknown, revisionNone:
		return false
	default:
		return false
	}
}

// String renders the reading for logs and the report: "" for unknown, "v1" for
// an original release, "v2" for a version token, and the word in parentheses
// for a repack or proper ("v3 (repack)").
func (r Revision) String() string {
	version := "v" + strconv.Itoa(r.Version)
	switch r.Marker {
	case revisionNone, revisionVersion:
		return version
	case revisionRepack:
		return version + " (repack)"
	case revisionProper:
		return version + " (proper)"
	case revisionUnknown:
		return ""
	default:
		return ""
	}
}

// maxBracketVersion is the highest version the arrs read from a "[vN]" token,
// whose grammar takes a single digit.
const maxBracketVersion = 9

// Token renders an explicit reading as one release-title token the arrs read
// back at the same Version: "REPACK" or "REPACKn" for a repack, "PROPER" for a
// proper at 2, and "[vN]" otherwise. It is "" for a reading that is not
// explicit, or whose Version no single token spells.
func (r Revision) Token() string {
	if !r.Explicit() {
		return ""
	}
	switch {
	case r.Marker == revisionRepack && r.Version == 2:
		return "REPACK"
	case r.Marker == revisionRepack && r.Version > 2 && r.Version <= maxBracketVersion+1:
		return "REPACK" + strconv.Itoa(r.Version-1)
	case r.Marker == revisionProper && r.Version == 2:
		return "PROPER"
	case r.Version >= 0 && r.Version <= maxBracketVersion:
		return "[v" + strconv.Itoa(r.Version) + "]"
	default:
		return ""
	}
}

// ParseRevision reads the revision of one file name as the arr that holds it
// does: the first version token sets the version, a PROPER word then sets it to
// one more (or 2), and a repack word likewise and marks it a repack, so
// "REPACK2" is Version 3. Only the base name after the last '/' or '\' is read.
// A blank base name is an unknown reading; any other name with no token is an
// original release, Version 1.
func ParseRevision(name string, film bool) Revision {
	return ParseTitleRevision(name[strings.LastIndexAny(name, `/\`)+1:], film)
}

// ParseTitleRevision is ParseRevision over a whole release title: the arrs read
// a title as one string, so a '/' inside it ("Fate/Zero") is not a path
// separator there.
func ParseTitleRevision(title string, film bool) Revision {
	return revisionOf(title, upstream.Parse(title, grammar(film)).Revision)
}

// revisionOf is the reading of the revision tokens t that name states.
func revisionOf(name string, t releasename.Revision) Revision {
	if strings.TrimSpace(strings.ReplaceAll(name, "_", " ")) == "" {
		return Revision{}
	}
	rev, bumped := Revision{Version: 1, Marker: revisionNone}, 2
	if t.HasVersion {
		rev, bumped = Revision{Version: int(t.Version), Marker: revisionVersion}, int(t.Version)+1
	}
	switch {
	case t.Repack:
		rev = Revision{Version: bumped, Marker: revisionRepack}
	case t.Proper:
		rev = Revision{Version: bumped, Marker: revisionProper}
	}
	return rev
}

// ArrRevision converts the revision an arr recorded for a file (Sonarr and
// Radarr's Revision.Version and IsRepack) into a reading. A negative version is
// not a revision the arrs produce and reads unknown.
func ArrRevision(version int, isRepack bool) Revision {
	switch {
	case version < 0:
		return Revision{}
	case isRepack:
		return Revision{Version: version, Marker: revisionRepack}
	case version == 1:
		return Revision{Version: 1, Marker: revisionNone}
	default:
		return Revision{Version: version, Marker: revisionVersion}
	}
}

// ExplicitRevision returns the newest explicit reading among names, or an
// unknown reading when none carries a token. It is the fallback for a library
// file whose arr recorded no revision: a renamed file loses its token, so a
// name without one is missing evidence there, not proof of an original.
func ExplicitRevision(film bool, names ...string) Revision {
	var newest Revision
	for _, name := range names {
		if rev := ParseRevision(name, film); rev.Explicit() && (!newest.Known() || newer(rev, newest)) {
			newest = rev
		}
	}
	return newest
}

// NewestRevision returns the highest Version among revs, ties going to the
// higher marker. It is unknown when revs is empty or any reading is unknown,
// because the unread one could be newer.
func NewestRevision(revs ...Revision) Revision {
	if len(revs) == 0 {
		return Revision{}
	}
	newest := revs[0]
	for _, rev := range revs {
		if !rev.Known() {
			return Revision{}
		}
		if newer(rev, newest) {
			newest = rev
		}
	}
	return newest
}

// RevisionBehind reports whether a held reading is provably older than a listed
// one. It is the only way a revision can change a verdict: missing evidence on
// either side, or a listing that carries no token, never claims.
func RevisionBehind(held, listed Revision) bool {
	return held.Known() && listed.Explicit() && held.Version < listed.Version
}

// newer orders two readings by Version, then by marker.
func newer(a, b Revision) bool {
	if a.Version != b.Version {
		return a.Version > b.Version
	}
	return a.Marker > b.Marker
}
