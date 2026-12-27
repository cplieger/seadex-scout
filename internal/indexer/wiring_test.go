package indexer

import (
	"log/slog"
	"net/http"
)

// warmedIndexer builds a server and installs the snapshot stored behind its
// Feed, the pairing the daemon makes before the listener accepts (New itself
// is pure assembly and loads nothing). New and NewFeedWriter wire their own
// upstreams from the cfg they are given, so a test that exercises the
// Prowlarr proxy or the title harvest passes its httptest client, and one that
// does not passes nil.
func warmedIndexer(cfg *Config, log *slog.Logger, client *http.Client) *Indexer {
	ix := New(cfg, log, client)
	tick(ix)
	return ix
}

// tick installs the feed stored behind ix's Feed, so a test that writes the
// store directly and then asserts on the served feed says so.
func tick(ix *Indexer) {
	if ix.feed != nil {
		loadStored(ix)
	}
}
