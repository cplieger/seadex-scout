//go:build functional || seadex_scout_e2e

package fakeup_test

import (
	"bytes"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/arrapi/v4"
	"github.com/cplieger/arrapi/v4/radarr"
	"github.com/cplieger/arrapi/v4/sonarr"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/seadex-scout/internal/anilist"
	"github.com/cplieger/seadex-scout/internal/fakeup"
	"github.com/cplieger/seadex-scout/internal/mapping"
	"github.com/cplieger/seadex-scout/internal/seadexapi"
)

const hash = "0123456789abcdef0123456789abcdef01234567"

func start(t *testing.T) *fakeup.Fakes {
	t.Helper()
	f := fakeup.Start()
	t.Cleanup(f.Close)
	return f
}

// TestFakesServeTheRealClients reads each fake through the client the app
// uses, so a fake that drifts from its upstream's wire shape fails here.
func TestFakesServeTheRealClients(t *testing.T) {
	f := start(t)
	updated := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := f.SeaDex.Set(fakeup.SeaDexState{Entries: []fakeup.SeaDexEntry{
		{AniListID: 1, Updated: updated, Notes: "the best", Torrents: []fakeup.SeaDexTorrent{{
			ReleaseGroup: "Group", Tracker: "Nyaa", InfoHash: hash, URL: "https://nyaa.si/view/1", IsBest: true,
			Files: []fakeup.SeaDexFile{{Name: "Show - 01.mkv", Length: 100}},
		}}},
		{AniListID: 2, Updated: updated.Add(time.Hour)},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := f.AniList.Set(fakeup.AniListState{Media: []fakeup.AniListMedia{{ID: 1, Romaji: "Show", Format: "TV", Year: 2020}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.Sonarr.Set(fakeup.SonarrState{
		APIKey: "test-key",
		Series: []fakeup.Series{{ID: 7, Title: "Show", TVDBID: 70, Year: 2020, Files: []fakeup.ArrFile{
			{Path: "Show/Show - 01.mkv", Group: "Group", Season: 1, Episodes: []int{1}, Size: 100},
		}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.Radarr.Set(fakeup.RadarrState{Movies: []fakeup.Movie{
		{ID: 9, Title: "Film", TMDBID: 90, Year: 2021, File: &fakeup.ArrFile{Path: "Film/Film.mkv", Size: 200}},
		{ID: 10, Title: "Wanted", TMDBID: 100},
	}}); err != nil {
		t.Fatal(err)
	}

	t.Run("seadex", func(t *testing.T) {
		c := seadexapi.NewClient(&http.Client{Timeout: 10 * time.Second}, f.SeaDex.URL())
		got, err := c.FetchEntries(t.Context(), seadexapi.Options{Mode: seadexapi.FetchFull})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].AniListID != 1 || got[0].Notes != "the best" || len(got[0].Torrents) != 1 ||
			got[0].Torrents[0].InfoHash != hash || !got[0].Torrents[0].IsBest || got[1].AniListID != 2 {
			t.Errorf("FetchFull = %+v", got)
		}
		window, err := c.FetchEntries(t.Context(), seadexapi.Options{Mode: seadexapi.FetchWindow, Since: updated})
		if err != nil || len(window) != 1 || window[0].AniListID != 2 {
			t.Errorf("FetchWindow since the first entry's update = %+v, %v; want entry 2 alone", window, err)
		}
		ids, err := c.FetchEntries(t.Context(), seadexapi.Options{Mode: seadexapi.FetchIDs, AniListIDs: []int{1}})
		if err != nil || len(ids) != 1 || ids[0].AniListID != 1 {
			t.Errorf("FetchIDs [1] = %+v, %v; want entry 1 alone", ids, err)
		}
	})
	t.Run("anilist", func(t *testing.T) {
		c := anilist.NewClient(&http.Client{Timeout: 10 * time.Second}, f.AniList.URL(), anilist.WithRate(6000))
		m, err := c.Fetch(t.Context(), 1)
		if err != nil || m.Format != "TV" || m.Year != 2020 || len(m.Titles) == 0 || m.Titles[0] != "Show" {
			t.Errorf("Fetch(1) = %+v, %v", m, err)
		}
		if _, err := c.Fetch(t.Context(), 3); !errors.Is(err, anilist.ErrNotFound) {
			t.Errorf("Fetch(3) error = %v, want ErrNotFound", err)
		}
	})
	t.Run("animap", func(t *testing.T) {
		src := mapread.Source{Repo: mapping.DefaultRepo, Base: f.Animap.URL()}
		rel, err := src.Latest(t.Context(), f.Animap.Client())
		if err != nil || rel.Tag != fakeup.DefaultAnimapTag {
			t.Fatalf("Latest = %+v, %v; want tag %s", rel, err, fakeup.DefaultAnimapTag)
		}
		doc := &mapread.Document{Anime: []mapread.Anime{{AniDBID: 11, TVDBID: 110}}}
		if err := f.Animap.Set(fakeup.AnimapState{Document: doc, Tag: "v2026.11.01"}); err != nil {
			t.Fatal(err)
		}
		rel, err = src.Latest(t.Context(), f.Animap.Client())
		if err != nil || rel.Tag != "v2026.11.01" {
			t.Fatalf("Latest after the PUT = %+v, %v", rel, err)
		}
		got, err := rel.Fetch(t.Context(), f.Animap.Client(), mapread.Limits{})
		if err != nil || len(got.Document.Anime) != 1 || got.Document.Anime[0].TVDBID != 110 {
			t.Errorf("Fetch = %+v, %v", got.Document, err)
		}
	})
	t.Run("sonarr", func(t *testing.T) {
		c, err := sonarr.New(f.Sonarr.URL(), masked.NewSecret("test-key"), sonarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		series, err := c.Series(t.Context())
		if err != nil || len(series) != 1 || series[0].ID != 7 || series[0].IDs.TVDB != 70 || series[0].FileCount != 1 {
			t.Fatalf("Series = %+v, %v", series, err)
		}
		files, err := c.EpisodeFiles(t.Context(), 7)
		if err != nil || len(files) != 1 || files[0].ReleaseGroup != "Group" || files[0].Season != 1 || files[0].Size != 100 {
			t.Errorf("EpisodeFiles(7) = %+v, %v", files, err)
		}
		if _, found, err := c.SeriesByID(t.Context(), 8); err != nil || found {
			t.Errorf("SeriesByID(8) = found %v, %v; want the arr's own not found", found, err)
		}
	})
	t.Run("radarr", func(t *testing.T) {
		c, err := radarr.New(f.Radarr.URL(), masked.NewSecret("any-key"), radarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		movies, err := c.Movies(t.Context())
		if err != nil || len(movies) != 2 || movies[0].File == nil || movies[0].File.Size != 200 || movies[1].HasFile {
			t.Errorf("Movies = %+v, %v", movies, err)
		}
	})
}

// TestControl drives what each fake answers through its control endpoint,
// as a test in another process does.
func TestControl(t *testing.T) {
	f := start(t)
	put := func(t *testing.T, url, body string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, url+fakeup.ControlPath, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	sonarrClient := func(t *testing.T, key masked.Secret) *sonarr.Client {
		t.Helper()
		c, err := sonarr.New(f.Sonarr.URL(), key, sonarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}

	t.Run("a put state is what the fake answers", func(t *testing.T) {
		if code := put(t, f.Sonarr.URL(), `{"series":[{"id":3,"title":"Put","tvdbId":30,"files":[]}]}`); code != http.StatusNoContent {
			t.Fatalf("PUT = %d, want 204", code)
		}
		series, err := sonarrClient(t, masked.NewSecret("k")).Series(t.Context())
		if err != nil || len(series) != 1 || series[0].Title != "Put" {
			t.Errorf("Series after the PUT = %+v, %v", series, err)
		}
	})
	t.Run("a state with an unknown member is refused and the old one kept", func(t *testing.T) {
		if code := put(t, f.Sonarr.URL(), `{"series":[],"seriez":[]}`); code != http.StatusBadRequest {
			t.Errorf("PUT with an unknown member = %d, want 400", code)
		}
		if code := put(t, f.Sonarr.URL(), `{"series":[]} {}`); code != http.StatusBadRequest {
			t.Errorf("PUT with trailing data = %d, want 400", code)
		}
		if series, err := sonarrClient(t, masked.NewSecret("k")).Series(t.Context()); err != nil || len(series) != 1 {
			t.Errorf("Series after the refused PUTs = %+v, %v; want the earlier state", series, err)
		}
	})
	t.Run("a wrong api key is the arr's 401", func(t *testing.T) {
		if code := put(t, f.Sonarr.URL(), `{"series":[],"apiKey":"right-key"}`); code != http.StatusNoContent {
			t.Fatalf("PUT = %d", code)
		}
		_, err := sonarrClient(t, masked.NewSecret("wrong-key")).Series(t.Context())
		var se *arrapi.StatusError
		if !errors.As(err, &se) || se.Code != http.StatusUnauthorized {
			t.Errorf("Series with a wrong key = %v, want a 401 StatusError", err)
		}
		if _, err := sonarrClient(t, masked.NewSecret("right-key")).Series(t.Context()); err != nil {
			t.Errorf("Series with the right key = %v", err)
		}
	})
	t.Run("a status fails the list", func(t *testing.T) {
		if code := put(t, f.Radarr.URL(), `{"movies":[],"status":503}`); code != http.StatusNoContent {
			t.Fatalf("PUT = %d", code)
		}
		c, err := radarr.New(f.Radarr.URL(), masked.NewSecret("k"), radarr.WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var se *arrapi.StatusError
		if _, err := c.Movies(t.Context()); !errors.As(err, &se) || se.Code != http.StatusServiceUnavailable {
			t.Errorf("Movies = %v, want a 503 StatusError", err)
		}
		if err := f.SeaDex.Set(fakeup.SeaDexState{Status: http.StatusBadGateway}); err != nil {
			t.Fatal(err)
		}
		sc := seadexapi.NewClient(&http.Client{Timeout: 10 * time.Second}, f.SeaDex.URL())
		if _, err := sc.CountWindow(t.Context(), time.Now()); err == nil {
			t.Error("CountWindow against a failing SeaDex succeeded")
		}
	})
	t.Run("a delay outlasts the client's timeout and ends with the request", func(t *testing.T) {
		delayed := fakeup.Start()
		if err := delayed.Sonarr.Set(fakeup.SonarrState{DelayMS: 5000}); err != nil {
			t.Fatal(err)
		}
		c, err := sonarr.New(delayed.Sonarr.URL(), masked.NewSecret("k"), sonarr.WithMaxAttempts(1), sonarr.WithTimeout(100*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		began := time.Now()
		if _, err := c.Series(t.Context()); err == nil {
			t.Error("Series against a delayed Sonarr succeeded")
		}
		if d := time.Since(began); d > 3*time.Second {
			t.Errorf("the timed-out read took %v; the fake held it past the client's deadline", d)
		}
		began = time.Now()
		delayed.Close()
		if d := time.Since(began); d > 3*time.Second {
			t.Errorf("Close took %v; the abandoned request was held for its whole delay", d)
		}
	})
	t.Run("get answers the state", func(t *testing.T) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.AniList.URL()+fakeup.ControlPath, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.AniList.Set(fakeup.AniListState{Media: []fakeup.AniListMedia{{ID: 5, Romaji: "Five", Format: "TV"}}}); err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		if resp.StatusCode != http.StatusOK || !bytes.Contains(b.Bytes(), []byte(`"romaji":"Five"`)) {
			t.Errorf("GET = %d %s", resp.StatusCode, b.String())
		}
	})
}
