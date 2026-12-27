package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/bolttable"
	"github.com/cplieger/go/errcode"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/seadex-scout/internal/accounts"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/triage"
	"github.com/cplieger/seadex-scout/internal/view"
	"github.com/cplieger/seadex-scout/internal/wire"
)

func messagesOf(rs []slog.Record) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Level.String()+" "+r.Message)
	}
	return out
}

// handlerLines are rs without the access log's request lines.
func handlerLines(rs []slog.Record) []slog.Record {
	return slices.DeleteFunc(slices.Clone(rs), func(r slog.Record) bool { return r.Message == "http" })
}

func dismissalPath(k view.Key) string {
	return fmt.Sprintf("/api/v1/triage/dismissals/%d/%s", k.AniListID, k.Arr)
}

// dismiss is PUT /api/v1/triage/dismissals/{al_id}/{arr} {release_key} as c.
func (p *passHarness) dismiss(t harnessT, c credential, k view.Key, releaseKey string) *httptest.ResponseRecorder {
	t.Helper()
	return p.call(t, c, http.MethodPut, dismissalPath(k), fmt.Appendf(nil, `{"release_key":%q}`, releaseKey))
}

func decodeAnswer[T any](t harnessT, what string, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var out T
	if w.Code != status {
		t.Fatalf("%s = %d %s, want %d", what, w.Code, w.Body, status)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s answered %s: %v", what, w.Body, err)
	}
	return out
}

// triageFixture is a first full check over a series and a movie that each
// hold another group's release (a finding) and a series that holds the
// best (none).
func triageFixture(t harnessT, p *passHarness) (finding, movie, aligned view.Key, keys map[view.Key]string) {
	t.Helper()
	f := libraryFixture{
		copies:  []fixtureCopy{{ID: 1, Group: otherGroup, Size: gib}, {ID: 2, Group: bestGroup, Size: gib}, {ID: 1001, Group: otherGroup, Size: gib}},
		entries: map[int]int64{1: gib, 2: gib, 1001: gib},
	}
	copies := firstFullCheck(t, p, &f)
	finding, aligned, movie = f.copies[0].key(), f.copies[1].key(), f.copies[2].key()
	keys = map[view.Key]string{}
	for k, c := range copies {
		keys[k] = c.ReleaseKey()
	}
	for _, k := range []view.Key{finding, movie} {
		if c := copies[k]; c.Judged.Finding == "" || len(keys[k]) != 32 {
			t.Fatalf("copy %v = %q with release_key %q, want a finding with a 32-character key", k, c.Judged.Action, keys[k])
		}
	}
	return finding, movie, aligned, keys
}

// bodyRefusal is a body httpwire's binder refuses before the handler runs:
// the envelope's code and the field it names; a body refused whole (path
// "") carries no field.
type bodyRefusal struct {
	body      string
	code      errcode.Code
	path      string
	fieldCode errcode.Code
}

func (b bodyRefusal) want(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	var env httpwire.Envelope
	err := json.Unmarshal(w.Body.Bytes(), &env)
	named := len(env.Fields) == 0
	if b.path != "" {
		named = slices.ContainsFunc(env.Fields, func(f httpwire.EnvelopeField) bool { return f.Path == b.path && f.Code == b.fieldCode })
	}
	if err != nil || w.Code != http.StatusBadRequest || env.Code != b.code || !named {
		t.Errorf("%s = %d %s, want 400 %s naming %q as %q", what, w.Code, w.Body, b.code, b.path, b.fieldCode)
	}
}

func TestDismissalRoutes(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, movie, aligned, keys := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	key := keys[finding]
	action := p.copies(t)[finding].Judged.Action

	var first wire.Dismissal
	t.Run("a dismissal with the copy's key is stored and answered", func(t *testing.T) {
		lines := rec.Len()
		first = decodeAnswer[wire.Dismissal](t, "PUT", p.dismiss(t, owner, finding, key), http.StatusOK)
		want := wire.Dismissal{ID: "1:sonarr", Arr: wire.ArrSonarr, ALID: 1, ReleaseKey: key, Action: wire.Action(action)}
		if first.ID != want.ID || first.Arr != want.Arr || first.ALID != want.ALID || first.ReleaseKey != want.ReleaseKey || first.Action != want.Action || first.At.IsZero() {
			t.Errorf("answer = %+v, want %+v with its time", first, want)
		}
		d, ok := p.dismissals(t)[finding]
		if !ok || d.ReleaseKey != key || !d.At.Equal(first.At) {
			t.Errorf("stored dismissal = %+v (%t), want key %s at %v", d, ok, key, first.At)
		}
		if got := handlerLines(rec.Records()[lines:]); len(got) != 1 || got[0].Level != slog.LevelInfo || !strings.Contains(got[0].Message, "dismiss") {
			t.Errorf("lines logged by the dismissal = %v, want one INFO line", messagesOf(got))
		}
	})
	t.Run("a repeat keeps the first time", func(t *testing.T) {
		p.clock.advance(time.Minute)
		again := decodeAnswer[wire.Dismissal](t, "repeat PUT", p.dismiss(t, owner, finding, key), http.StatusOK)
		if !again.At.Equal(first.At) {
			t.Errorf("repeat answered at %v, want the first %v", again.At, first.At)
		}
		if d := p.dismissals(t)[finding]; !d.At.Equal(first.At) {
			t.Errorf("stored at %v after the repeat, want %v", d.At, first.At)
		}
	})
	t.Run("a stale key answers finding_changed", func(t *testing.T) {
		wantRouteError(t, "stale key", p.dismiss(t, owner, movie, strings.Repeat("0", 32)), http.StatusConflict, wire.CodeFindingChanged)
		if _, ok := p.dismissals(t)[movie]; ok {
			t.Error("a stale key wrote a dismissal")
		}
	})
	t.Run("a copy with no finding answers nothing_to_dismiss", func(t *testing.T) {
		wantRouteError(t, "no finding", p.dismiss(t, owner, aligned, strings.Repeat("a", 32)), http.StatusConflict, wire.CodeNothingToDismiss)
	})
	t.Run("an unknown copy answers not_found", func(t *testing.T) {
		wantRouteError(t, "unknown copy", p.dismiss(t, owner, view.Key{Arr: "radarr", AniListID: 1}, key), http.StatusNotFound, wire.CodeNotFound)
	})
	for _, target := range []string{"/api/v1/triage/dismissals/0/sonarr", "/api/v1/triage/dismissals/2147483648/sonarr", "/api/v1/triage/dismissals/1/lidarr", "/api/v1/triage/dismissals/x/sonarr"} {
		t.Run("the path "+strings.ReplaceAll(target, "/", " ")+" answers invalid_path", func(t *testing.T) {
			wantRouteError(t, target, p.call(t, owner, http.MethodPut, target, fmt.Appendf(nil, `{"release_key":%q}`, key)), http.StatusNotFound, codeInvalidPath)
		})
	}
	for name, tc := range map[string]bodyRefusal{
		"31 characters":       {fmt.Sprintf(`{"release_key":%q}`, key[:31]), codeInvalidBody, "release_key", wire.CodeBadReleaseKey},
		"33 characters":       {fmt.Sprintf(`{"release_key":%q}`, key+"0"), codeInvalidBody, "release_key", wire.CodeBadReleaseKey},
		"upper case":          {fmt.Sprintf(`{"release_key":%q}`, strings.ToUpper(strings.Repeat("ab", 16))), codeInvalidBody, "release_key", wire.CodeBadReleaseKey},
		"non-hexadecimal":     {fmt.Sprintf(`{"release_key":%q}`, strings.Repeat("g", 32)), codeInvalidBody, "release_key", wire.CodeBadReleaseKey},
		"missing":             {`{}`, codeInvalidBody, "release_key", wire.CodeBadReleaseKey},
		"not a string":        {`{"release_key":12}`, codeInvalidBody, "release_key", wire.CodeBadReleaseKey},
		"another field":       {fmt.Sprintf(`{"release_key":%q,"at":1}`, key), codeInvalidBody, "at", errcode.FieldUnknown},
		"an array of the key": {fmt.Sprintf(`[%q]`, key), codeInvalidBody, "", ""},
		"an empty body":       {``, wire.CodeBadBody, "", ""},
		"two values":          {fmt.Sprintf(`{"release_key":%q}{}`, key), wire.CodeBadBody, "", ""},
	} {
		t.Run("a body with "+name+" is refused naming the field", func(t *testing.T) {
			tc.want(t, name, p.call(t, owner, http.MethodPut, dismissalPath(movie), []byte(tc.body)))
		})
	}
	t.Run("Show again deletes the row and a repeat answers 204", func(t *testing.T) {
		lines := rec.Len()
		for i := range 2 {
			if w := p.call(t, owner, http.MethodDelete, dismissalPath(finding), nil); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
				t.Errorf("DELETE %d = %d %q, want 204 and no body", i, w.Code, w.Body)
			}
		}
		if _, ok := p.dismissals(t)[finding]; ok {
			t.Error("the dismissal outlived Show again")
		}
		if got := handlerLines(rec.Records()[lines:]); len(got) != 1 || got[0].Level != slog.LevelInfo {
			t.Errorf("lines logged by Show again and its repeat = %v, want one INFO line", messagesOf(got))
		}
	})
}

func TestDismissalBulkRoutes(t *testing.T) {
	rec := capture.Default(t)
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, movie, aligned, keys := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	item := func(k view.Key, releaseKey string) string {
		return fmt.Sprintf(`{"al_id":%d,"arr":%q,"release_key":%q}`, k.AniListID, k.Arr, releaseKey)
	}
	body := func(items ...string) []byte { return []byte(`{"items":[` + strings.Join(items, ",") + `]}`) }

	t.Run("501 items or none answer invalid_body and write nothing", func(t *testing.T) {
		items := make([]string, 501)
		for i := range items {
			items[i] = item(view.Key{Arr: "sonarr", AniListID: i + 10}, keys[finding])
		}
		items501 := bodyRefusal{code: codeInvalidBody, path: "items", fieldCode: errcode.FieldRange}
		items501.want(t, "501 items", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals", body(items...)))
		items501.want(t, "no items", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals", body()))
	})
	t.Run("a copy listed twice answers duplicate_item and writes nothing", func(t *testing.T) {
		k := keys[finding]
		wantRouteError(t, "twice", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals", body(item(finding, k), item(movie, keys[movie]), item(finding, k))),
			http.StatusBadRequest, wire.CodeDuplicateItem)
		wantRouteError(t, "restore twice", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals/restore",
			[]byte(`{"items":[{"al_id":1,"arr":"sonarr"},{"al_id":1,"arr":"sonarr"}]}`)), http.StatusBadRequest, wire.CodeDuplicateItem)
		if got := p.dismissals(t); len(got) != 0 {
			t.Errorf("dismissals after a refused body = %v, want none", got)
		}
	})
	t.Run("a key that is no string answers invalid_body and writes nothing", func(t *testing.T) {
		refused := bodyRefusal{code: codeInvalidBody, path: "items[1].release_key", fieldCode: wire.CodeBadReleaseKey}
		refused.want(t, "number key", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals",
			body(item(finding, keys[finding]), fmt.Sprintf(`{"al_id":%d,"arr":%q,"release_key":7}`, movie.AniListID, movie.Arr))))
		if got := p.dismissals(t); len(got) != 0 {
			t.Errorf("dismissals after a refused body = %v, want none", got)
		}
	})
	t.Run("a malformed key answers invalid_body naming it and writes nothing", func(t *testing.T) {
		refused := bodyRefusal{code: codeInvalidBody, path: "items[1].release_key", fieldCode: wire.CodeBadReleaseKey}
		refused.want(t, "bad key", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals", body(item(finding, keys[finding]), item(movie, "XYZ"))))
		if got := p.dismissals(t); len(got) != 0 {
			t.Errorf("dismissals after a refused body = %v, want none", got)
		}
	})
	t.Run("a mixed body answers each item's outcome from one transaction", func(t *testing.T) {
		var before uint64
		p.readRev(t, &before)
		res := decodeAnswer[wire.DismissalBulkResult](t, "bulk", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals", body(
			item(finding, keys[finding]),
			item(movie, strings.Repeat("0", 32)),
			item(aligned, strings.Repeat("0", 32)),
			item(view.Key{Arr: "radarr", AniListID: 5}, strings.Repeat("0", 32)),
		)), http.StatusOK)
		want := wire.DismissalBulkResult{Skipped: 3, Items: []wire.DismissalResult{
			{ALID: 1, Arr: wire.ArrSonarr, Outcome: wire.OutcomeDismissed},
			{ALID: 1001, Arr: wire.ArrRadarr, Outcome: wire.OutcomeChanged},
			{ALID: 2, Arr: wire.ArrSonarr, Outcome: wire.OutcomeNothingToDismiss},
			{ALID: 5, Arr: wire.ArrRadarr, Outcome: wire.OutcomeNotFound},
		}}
		if res.Skipped != want.Skipped || !slices.Equal(res.Items, want.Items) {
			t.Errorf("bulk answer = %+v, want %+v", res, want)
		}
		var after uint64
		p.readRev(t, &after)
		if after != before+1 {
			t.Errorf("the bulk write moved rev %d to %d, want one commit", before, after)
		}
		if got := p.dismissals(t); len(got) != 1 {
			t.Errorf("dismissals = %v, want the one dismissed copy", got)
		}
	})
	t.Run("bulk Show again answers restored and not_found", func(t *testing.T) {
		res := decodeAnswer[wire.DismissalBulkResult](t, "restore", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals/restore",
			[]byte(`{"items":[{"al_id":1,"arr":"sonarr"},{"al_id":1001,"arr":"radarr"}]}`)), http.StatusOK)
		want := []wire.DismissalResult{{ALID: 1, Arr: wire.ArrSonarr, Outcome: wire.OutcomeRestored}, {ALID: 1001, Arr: wire.ArrRadarr, Outcome: wire.OutcomeNotFound}}
		if res.Skipped != 1 || !slices.Equal(res.Items, want) {
			t.Errorf("restore answer = %+v, want %v with 1 skipped", res, want)
		}
		if got := p.dismissals(t); len(got) != 0 {
			t.Errorf("dismissals after the restore = %v, want none", got)
		}
	})
	t.Run("a repeat answers dismissed and logs only the copies that gained a row", func(t *testing.T) {
		dismissedLines := func(from int) []slog.Record {
			var out []slog.Record
			for _, r := range rec.Records()[from:] {
				if r.Message == "dismissed" {
					out = append(out, r)
				}
			}
			return out
		}
		copiesOf := func(r *slog.Record) (n int64) {
			r.Attrs(func(a slog.Attr) bool {
				if a.Key == "copies" {
					n = a.Value.Int64()
				}
				return true
			})
			return n
		}
		post := func(items ...string) wire.DismissalBulkResult {
			return decodeAnswer[wire.DismissalBulkResult](t, "bulk", p.call(t, owner, http.MethodPost, "/api/v1/triage/dismissals", body(items...)), http.StatusOK)
		}
		done := []wire.DismissalResult{{ALID: 1, Arr: wire.ArrSonarr, Outcome: wire.OutcomeDismissed}, {ALID: 1001, Arr: wire.ArrRadarr, Outcome: wire.OutcomeDismissed}}
		post(item(finding, keys[finding]))
		lines := rec.Len()
		if res := post(item(finding, keys[finding]), item(movie, keys[movie])); res.Skipped != 0 || !slices.Equal(res.Items, done) {
			t.Errorf("a repeat beside a new copy = %+v, want both dismissed", res)
		}
		if got := dismissedLines(lines); len(got) != 1 || copiesOf(&got[0]) != 1 {
			t.Errorf("lines logged by a repeat beside a new copy = %v, want one line with copies=1", messagesOf(got))
		}
		lines = rec.Len()
		if res := post(item(finding, keys[finding]), item(movie, keys[movie])); res.Skipped != 0 || !slices.Equal(res.Items, done) {
			t.Errorf("a repeat of both = %+v, want both dismissed", res)
		}
		if got := dismissedLines(lines); len(got) != 0 {
			t.Errorf("a repeat of both logged %v, want no line", messagesOf(got))
		}
	})
}

// readRev is the store's change log revision.
func (p *passHarness) readRev(t harnessT, out *uint64) {
	t.Helper()
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
		*out, err = r.Rev()
		return err
	})
	if err != nil {
		t.Fatalf("reading rev: %v", err)
	}
}

func (p *passHarness) seqHead(t harnessT) uint64 {
	t.Helper()
	var head uint64
	err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { head, err = p.c.db.db.SeqHead(r); return err })
	if err != nil {
		t.Fatalf("reading the sequence head: %v", err)
	}
	return head
}

func (p *passHarness) bootstrapMark(t harnessT, c credential) wire.LastSeen {
	t.Helper()
	return decodeAnswer[wire.Bootstrap](t, "GET /api/v1/bootstrap", p.call(t, c, http.MethodGet, "/api/v1/bootstrap", nil), http.StatusOK).LastSeen
}

func TestLastSeenRoutes(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	owner := p.ownerSession(t, time.Now())
	mark := func(t *testing.T, seq string) *httptest.ResponseRecorder {
		t.Helper()
		return p.call(t, owner, http.MethodPut, "/api/v1/me/last-seen", []byte(`{"seq":`+seq+`}`))
	}
	undo := func(t *testing.T, of uint64) *httptest.ResponseRecorder {
		t.Helper()
		return p.call(t, owner, http.MethodPost, "/api/v1/me/last-seen/undo", fmt.Appendf(nil, `{"undo_of":%d}`, of))
	}

	user, found, err := p.c.accounts.UserByID(t.Context(), p.owner(t).ID)
	if err != nil || !found {
		t.Fatalf("UserByID(owner) = found %v, %v", found, err)
	}
	created := user.CreatedAt
	p.creationMark(t, user.ID)
	t.Run("on a fresh store the first mark is at the account's creation", func(t *testing.T) {
		if got := p.bootstrapMark(t, owner); got.Seq != 0 || !equalAt(got.At, &created) {
			t.Errorf("bootstrap last_seen = %+v, want seq 0 at %v", got, created)
		}
	})
	t.Run("Mark all seen at head 0 keeps seq 0 and its time", func(t *testing.T) {
		p.clock.advance(time.Minute)
		for _, seq := range []string{"5", "0"} {
			got := decodeAnswer[wire.LastSeen](t, "mark", mark(t, seq), http.StatusOK)
			if got.Seq != 0 || !equalAt(got.At, &created) {
				t.Errorf("mark %s on a fresh store = %+v, want seq 0 at %v", seq, got, created)
			}
		}
		if got := p.bootstrapMark(t, owner); got.Seq != 0 || !equalAt(got.At, &created) {
			t.Errorf("bootstrap last_seen after the marks = %+v, want seq 0 at %v", got, created)
		}
	})
	triageFixture(t, p)
	p.saveSettings(t, &settings.Filters{RequireDualAudio: true})
	head := p.seqHead(t)
	if head < 2 {
		t.Fatalf("head %d after a full check and a re-judging Filters save, want at least 2", head)
	}

	var set wire.LastSeen
	t.Run("a cursor above the head stores the head", func(t *testing.T) {
		set = decodeAnswer[wire.LastSeen](t, "mark", mark(t, fmt.Sprint(head+10)), http.StatusOK)
		if set.Seq != wire.StoreSeq(head) || set.At == nil {
			t.Errorf("mark = %+v, want seq %d with its time", set, head)
		}
		if got := p.bootstrapMark(t, owner); got.Seq != wire.StoreSeq(head) || !equalAt(got.At, set.At) {
			t.Errorf("bootstrap last_seen = %+v, want %+v", got, set)
		}
	})
	t.Run("a cursor at or below the mark changes nothing", func(t *testing.T) {
		p.clock.advance(time.Minute)
		for _, seq := range []uint64{head, head - 1, 0} {
			got := decodeAnswer[wire.LastSeen](t, "older mark", mark(t, fmt.Sprint(seq)), http.StatusOK)
			if got.Seq != set.Seq || !equalAt(got.At, set.At) {
				t.Errorf("mark at %d = %+v, want the stored %+v", seq, got, set)
			}
		}
	})
	for name, tc := range map[string]bodyRefusal{
		"a negative cursor":         {`{"seq":-1}`, codeInvalidBody, "seq", errcode.FieldRange},
		"a fractional cursor":       {`{"seq":1.5}`, codeInvalidBody, "seq", errcode.FieldMalformed},
		"a string cursor":           {`{"seq":"4"}`, codeInvalidBody, "seq", errcode.FieldMalformed},
		"a cursor above 2^53-1":     {`{"seq":9007199254740992}`, codeInvalidBody, "seq", errcode.FieldRange},
		"no cursor":                 {`{}`, codeInvalidBody, "seq", errcode.FieldRequired},
		"a null cursor":             {`{"seq":null}`, codeInvalidBody, "seq", errcode.FieldRequired},
		"a body carrying at":        {`{"seq":1,"at":"2026-01-01T00:00:00Z"}`, codeInvalidBody, "at", errcode.FieldUnknown},
		"a body of key fields":      {`{"key":"a","audit_key":"b"}`, codeInvalidBody, "key", errcode.FieldUnknown},
		"a cursor in an array body": {`[1]`, codeInvalidBody, "", ""},
		"an empty body":             {``, wire.CodeBadBody, "", ""},
	} {
		t.Run(name+" is refused naming the field", func(t *testing.T) {
			tc.want(t, name, p.call(t, owner, http.MethodPut, "/api/v1/me/last-seen", []byte(tc.body)))
			undoOf := tc
			undoOf.body = strings.ReplaceAll(tc.body, `"seq"`, `"undo_of"`)
			if undoOf.path == "seq" {
				undoOf.path = "undo_of"
			}
			undoOf.want(t, name+" on undo", p.call(t, owner, http.MethodPost, "/api/v1/me/last-seen/undo", []byte(undoOf.body)))
			if got := p.bootstrapMark(t, owner); got.Seq != set.Seq {
				t.Errorf("mark after a refused body = %+v, want %+v", got, set)
			}
		})
	}
	t.Run("Undo restores the replaced mark once", func(t *testing.T) {
		got := decodeAnswer[wire.LastSeen](t, "undo", undo(t, uint64(set.Seq)), http.StatusOK)
		if got.Seq != 0 {
			t.Errorf("undo = %+v, want the account's first mark, seq 0", got)
		}
		if b := p.bootstrapMark(t, owner); b.Seq != got.Seq || !equalAt(b.At, got.At) {
			t.Errorf("bootstrap after undo = %+v, want %+v", b, got)
		}
		wantRouteError(t, "second undo", undo(t, uint64(set.Seq)), http.StatusPreconditionFailed, wire.CodeStaleVersion)
	})
	t.Run("Undo after another tab moved the mark answers stale_version", func(t *testing.T) {
		mine := decodeAnswer[wire.LastSeen](t, "mark", mark(t, fmt.Sprint(head-1)), http.StatusOK)
		other := decodeAnswer[wire.LastSeen](t, "other tab", mark(t, fmt.Sprint(head)), http.StatusOK)
		wantRouteError(t, "undo of a moved mark", undo(t, uint64(mine.Seq)), http.StatusPreconditionFailed, wire.CodeStaleVersion)
		if b := p.bootstrapMark(t, owner); b.Seq != other.Seq {
			t.Errorf("bootstrap after the refused undo = %+v, want %+v", b, other)
		}
	})
}

// creationMark waits for the seen mark the creation hook writes for userID,
// which commits after the account's creation, and returns it.
func (p *passHarness) creationMark(t *testing.T, userID int64) triage.Mark {
	t.Helper()
	var m triage.Mark
	waitFor(t, "the creation hook's seen mark", func() bool {
		var found bool
		err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) {
			m, found, err = p.deps.schema.triage.Seen(r, accounts.UserKey(userID))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return found
	})
	return m
}

func equalAt(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func (p *passHarness) filters(t harnessT, c credential) wire.Settings {
	t.Helper()
	s := decodeAnswer[wire.Settings](t, "GET /api/v1/settings/filters", p.call(t, c, http.MethodGet, "/api/v1/settings/filters", nil), http.StatusOK)
	if s.Filters == nil {
		t.Fatalf("GET /api/v1/settings/filters answered no filters: %+v", s)
	}
	return s
}

func TestIgnoreRoutes(t *testing.T) {
	p := newPassHarness(t, newUpstreamFakes(t), harnessOptions{})
	finding, _, _, _ := triageFixture(t, p)
	owner := p.ownerSession(t, time.Now())
	target := fmt.Sprintf("/api/v1/settings/filters/ignore/%d", finding.AniListID)
	start := p.filters(t, owner)

	var saved wire.IgnoreSaved
	t.Run("ignore adds the id, raises the version and re-judges", func(t *testing.T) {
		saved = decodeAnswer[wire.IgnoreSaved](t, "PUT", p.call(t, owner, http.MethodPut, target, nil), http.StatusOK)
		got := p.filters(t, owner)
		if !slices.Contains(got.Filters.Ignore, wire.SafeInt(finding.AniListID)) || got.Version != start.Version+1 || saved.Version != got.Version {
			t.Errorf("after ignore: filters %+v at version %d, answer %+v; want id %d at version %d", got.Filters.Ignore, got.Version, saved, finding.AniListID, start.Version+1)
		}
		var stored settings.Filters
		err := p.c.db.db.View(t.Context(), func(r *bolttable.ReadTx) (err error) { stored, err = p.deps.schema.settings.Filters(r); return err })
		if err != nil || !slices.Contains(stored.Ignore, finding.AniListID) {
			t.Errorf("stored ignore list = %v (%v), want %d", stored.Ignore, err, finding.AniListID)
		}
	})
	t.Run("a repeat changes nothing", func(t *testing.T) {
		again := decodeAnswer[wire.IgnoreSaved](t, "repeat PUT", p.call(t, owner, http.MethodPut, target, nil), http.StatusOK)
		if again.Version != saved.Version || again.Changed != 0 {
			t.Errorf("repeat = %+v, want version %d and nothing changed", again, saved.Version)
		}
	})
	t.Run("unignore removes the id and a repeat changes nothing", func(t *testing.T) {
		gone := decodeAnswer[wire.IgnoreSaved](t, "DELETE", p.call(t, owner, http.MethodDelete, target, nil), http.StatusOK)
		got := p.filters(t, owner)
		if slices.Contains(got.Filters.Ignore, wire.SafeInt(finding.AniListID)) || gone.Version != saved.Version+1 || got.Version != gone.Version {
			t.Errorf("after unignore: %v at version %d, answer %+v", got.Filters.Ignore, got.Version, gone)
		}
		again := decodeAnswer[wire.IgnoreSaved](t, "repeat DELETE", p.call(t, owner, http.MethodDelete, target, nil), http.StatusOK)
		if again.Version != gone.Version || again.Changed != 0 {
			t.Errorf("repeat DELETE = %+v, want version %d", again, gone.Version)
		}
	})
	t.Run("an id outside AniList's range answers invalid_path", func(t *testing.T) {
		wantRouteError(t, "id 0", p.call(t, owner, http.MethodPut, "/api/v1/settings/filters/ignore/0", nil), http.StatusNotFound, codeInvalidPath)
	})
	t.Run("a 513th id answers settings_invalid and writes nothing", func(t *testing.T) {
		full := make([]int, 512)
		for i := range full {
			full[i] = 100000 + i
		}
		p.saveSettings(t, &settings.Filters{Ignore: full})
		before := p.filters(t, owner)
		env := decodeAnswer[httpwire.Envelope](t, "513th id", p.call(t, owner, http.MethodPut, target, nil), http.StatusUnprocessableEntity)
		if env.Code != wire.CodeSettingsInvalid {
			t.Errorf("513th id answered %s, want settings_invalid", env.Code)
		}
		if len(env.Fields) != 1 || env.Fields[0].Path != "ignore" || env.Fields[0].Code != errcode.FieldRange {
			t.Errorf("fields = %+v, want the ignore list's range", env.Fields)
		}
		if got := p.filters(t, owner); got.Version != before.Version || !slices.Equal(got.Filters.Ignore, before.Filters.Ignore) {
			t.Errorf("after the refusal: %d ids at version %d, want %d at version %d", len(got.Filters.Ignore), got.Version, len(before.Filters.Ignore), before.Version)
		}
	})
}
