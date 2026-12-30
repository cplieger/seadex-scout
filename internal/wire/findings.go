package wire

import (
	"errors"
	"strings"
	"time"
)

// FindingID is a finding's id, which its series and its alert carry as the
// label finding.
type FindingID string

// Bytes bounds a FindingID for the generated decoder and the binder.
func (FindingID) Bytes() (lo, hi int) { return 12, 12 }

// UnmarshalText accepts only the one form of a FindingID: 12 lowercase
// hexadecimal characters.
func (f *FindingID) UnmarshalText(text []byte) error {
	if len(text) != 12 || strings.Trim(string(text), "0123456789abcdef") != "" {
		return errors.New("a finding's id is 12 lowercase hexadecimal characters")
	}
	*f = FindingID(text)
	return nil
}

// FindingParams is GET /api/findings/{finding}'s path.
type FindingParams struct {
	Finding FindingID `json:"finding"`
}

// Finding is GET /api/findings/{finding}'s answer: one finding the alerts told
// of, with the facts as they were at AnnouncedAt. ResolvedAt is absent while it
// is open. Action says what was better, PlaceCause and OrderName why a
// copy in another episode order could not be compared. HeldGroups are the groups the copy
// held, RecommendedGroup the one SeaDex recommends, and Tags what its release
// is: a newer revision's name, its kind, its resolution and dual-audio. Season
// is absent for a film, and Links are the releases' tracker pages.
type Finding struct {
	AnnouncedAt      time.Time     `json:"announced_at"`
	ResolvedAt       *time.Time    `json:"resolved_at,omitempty"`
	Finding          FindingID     `json:"finding"`
	Arr              Arr           `json:"arr"`
	Title            string        `json:"title"`
	Action           Action        `json:"action"`
	PlaceCause       PlaceCause    `json:"place_cause,omitzero"`
	OrderName        string        `json:"order_name,omitzero"`
	RecommendedGroup string        `json:"recommended_group"`
	SeaDexURL        string        `json:"seadex_url"`
	ArrURL           string        `json:"arr_url,omitzero"`
	HeldGroups       []string      `json:"held_groups"`
	Tags             []string      `json:"tags"`
	Links            []FindingLink `json:"links"`
	Envelope
	ALID   ALID    `json:"al_id"`
	Season SafeInt `json:"season,omitzero"`
}

// FindingLink is a tracker's page of a release the finding recommends.
type FindingLink struct {
	Tracker string `json:"tracker"`
	URL     string `json:"url"`
}
