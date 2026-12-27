//go:build functional || seadex_scout_e2e

package fakeup

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
)

// AniList fakes AniList's GraphQL endpoint for the two queries the app
// sends: one Media by id, and a Page of media by id set.
type AniList struct{ fake[AniListState] }

// AniListState is the AniList fake's media.
type AniListState struct {
	Media []AniListMedia `json:"media"`
	// Status, when non-zero, answers every query with it.
	Status int `json:"status,omitempty"`
}

// AniListMedia is one anime.
type AniListMedia struct {
	Romaji  string `json:"romaji"`
	English string `json:"english,omitempty"`
	Native  string `json:"native,omitempty"`
	// Format is AniList's MediaFormat member, such as TV or MOVIE.
	Format string `json:"format"`
	ID     int    `json:"id"`
	Year   int    `json:"year"`
}

func newAniList() *AniList {
	f := &AniList{}
	f.srv = httptest.NewServer(f.handler(serveAniList))
	return f
}

func serveAniList(w http.ResponseWriter, r *http.Request, s *AniListState) {
	var req struct {
		Variables struct {
			ID  *int  `json:"id"`
			IDs []int `json:"ids"`
		} `json:"variables"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if s.Status != 0 {
		http.Error(w, "anilist fake failure", s.Status)
		return
	}
	if req.Variables.ID == nil {
		list := []any{}
		for _, id := range req.Variables.IDs {
			if m, ok := s.find(id); ok {
				list = append(list, m.wire())
			}
		}
		writeJSON(w, "", map[string]any{gqlData: map[string]any{"Page": map[string]any{"media": list}}})
		return
	}
	m, ok := s.find(*req.Variables.ID)
	if !ok {
		writeJSON(w, "", map[string]any{
			gqlData:  map[string]any{"Media": nil},
			"errors": []map[string]any{{keyMessage: "Not Found.", "status": http.StatusNotFound}},
		})
		return
	}
	writeJSON(w, "", map[string]any{gqlData: map[string]any{"Media": m.wire()}})
}

// gqlData is a GraphQL answer's data member.
const gqlData = "data"

func (s *AniListState) find(id int) (AniListMedia, bool) {
	i := slices.IndexFunc(s.Media, func(m AniListMedia) bool { return m.ID == id })
	if i < 0 {
		return AniListMedia{}, false
	}
	return s.Media[i], true
}

// wire is m in the queries' selection: id, format, seasonYear,
// startDate.year and the three titles.
func (m *AniListMedia) wire() map[string]any {
	return map[string]any{
		"id": m.ID, "format": m.Format, "seasonYear": m.Year, "startDate": map[string]int{keyYear: m.Year},
		keyTitle: map[string]string{"romaji": m.Romaji, "english": m.English, "native": m.Native},
	}
}
