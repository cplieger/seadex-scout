package main

import (
	"bytes"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/core/slogx/capture"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/seadex-scout/internal/arrcmd"
	"github.com/cplieger/seadex-scout/internal/grablog"
	"github.com/cplieger/seadex-scout/internal/logattr"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/view"
)

// hostileMark starts every hostile fixture value, so the test reads back
// exactly the attributes that carry one, whatever their case: a held group
// is stored folded.
const hostileMark = "Hostile"

func hostile(v string) bool {
	return strings.Contains(strings.ToLower(v), strings.ToLower(hostileMark))
}

// The upstream and user text TestLineSanitize feeds the daemon: titles with
// a newline and a bidi override, and group names over the 512-byte line
// cap.
var (
	hostileTitle     = hostileMark + " title\nlevel=ERROR msg=forged \u202Eevil"
	hostileBestGroup = hostileMark + " best " + strings.Repeat("G", 600)
	hostileHeldGroup = hostileMark + " held\n\u202E" + strings.Repeat("H", 600)
	hostileTorrent   = hostileMark + " torrent\r\n\u2066" + strings.Repeat("T", 600)
	hostileIndexer   = hostileMark + " indexer\n\u202D"
	hostileKeyName   = hostileMark + " key\n\u202Eevil"
)

// sanitizedLines is every attribute that carries a hostile value, rendered
// as one sorted "msg key=value" line per distinct value, and seen, each
// "msg key" pair's value.
func sanitizedLines(rec *capture.Recorder) (lines []string, seen map[string]string) {
	seen = map[string]string{}
	set := map[string]bool{}
	for _, r := range rec.Records() {
		r.Attrs(func(a slog.Attr) bool {
			if v := a.Value.String(); hostile(v) {
				seen[r.Message+" "+a.Key] = v
				set[fmt.Sprintf("%s %s=%q", r.Message, a.Key, v)] = true
			}
			return true
		})
	}
	return slices.Sorted(maps.Keys(set)), seen
}

// wantSafeText fails t unless every hostile value rec holds is one line
// with no unsafe rune, at most logattr.MaxTextBytes, and marked when cut.
func wantSafeText(t *testing.T, rec *capture.Recorder) {
	t.Helper()
	for _, r := range rec.Records() {
		r.Attrs(func(a slog.Attr) bool {
			v := a.Value.String()
			if !hostile(v) {
				return true
			}
			if i := strings.IndexFunc(v, textsafe.IsUnsafeSingleLine); i >= 0 {
				t.Errorf("%s %s = %q holds the unsafe rune %q", r.Message, a.Key, v, []rune(v[i:])[0])
			}
			if len(v) > logattr.MaxTextBytes {
				t.Errorf("%s %s is %d bytes, want at most %d", r.Message, a.Key, len(v), logattr.MaxTextBytes)
			}
			if strings.Contains(strings.ToLower(v), strings.Repeat("g", 600)) || strings.Contains(strings.ToLower(v), strings.Repeat("h", 600)) {
				t.Errorf("%s %s holds an over-cap group name whole", r.Message, a.Key)
			}
			return true
		})
	}
}

// TestLineSanitize feeds the composed daemon titles with a newline and a
// bidi override and group names over the cap, and checks that every line
// carrying them is sanitized and cut at the cap. The golden pins the
// sanitizing, not the wording: regenerate it with UPDATE_GOLDEN=1 go test
// -run '^TestLineSanitize$' ./cmd/seadex-scout after a reword.
func TestLineSanitize(t *testing.T) {
	rec := capture.Default(t)
	up := newUpstreamFakes(t)
	p := newPassHarness(t, up, harnessOptions{})
	f := libraryFixture{copies: []fixtureCopy{{ID: 1, Group: bestGroup, Size: gib}, {ID: 2, Group: bestGroup, Size: gib}, {ID: 1001, Group: bestGroup, Size: gib}}, entries: map[int]int64{1: gib, 2: gib, 1001: gib}}
	firstFullCheck(t, p, &f)

	held := fixtureCopy{ID: 1, Group: hostileHeldGroup, Size: gib}
	other := fixtureCopy{ID: 2, Group: bestGroup, Size: gib}
	hostileSeries := fakeSeries{Title: hostileTitle, Files: []fakeFile{held.file()}, ID: 1, TVDBID: 100}
	up.setSeries(hostileSeries, fakeSeries{Title: other.title(), Files: []fakeFile{other.file()}, ID: 2, TVDBID: 200})
	best := fixtureEntry(1, gib)
	best.Torrents[0].ReleaseGroup = hostileBestGroup
	up.setCatalogue(p.clock.now(), best, fixtureEntry(2, gib), fixtureEntry(1001, gib))
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
		t.Fatalf("the hostile full check = %+v", rep)
	}
	finding := held.key()

	up.failEpisodes(http.StatusInternalServerError, 1)
	p.clock.advance(time.Hour)
	p.run(t.Context(), passes.KindFull)
	up.failEpisodes(0, 1)

	var batch uint64
	err := p.c.db.db.Write(t.Context(), opHarness, func(tx *store.Tx) (err error) {
		batch, err = p.deps.schema.batches.Begin(tx, arrcmd.Credential{Kind: arrcmd.CredentialSession, ID: "s"}, []view.Key{finding})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	p.sendGrab(t, &grablog.Attempt{Copy: finding, GUID: "hostile-guid", Title: hostileTorrent, Indexer: hostileIndexer, BatchID: batch})

	var key uint64
	if err := p.feedKeyWrite(t, func(tx *store.Tx) (err error) { key, err = p.createFeedKey(tx, hostileKeyName); return err }); err != nil {
		t.Fatal(err)
	}
	if err := p.feedKeyWrite(t, func(tx *store.Tx) error { return p.deps.schema.feedKeys.Revoke(tx, key, p.clock.now()) }); err != nil {
		t.Fatal(err)
	}

	up.setSeries(fakeSeries{Title: other.title(), Files: []fakeFile{other.file()}, ID: 2, TVDBID: 200})
	p.clock.advance(time.Hour)
	if rep := p.run(t.Context(), passes.KindFull); rep.Failed {
		t.Fatalf("the full check that removes the hostile series = %+v", rep)
	}

	lines, seen := sanitizedLines(rec)
	for _, want := range []string{
		"copy state changed title", "copy state changed recommended_group", "copy state changed held_group",
		"sonarr episode fetch failed; series kept as failed placeholder series",
		"grab requested title", "grab requested indexer",
		"feed key created name", "feed key revoked name",
		"copy removed title",
	} {
		if _, ok := seen[want]; !ok {
			t.Errorf("no %q attribute carried a hostile value; seen %q", want, lines)
		}
	}
	for _, cut := range []string{"copy state changed recommended_group", "copy state changed held_group", "grab requested title"} {
		if v := seen[cut]; !strings.HasSuffix(v, logattr.TruncMarker) {
			t.Errorf("%s = %q, want it cut and marked %q", cut, v, logattr.TruncMarker)
		}
	}
	wantSafeText(t, rec)

	got := []byte(strings.Join(lines, "\n") + "\n")
	golden := filepath.Join("testdata", "lines.golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s: %v; regenerate with UPDATE_GOLDEN=1 go test -run '^TestLineSanitize$' ./cmd/seadex-scout", golden, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("the sanitized lines differ from %s; regenerate with UPDATE_GOLDEN=1 go test -run '^TestLineSanitize$' ./cmd/seadex-scout if the change is a reword\n%s", golden, lineDiff(string(want), string(got)))
	}
}
