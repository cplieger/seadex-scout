package indexer

import (
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/seadex"
)

func TestFeedPublishedLine(t *testing.T) {
	entries := []seadex.Entry{
		nyaaEntry(7, 42, true, "Show - S01E01 (1080p) [G].mkv"),
		nyaaEntry(8, 43, true, "Other - S01E01 (1080p) [G].mkv"),
	}
	published := func(t *testing.T, rec *capture.Recorder) {
		t.Helper()
		if n := rec.CountLevel(slog.LevelInfo, "feed.journal.published"); n != 1 {
			t.Fatalf("'feed published' at INFO = %d, want 1; log:\n%s", n, strings.Join(rec.Messages(), "\n"))
		}
	}
	attr := func(t *testing.T, rec *capture.Recorder, key capture.AttrName, want string) {
		t.Helper()
		if got, ok := rec.AttrValueExact("feed.journal.published", key); !ok || got != want {
			t.Errorf("feed published %s = %q (found=%v), want %q", key, got, ok, want)
		}
	}

	t.Run("a baseline names its forfeited count and adds nothing", func(t *testing.T) {
		log, rec := capture.New()
		path := filepath.Join(t.TempDir(), "feed")
		if err := newLoggedTestWriter(t, path, log).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		published(t, rec)
		forfeited := len(readSnapshotFile(t, path).Published)
		if forfeited == 0 {
			t.Fatal("the baseline forfeited nothing")
		}
		attr(t, rec, "forfeited", strconv.Itoa(forfeited))
		attr(t, rec, "nyaa_new", "0")
		attr(t, rec, "ab_new", "0")
	})
	t.Run("a publish that adds items names them per tracker", func(t *testing.T) {
		log, rec := capture.New()
		path := filepath.Join(t.TempDir(), "feed")
		seedEmptyFeed(t, path)
		if err := newLoggedTestWriter(t, path, log).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		published(t, rec)
		attr(t, rec, "nyaa_new", "2")
		attr(t, rec, "ab_new", "0")
		attr(t, rec, "ab_held", "0")
		attr(t, rec, "forfeited", "0")
	})
	t.Run("an AnimeBytes release held for its passkey counts as held, a passkey one as new", func(t *testing.T) {
		mixed := []seadex.Entry{{
			AniListID: 9,
			Torrents: []seadex.Torrent{
				{
					Tracker: "AB", URL: "/torrents.php?id=1&torrentid=123", IsBest: true,
					Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
				},
				{
					Tracker: "Nyaa", URL: "https://nyaa.si/view/42", IsBest: true,
					Files: []seadex.File{{Length: 1, Name: "Show - S01E01 (1080p) [G].mkv"}},
				},
			},
		}}
		cfg := func(path, passkey string) *FeedWriterConfig {
			return onStore(t, path, &FeedWriterConfig{Upstreams: on(UpstreamConfig{NyaaTorznabURL: "http://prowlarr/1/api", ABTorznabURL: "http://prowlarr/2/api", ABPasskey: passkey})})
		}
		path := filepath.Join(t.TempDir(), "feed")
		seedEmptyFeed(t, path)
		log, rec := capture.New()
		if err := NewFeedWriter(cfg(path, ""), log, nil).rebuild(t.Context(), mixed, FeedInfo{}); err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		published(t, rec)
		attr(t, rec, "nyaa_new", "1")
		attr(t, rec, "ab_new", "0")
		attr(t, rec, "ab_held", "1")

		log, rec = capture.New()
		if err := NewFeedWriter(cfg(path, "test-passkey"), log, nil).rebuild(t.Context(), mixed, FeedInfo{}); err != nil {
			t.Fatalf("Rebuild with the passkey: %v", err)
		}
		published(t, rec)
		attr(t, rec, "nyaa_new", "0")
		attr(t, rec, "ab_new", "1")
		attr(t, rec, "ab_held", "0")
	})
	t.Run("a publish that adds and forfeits nothing logs no feed published", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "feed")
		seedEmptyFeed(t, path)
		if err := newTestWriter(t, path, "", false).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
			t.Fatalf("first Rebuild: %v", err)
		}
		log, rec := capture.New()
		if err := newLoggedTestWriter(t, path, log).rebuild(t.Context(), entries, FeedInfo{}); err != nil {
			t.Fatalf("second Rebuild: %v", err)
		}
		if n := rec.CountExact("feed.journal.published"); n != 0 {
			t.Errorf("'feed published' = %d, want 0 for a publish with nothing new", n)
		}
	})
	t.Run("no pass writes the v2 snapshot or baseline lines", func(t *testing.T) {
		log, rec := capture.New()
		path := filepath.Join(t.TempDir(), "feed")
		w := newLoggedTestWriter(t, path, log)
		for range 2 {
			if err := w.rebuild(t.Context(), entries, FeedInfo{}); err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
		}
		for _, msg := range []string{"indexer feed snapshot written", "indexer feed journal baselined"} {
			if rec.Contains(msg) {
				t.Errorf("a pass logged %q, which v3 replaces with 'feed published'", msg)
			}
		}
	})
}
