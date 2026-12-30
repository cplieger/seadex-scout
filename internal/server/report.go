package server

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/store"
)

// maxReportRuns keeps the link of an anime with many seasons short enough for GitHub.
const maxReportRuns = 30

// reportURL is animap's form for a wrong or missing match, filled in with the entry's
// address and, unless says is "", with what the map says of it now, above an empty line
// for the person. Their browser opens it; the server never fetches it.
func reportURL(id int, says string) string {
	v := url.Values{"template": {"mapping.yml"}, "anime": {"https://anilist.co/anime/" + strconv.Itoa(id)}}
	if says != "" {
		v.Set("wrong", "animap says: "+says+"\n\n")
	}
	return "https://github.com/cplieger/animap/issues/new?" + v.Encode()
}

// mapSays is what the stored map says of the entry id, in words: rec, with where its
// episodes land, or that the map does not have it. It is "" before a map is stored.
func (rd *Reads) mapSays(r *store.ReadTx, rec *mapping.Record, found bool) (string, error) {
	if !found {
		tag, err := rd.Inputs.MappingTag(r)
		if err != nil || tag == "" {
			return "", err
		}
		return "nothing about this entry.", nil
	}
	m, err := rd.Inputs.MappingFacts(r, rec)
	if err != nil {
		return "", err
	}
	return recordSays(rec, &m), nil
}

func recordSays(rec *mapping.Record, m *mapping.Mapping) string {
	var says []string
	if rec.SonarrRoute() {
		s := fmt.Sprintf("TheTVDB %d, ", rec.TvdbID)
		switch {
		case len(m.Placements) > 0 && m.PlacementsTvdb == rec.TvdbID:
			s += strings.Join(placeRuns(m.Placements), "; ")
		case rec.SeasonPresence() == mapping.SeasonPresent:
			s += fmt.Sprintf("season %d", rec.SeasonTvdb)
		default:
			s += "but not where each episode is"
		}
		says = append(says, s+".")
	}
	if n := len(rec.TmdbMovies); n > 0 {
		ids := make([]string, n)
		for i, id := range rec.TmdbMovies {
			ids[i] = strconv.Itoa(id)
		}
		says = append(says, "TMDB film "+strings.Join(ids, ", ")+".")
	}
	if len(says) == 0 {
		return "no place at TheTVDB or TMDB."
	}
	return strings.Join(says, " ")
}

// placeRuns is ps, which is sorted, as its unbroken runs of episodes.
func placeRuns(ps []mapping.Placement) []string {
	var runs []string
	for i := 0; i < len(ps); {
		j := i + 1
		for j < len(ps) && ps[j].Season == ps[i].Season && ps[j].Episode == ps[j-1].Episode+1 {
			j++
		}
		if len(runs) == maxReportRuns {
			return append(runs, "and more")
		}
		run := fmt.Sprintf("season %d, episode %d", ps[i].Season, ps[i].Episode)
		if j > i+1 {
			run = fmt.Sprintf("season %d, episodes %d to %d", ps[i].Season, ps[i].Episode, ps[j-1].Episode)
		}
		runs = append(runs, run)
		i = j
	}
	return runs
}
