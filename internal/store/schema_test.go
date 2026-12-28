package store_test

import (
	"testing"

	"github.com/cplieger/go/sqlitestore"
	libtest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// TestQueries tries every SQL statement of the app against the real tables.
func TestQueries(t *testing.T) {
	var db *sqlitestore.DB
	storetest.Open(t, storetest.File(&db))
	libtest.Queries(t, db, ".", "../alerting", "../arrcmd", "../feedkeys", "../gates", "../grablog", "../healthstate",
		"../indexer", "../inputs", "../overrides", "../passes", "../settings", "../triage", "../view")
}

// TestSchema shows a change of the tables where the code is read.
func TestSchema(t *testing.T) {
	var db *sqlitestore.DB
	storetest.Open(t, storetest.File(&db))
	libtest.Schema(t, db, "testdata/schema.sql")
}
