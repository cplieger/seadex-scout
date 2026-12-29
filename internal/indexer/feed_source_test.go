package indexer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/seadex"
)

// sourceFixture loads a real SeaDex torrent file list from testdata/source.
func sourceFixture(t *testing.T, name string) []seadex.File {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "source", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var files []seadex.File
	if err := json.Unmarshal(raw, &files); err != nil {
		t.Fatal(err)
	}
	return files
}

// The regexps below port only the rules of Sonarr's QualityParser.cs a
// synthesized title can reach, at
// https://github.com/Sonarr/Sonarr/blob/5c6c271fdabaf3f6dda17511672f1f2ad7596ec5/src/NzbDrone.Core/Parser/QualityParser.cs
// (SourceRegex L17-L30 without its lookahead-only and exotic alternatives,
// ResolutionRegex L49, RemuxRegex L66).
var (
	sonarrSource     = regexp.MustCompile(`(?i)\b(?:(BluRay|Blu-Ray|HD-?DVD|BDMux|BD)|(WEB[-_. ]DL(?:mux)?|WEBDL)|(WebRip|Web-Rip|WEBMux)|(HDTV)|(BDRip|BDLight|BRRip)|(DVD|DVDRip))(?:\b|$|[ .])`)
	sonarrResolution = regexp.MustCompile(`(?i)\b(?:(480p|480i|640x480|848x480)|(576p)|(720p|1280x720|960p)|(1080p|1920x1080|1440p|FHD|1080i)|(2160p|3840x2160))\b`)
	sonarrRemux      = regexp.MustCompile(`(?i)(?:[_. ]|\d{4}p-)(?:(?:BD|UHD)[-_. ]?)?Remux\b|(?:(?:BD|UHD)[-_. ]?)?Remux[_. ]\d{4}p`)
)

// sonarrReads is the quality name Sonarr's ParseQualityName gives title, by the
// ported rules: the LAST source match decides (L114-L115), then the per-source
// resolution branches (L129-L289), a Remux with no source (L320-L347), and a
// bare resolution reading as HDTV (L464-L496).
func sonarrReads(title string) string {
	name := strings.TrimSpace(strings.ReplaceAll(title, "_", " "))
	res := ""
	if m := sonarrResolution.FindStringSubmatch(name); m != nil {
		for i, r := range m[1:] {
			if r != "" {
				res = [...]string{"480p", "576p", "720p", "1080p", "2160p"}[i]
			}
		}
	}
	remux := sonarrRemux.MatchString(name)
	family := -1
	matches := sonarrSource.FindAllStringSubmatchIndex(name, -1)
	if len(matches) > 0 {
		last := matches[len(matches)-1]
		for g := 1; g <= 6; g++ {
			if last[2*g] >= 0 {
				family = g
			}
		}
		// BD(?!$): a bare BD at the very end is no source (L18).
		if family == 1 && strings.EqualFold(name[last[2]:last[3]], "BD") && last[3] == len(name) {
			family = -1
		}
	}
	switch family {
	case 1:
		switch {
		case res == "2160p" && remux:
			return "Bluray-2160p Remux"
		case res == "2160p":
			return "Bluray-2160p"
		case res == "1080p" && remux:
			return "Bluray-1080p Remux"
		case res == "1080p":
			return "Bluray-1080p"
		case res == "576p":
			return "Bluray-576p"
		case res == "480p":
			return "Bluray-480p"
		case remux && res != "720p":
			return "Bluray-1080p Remux"
		}
		return "Bluray-720p"
	case 2:
		return byResolution(res, "WEBDL-", "WEBDL-480p")
	case 3:
		return byResolution(res, "WEBRip-", "WEBRip-480p")
	case 4:
		return byResolution(res, "HDTV-", "SDTV")
	case 5:
		if res == "720p" || res == "1080p" || res == "2160p" {
			return "Bluray-" + res
		}
		return "Bluray-480p"
	case 6:
		return "DVD"
	}
	if remux {
		switch res {
		case "480p":
			return "Bluray-480p"
		case "720p":
			return "Bluray-720p"
		case "1080p", "2160p":
			return "Bluray-" + res + " Remux"
		}
	}
	switch res {
	case "2160p", "1080p", "720p":
		return "HDTV-" + res
	case "480p", "576p":
		return "SDTV"
	}
	return "Unknown"
}

// byResolution names a 720p-or-higher reading prefix+res, else low.
func byResolution(res, prefix, low string) string {
	if res == "720p" || res == "1080p" || res == "2160p" {
		return prefix + res
	}
	return low
}

// TestSynthesizedTitlesCarrySource pins that a synthesized title names the
// release's source, Remux, codecs and bit depth when its real SeaDex file names
// show them, so Sonarr reads the release's own quality, and none when they do not.
func TestSynthesizedTitlesCarrySource(t *testing.T) {
	run := make([]int, 12)
	for i := range run {
		run[i] = i + 1
	}
	tests := []struct {
		name, fixture, group, title           string
		tags                                  []string
		season                                int
		want, wantTwin, wantSeasonTwin, reads string
	}{
		{
			name: "ZR Blu-ray Remux", fixture: "zr-1115428-files", group: "-ZR-",
			title: "Legend of the Galactic Heroes: Die Neue These", season: 4,
			want:           "Legend of the Galactic Heroes: Die Neue These S04 1080p BluRay Remux DTS [-ZR-]",
			wantTwin:       "Legend of the Galactic Heroes: Die Neue These S00E01-E12 1080p BluRay Remux DTS [-ZR-]",
			wantSeasonTwin: "Legend of the Galactic Heroes: Die Neue These S04E01-E12 1080p BluRay Remux DTS [-ZR-]",
			reads:          "Bluray-1080p Remux",
		},
		{
			// SeaDex's whole tag vocabulary names no source or Remux.
			name: "ZR with SeaDex tags", fixture: "zr-1115428-files", group: "-ZR-",
			title: "Legend of the Galactic Heroes: Die Neue These", season: 4,
			tags:           []string{"Broken", "HDR", "Dolby Vision", "Deband Recommended", "VFR"},
			want:           "Legend of the Galactic Heroes: Die Neue These S04 1080p BluRay Remux DTS [-ZR-]",
			wantTwin:       "Legend of the Galactic Heroes: Die Neue These S00E01-E12 1080p BluRay Remux DTS [-ZR-]",
			wantSeasonTwin: "Legend of the Galactic Heroes: Die Neue These S04E01-E12 1080p BluRay Remux DTS [-ZR-]",
			reads:          "Bluray-1080p Remux",
		},
		{
			name: "LostYears WEB", fixture: "lostyears-railgun-t", group: "LostYears",
			title: "A Certain Scientific Railgun T", season: 1,
			want:  "A Certain Scientific Railgun T S01 1080p WEB-DL x264 10bit AAC [LostYears]",
			reads: "WEBDL-1080p",
		},
		{
			name: "ZeroBuild WEBRip", fixture: "zerobuild-trigun", group: "ZeroBuild",
			title: "TRIGUN STAMPEDE", season: 1,
			want:           "TRIGUN STAMPEDE S01 1080p WEBRip x265 EAC3 [ZeroBuild]",
			wantTwin:       "TRIGUN STAMPEDE S00E01-E12 1080p WEBRip x265 EAC3 [ZeroBuild]",
			wantSeasonTwin: "TRIGUN STAMPEDE S01E01-E12 1080p WEBRip x265 EAC3 [ZeroBuild]",
			reads:          "WEBRip-1080p",
		},
		{
			name: "smol Blu-ray encode", fixture: "smol-monogatari-s08", group: "smol",
			title: "Monogatari", season: 8,
			want:           "Monogatari S08 1080p BluRay x265 Opus [smol]",
			wantTwin:       "Monogatari S00E01-E12 1080p BluRay x265 Opus [smol]",
			wantSeasonTwin: "Monogatari S08E01-E12 1080p BluRay x265 Opus [smol]",
			reads:          "Bluray-1080p",
		},
		{
			name: "xDTK HDTV", fixture: "xdtk-divine-gate", group: "xDTK",
			title: "Divine Gate", season: 1,
			want:  "Divine Gate S01 720p HDTV [xDTK]",
			reads: "HDTV-720p",
		},
		{
			name: "Pookie DVD", fixture: "pookie-air-gear", group: "Pookie",
			title: "Air Gear", season: 1,
			want:  "Air Gear S01 576p DVD x264 FLAC [Pookie]",
			reads: "DVD",
		},
		{
			name: "SubsPlease names no source", fixture: "subsplease-isekai-smartphone-s2", group: "SubsPlease",
			title: "Isekai wa Smartphone to Tomo ni", season: 2,
			want:  "Isekai wa Smartphone to Tomo ni S02 1080p [SubsPlease]",
			reads: "HDTV-1080p",
		},
		{
			name: "Tsundere BDRip with a WxH resolution", fixture: "tsundere-11-eyes", group: "Tsundere",
			title: "11 Eyes", season: 1,
			want:           "11 Eyes S01 1080p BluRay x264 10bit FLAC [Tsundere]",
			wantTwin:       "11 Eyes S00E01-E12 1080p BluRay x264 10bit FLAC [Tsundere]",
			wantSeasonTwin: "11 Eyes S01E01-E12 1080p BluRay x264 10bit FLAC [Tsundere]",
			reads:          "Bluray-1080p",
		},
		{
			// Sonarr would pick a resolution for a bare source (L163-L172), so
			// the source is left out; from Remux alone it reads no quality.
			name: "saberlion Remux with no resolution", fixture: "saberlion-bishounen-tanteidan", group: "saberlion",
			title: "Bishounen Tanteidan", season: 1,
			want:           "Bishounen Tanteidan S01 Remux FLAC [saberlion]",
			wantTwin:       "Bishounen Tanteidan S00E01-E12 Remux FLAC [saberlion]",
			wantSeasonTwin: "Bishounen Tanteidan S01E01-E12 Remux FLAC [saberlion]",
			reads:          "Unknown",
		},
		{
			name: "MTBB BD pack with a WEB OVA", fixture: "mtbb-kaguya-s2", group: "MTBB",
			title: "Kaguya-sama: Love Is War", season: 2,
			want:  "Kaguya-sama: Love Is War S02 1080p BluRay [MTBB]",
			reads: "Bluray-1080p",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tor := seadex.Torrent{Files: sourceFixture(t, tt.fixture), ReleaseGroup: tt.group, Tags: tt.tags}
			got := synthesizeTitle(&tor, &EntryInfo{TvdbID: routedTvdbID, Title: tt.title, Season: tt.season, SeasonKnown: true}, true)
			if got != tt.want {
				t.Errorf("synthesizeTitle = %q, want %q", got, tt.want)
			}
			if r := sonarrReads(got); r != tt.reads {
				t.Errorf("Sonarr reads %q as %q, want %q", got, r, tt.reads)
			}
			if tt.wantTwin == "" {
				return
			}
			for season, want := range map[int]string{0: tt.wantTwin, tt.season: tt.wantSeasonTwin} {
				info := EntryInfo{TvdbID: routedTvdbID, SeriesTitle: tt.title, TwinSeason: season, TwinEpisodes: run, TwinEntryEpisodes: 12}
				if season > 0 {
					// The scout stamps a regular-season twin only for a film, with no entry count.
					info.Kind, info.TwinEntryEpisodes = KindMovie, 0
				}
				twin := twinTitle(&tor, &info)
				if twin != want {
					t.Errorf("twinTitle(season %d) = %q, want %q", season, twin, want)
				}
				if r := sonarrReads(twin); r != tt.reads {
					t.Errorf("Sonarr reads twin %q as %q, want %q", twin, r, tt.reads)
				}
			}
		})
	}
}

// TestSonarrReadsBrief pins the test-only port against the readings Sonarr's
// parse API gave for the observed ZR release.
func TestSonarrReadsBrief(t *testing.T) {
	for title, want := range map[string]string{
		"Legend of the Galactic Heroes: Die Neue These S04E01-E12 1080p [-ZR-]":                                                                "HDTV-1080p",
		"[-ZR-] Legend of the Galactic Heroes: Die Neue These - Intrigue 2022 S01 [Blu-ray][MKV][h264][1080p Remux][PCM 2.0][Softsubs (-ZR-)]": "Bluray-1080p Remux",
	} {
		if got := sonarrReads(title); got != want {
			t.Errorf("sonarrReads(%q) = %q, want %q", title, got, want)
		}
	}
}
