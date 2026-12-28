package grablog_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/seadex-scout/internal/arrwalk"
	"github.com/cplieger/seadex-scout/internal/grablog"
)

// TestStoredRecordsKeepNoQuotedSecret: every arr text a record stores, a
// rejection, the answer's failure, a queue line and the end message, goes
// through the grab log's arr text rule before the write, so the store file
// holds no byte of a secret the arr quoted.
func TestStoredRecordsKeepNoQuotedSecret(t *testing.T) {
	const secret = "sentinel-passkey-5b19"
	f := &fixture{
		tb: t, path: filepath.Join(t.TempDir(), "seadex-scout.db"),
		redact: func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") },
	}
	f.open()
	t.Cleanup(f.close)
	quote := "Couldn't download https://tracker.example/torrent/1/download/" + secret + " (" + secret + ")"
	hidden := strings.ReplaceAll(quote, secret, "[redacted]")

	req := request(sonarr1, "g1")
	req.Attempt.Rejections = []string{quote}
	id := f.apply(req)
	f.apply(grablog.Answered{ID: id, Answer: grablog.Answer{Code: "arr_refused", Failure: arrwalk.ArrFailure{
		Code: arrwalk.FailureStatus, Status: 500, Detail: quote, App: secret, Version: secret, Current: secret,
	}}})
	f.tick(grab(sonarr2, "g2", "H2", 1))
	f.tick(grablog.Listed{Arr: "sonarr", DownloadID: "H2", Tracked: "importBlocked", Messages: []string{quote}, Size: 2, SizeLeft: 1})
	f.tick(grablog.HistoryEnd{Date: now(), Arr: "sonarr", DownloadID: "H2", End: grablog.EndFailed, Message: quote})

	sent := f.rec(id)
	if !slices.Equal(sent.Attempt.Rejections, []string{hidden}) || sent.Answer.Failure.Detail != hidden || sent.Answer.Failure.App != "[redacted]" {
		t.Errorf("the attempt's record = %+v %+v, want its rejection and failure through the rule", sent.Attempt, sent.Answer.Failure)
	}
	grabbed := f.only(t, "H2")
	if !slices.Equal(grabbed.StepMessage, []string{hidden}) || grabbed.EndMessage != hidden {
		t.Errorf("the grab's record = step %q end %q, want both through the rule", grabbed.StepMessage, grabbed.EndMessage)
	}
	f.close()
	data, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(secret)) {
		t.Error("the store file holds the secret an arr quoted")
	}
}

// TestARewriteMeetsTheRuleHeldNow: a record whose answer quoted a value the
// rule did not hold yet keeps that text only until its next write, which
// carries the answer and puts it through the rule held then.
func TestARewriteMeetsTheRuleHeldNow(t *testing.T) {
	const secret = "sentinel-passkey-c7a2"
	held := ""
	f := &fixture{
		tb: t, path: filepath.Join(t.TempDir(), "seadex-scout.db"),
		redact: func(s string) string {
			if held == "" {
				return s
			}
			return strings.ReplaceAll(s, held, "[redacted]")
		},
	}
	f.open()
	t.Cleanup(f.close)
	id := f.apply(request(sonarr1, "g1"))
	answer := doubt(id)
	answer.Answer.Failure.Detail = "may have run: " + secret
	f.apply(answer)
	held = secret
	f.tick(grab(sonarr1, "g1", "H1", 1))
	if got := f.rec(id).Answer.Failure.Detail; got != "may have run: [redacted]" {
		t.Errorf("the rewritten record's answer = %q, want it through the rule held at the write", got)
	}
}
