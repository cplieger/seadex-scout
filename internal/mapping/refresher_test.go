package mapping

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/animap/mapread"
	"github.com/cplieger/go/callgate"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpclient/v2"
)

// TestLoader_refreshCache_aRetried503RefusesNothing pins the refresh's tries:
// a 503 from the asset is asked again, and one that never clears fails the
// refresh without recording a refusal.
func TestLoader_refreshCache_aRetried503RefusesNothing(t *testing.T) {
	body := entriesBody(t, entry{AniList: 42, Type: "tv", TVDB: 100, Lands: targets(at(1, 1))})
	unavailable := func(failures int64) func(*release) {
		var n atomic.Int64
		return func(r *release) {
			r.asset = func(w http.ResponseWriter, req *http.Request) bool {
				if !strings.HasSuffix(req.URL.Path, "/animap.json") || n.Add(1) > failures {
					return false
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				return true
			}
		}
	}
	t.Run("two 503s then the asset loads", func(t *testing.T) {
		t.Parallel()
		rel := newRelease(t, testTag, body)
		rel.edit(unavailable(2))
		next, err := rel.loader().refreshCache(t.Context(), staleCache("v2026.10.16"))
		if err != nil {
			t.Fatalf("refreshCache error: %v", err)
		}
		if rel.downloads() != 3 || next.Tag != testTag || next.RefusedTag != "" {
			t.Errorf("downloads %d, tag %q, refused %q, want three tries and %q loaded", rel.downloads(), next.Tag, next.RefusedTag, testTag)
		}
	})
	t.Run("a 503 on every try refuses nothing", func(t *testing.T) {
		t.Parallel()
		rel := newRelease(t, testTag, body)
		rel.edit(unavailable(1 << 30))
		prev := staleCache("v2026.10.16")
		next, err := rel.loader().refreshCache(t.Context(), prev)
		stale, ok := errors.AsType[*StaleMapError](err)
		if !ok || stale.msg != reasonFetchFailed || mapread.Refusal(err) != nil {
			t.Fatalf("refreshCache error = %v, want a %q *StaleMapError that is no refusal", err, reasonFetchFailed)
		}
		if rel.downloads() != 3 || next.Tag != prev.Tag || next.RefusedTag != "" || next.RefusedBy != (Reader{}) {
			t.Errorf("downloads %d, tag %q, refusal %q by %+v, want three tries, the kept tag and no refusal", rel.downloads(), next.Tag, next.RefusedTag, next.RefusedBy)
		}
	})
}

// TestLoader_refreshCache_provenanceIsARefusal pins mapread's provenance
// rule: a release its publishing workflow did not make is refused before the
// asset is read, recorded under the current reader and not asked again.
func TestLoader_refreshCache_provenanceIsARefusal(t *testing.T) {
	rel := newRelease(t, testTag, entriesBody(t, seriesEntries(1)...))
	rel.edit(func(r *release) { r.author = "someone" })
	l := rel.loader()
	next, err := l.refreshCache(t.Context(), staleCache("v2026.10.16"))
	if !errors.Is(err, mapread.ErrProvenance) {
		t.Fatalf("refreshCache error = %v, want mapread.ErrProvenance", err)
	}
	if rel.downloads() != 0 || next.RefusedTag != testTag || next.RefusedReason != "refresh provenance refused" || next.RefusedBy != l.reader() {
		t.Errorf("downloads %d, refusal %q (%q) by %+v, want none and the provenance refusal by %+v", rel.downloads(), next.RefusedTag, next.RefusedReason, next.RefusedBy, l.reader())
	}
	before := len(rel.paths())
	if _, err := l.refreshCache(t.Context(), &next); err == nil {
		t.Fatal("second refreshCache = nil error, want the kept refusal")
	}
	if got := rel.paths()[before:]; len(got) != 1 {
		t.Errorf("second refresh requests = %v, want only the latest-release check", got)
	}
}

// TestLoader_refreshCache_anEmptyCacheKeepsItsRefusal pins heldOf on an
// empty cache: a latest release this reader refused is not downloaded again,
// and the refresh fails naming the recorded reason.
func TestLoader_refreshCache_anEmptyCacheKeepsItsRefusal(t *testing.T) {
	rel := newRelease(t, testTag, entriesBody(t, seriesEntries(1)...))
	l := rel.loader()
	prev := &Cache{RefusedTag: testTag, RefusedReason: "refresh checksum mismatch", RefusedBy: l.reader()}
	_, err := l.refreshCache(t.Context(), prev)
	if err == nil || !strings.Contains(err.Error(), "refresh checksum mismatch and no cache available") {
		t.Errorf("refreshCache error = %v, want the no-cache error naming the recorded reason", err)
	}
	if got := rel.paths(); len(got) != 1 || rel.downloads() != 0 {
		t.Errorf("requests = %v, downloads %d, want only the latest-release check", got, rel.downloads())
	}
}

// TestLoader_refreshCache_aNewBuildRetriesARefusal pins Reader.Build: a
// refusal recorded by another build is downloaded once more, and one by this
// build is not.
func TestLoader_refreshCache_aNewBuildRetriesARefusal(t *testing.T) {
	body := entriesBody(t, seriesEntries(1)...)
	for name, tc := range map[string]struct {
		refusedBuild string
		downloads    int
	}{
		"another build": {refusedBuild: "v3.0.0-dev.1", downloads: 1},
		"this build":    {refusedBuild: "v3.0.0-dev.2"},
	} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, testTag, body)
			l := rel.loader(WithBuild("v3.0.0-dev.2"))
			by := l.reader()
			by.Build = tc.refusedBuild
			prev := staleCache("v2026.10.16")
			prev.RefusedTag, prev.RefusedReason, prev.RefusedBy = testTag, "refresh invalid document", by
			if _, _ = l.refreshCache(t.Context(), prev); rel.downloads() != tc.downloads {
				t.Errorf("downloads = %d, want %d", rel.downloads(), tc.downloads)
			}
		})
	}
}

// TestLoader_refreshCache_aNewBuildReadsTheSameReleaseAgain: what a record says is
// worked out by the build, so another build's records are replaced under the same
// tag, however fresh the last check was, and this build's are not.
func TestLoader_refreshCache_aNewBuildReadsTheSameReleaseAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		readBy    string
		downloads int
	}{"another build": {"v3.0.0-dev.1", 1}, "this build": {"v3.0.0-dev.2", 0}} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, testTag, entriesBody(t, seriesEntries(1)...))
			prev := staleCache(testTag)
			prev.FetchedAt, prev.Build = time.Now(), tc.readBy
			next, err := rel.loader(WithBuild("v3.0.0-dev.2")).refreshCache(t.Context(), prev)
			if err != nil || rel.downloads() != tc.downloads || next.Build != "v3.0.0-dev.2" || next.Tag != testTag {
				t.Errorf("%v, downloads %d, read by %q, tag %q; want %d by this build", err, rel.downloads(), next.Build, next.Tag, tc.downloads)
			}
		})
	}
}

// TestLoader_refreshCache_theProjectionRefusesAsABuild pins the loader's own
// acceptance step: a document the projection refuses is a refusal recorded
// under the current reader, with the projection's stale_reason.
func TestLoader_refreshCache_theProjectionRefusesAsABuild(t *testing.T) {
	anime := []mapread.Anime{{AniDBID: 1, Type: "TV", TVDBID: 1, Last: mapread.Last{Regular: 1}, Episodes: []mapread.Run{regular(1, 1, targets(at(1, 1)))}}}
	for aid := 2; aid <= 3; aid++ {
		anime = append(anime, mapread.Anime{AniDBID: aid, Type: "TV", TVDBID: aid, Last: mapread.Last{Regular: maxAnimeEpisodes / 2}})
	}
	doc := document(anime, []mapread.Entry{{AniListID: 1, Type: "TV", Parts: []mapread.Part{{AniDBID: 1, Kind: mapread.Regular}}}})
	rel := newRelease(t, testTag, encode(t, doc))
	l := rel.loader()
	next, err := l.refreshCache(t.Context(), staleCache("v2026.10.16"))
	if !errors.Is(err, mapread.ErrBuild) || !errors.Is(err, mapread.ErrTooLarge) {
		t.Fatalf("refreshCache error = %v, want mapread.ErrBuild over mapread.ErrTooLarge", err)
	}
	if next.RefusedTag != testTag || next.RefusedReason != "refresh exceeded size cap" || next.RefusedBy != l.reader() {
		t.Errorf("refusal %q (%q) by %+v, want the size-cap refusal by %+v", next.RefusedTag, next.RefusedReason, next.RefusedBy, l.reader())
	}
}

// TestLoader_refreshCache_aRateLimitHoldsTheGate pins the wait on a rate
// limit: the answer is not asked again, and the gate over the loader's
// client holds for its Retry-After.
func TestLoader_refreshCache_aRateLimitHoldsTheGate(t *testing.T) {
	rel := newRelease(t, testTag, nil)
	rel.edit(func(r *release) {
		r.latest = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	dests, _ := callgate.ParseDestinations([]string{rel.srv.URL + "/"})
	g, err := callgate.New(callgate.Config{
		Service: "github", Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler), Destinations: dests,
		Classify: func(err error) callgate.Answer {
			if he, ok := errors.AsType[*httpclient.StatusError](err); ok && he.Code == http.StatusTooManyRequests {
				return callgate.Answer{Kind: callgate.Limited, Status: he.Code, RetryAfter: he.RetryAfter()}
			}
			return callgate.Answer{Kind: callgate.OK}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := rel.srv.Client()
	client.Transport = g.Wrap(client.Transport)
	start := time.Now()
	l := NewLoader(client, rel.source(), WithLogger(discardLogger()), WithBinding(g.Bind(t.Context(), masked.Secret{})))
	if _, err := l.refreshCache(t.Context(), &Cache{}); err == nil {
		t.Fatal("refreshCache on a 429 = nil error")
	}
	if _, err := l.refreshCache(t.Context(), &Cache{}); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("refreshCache while held = %v, want upstream_held", err)
	}
	if got := len(rel.paths()); got != 1 {
		t.Errorf("requests = %d, want 1: a rate limit is not asked again", got)
	}
	if until := g.State().Until; until.Before(start.Add(119*time.Second)) || until.After(time.Now().Add(121*time.Second)) {
		t.Errorf("gate held until %v, want about 120s after %v", until, start)
	}
}

// TestLoader_refreshCache_aForbiddenRateLimitHoldsTheGate is the 403 GitHub
// answers a spent quota with: asked once, the gate held for mapread's hint,
// read off the refresh's own error as the GitHub gate's classifier reads it.
func TestLoader_refreshCache_aForbiddenRateLimitHoldsTheGate(t *testing.T) {
	rel := newRelease(t, testTag, nil)
	rel.edit(func(r *release) {
		r.latest = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusForbidden)
		}
	})
	dests, _ := callgate.ParseDestinations([]string{rel.srv.URL + "/"})
	g, err := callgate.New(callgate.Config{
		Service: "github", Disables: noDisables{}, Logger: slog.New(slog.DiscardHandler), Destinations: dests,
		Classify: func(err error) callgate.Answer {
			if se, ok := errors.AsType[*mapread.StatusError](err); ok && se.RateLimited() {
				return callgate.Answer{Kind: callgate.Limited, Status: se.Code, RetryAfter: se.RetryAfterHint()}
			}
			return callgate.Answer{Kind: callgate.OK}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client := rel.srv.Client()
	client.Transport = g.Wrap(client.Transport)
	start := time.Now()
	l := NewLoader(client, rel.source(), WithLogger(discardLogger()), WithBinding(g.Bind(t.Context(), masked.Secret{})))
	if _, err := l.refreshCache(t.Context(), &Cache{}); err == nil {
		t.Fatal("refreshCache on a 403 rate limit = nil error")
	}
	if _, err := l.refreshCache(t.Context(), &Cache{}); !errors.Is(err, callgate.ErrHeld) {
		t.Errorf("refreshCache while held = %v, want upstream_held", err)
	}
	if got := len(rel.paths()); got != 1 {
		t.Errorf("requests = %d, want 1: a rate limit is not asked again", got)
	}
	wait := httpclient.RetryAfterCap
	if until := g.State().Until; until.Before(start.Add(wait-time.Second)) || until.After(time.Now().Add(wait+time.Second)) {
		t.Errorf("gate held until %v, want about %v after %v", until, wait, start)
	}
}
