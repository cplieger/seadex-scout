package store_test

import (
	"database/sql"
	"os"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	libtest "github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/seadex-scout/internal/store"
	"github.com/cplieger/seadex-scout/internal/store/storetest"
)

// TestQueries tries every SQL statement of the app against the real tables.
func TestQueries(t *testing.T) {
	var db *sqlitestore.DB
	storetest.Open(t, storetest.File(&db))
	libtest.Queries(t, db, ".", "../alerting", "../feedkeys", "../gates", "../healthstate",
		"../indexer", "../inputs", "../overrides", "../passes", "../triage", "../view")
}

// TestSchema shows a change of the tables where the code is read.
func TestSchema(t *testing.T) {
	var db *sqlitestore.DB
	storetest.Open(t, storetest.File(&db))
	libtest.Schema(t, db, "testdata/schema.sql")
}

// TestBackupColumns shows a change of what a backup holds where the code is
// read, so no new secret goes into one unseen.
func TestBackupColumns(t *testing.T) {
	var db *sqlitestore.DB
	st := storetest.Open(t, storetest.File(&db))
	inserts := oneRowEach(t)
	storetest.Write(t, st, func(tx *store.Tx) error {
		for _, insert := range inserts {
			if _, err := tx.Exec(insert); err != nil {
				return err
			}
		}
		return nil
	})
	libtest.Backup(t, db, "testdata/backup.txt")
}

// oneRowEach are inserts of a row into each table of the app and of the settings. Every
// column of a type has the same value, so a row that points at another finds it.
func oneRowEach(t *testing.T) (inserts []string) {
	t.Helper()
	tables, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	empty, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	empty.SetMaxOpenConns(1) // each connection has a memory of its own
	made := string(tables)
	for _, p := range sections.Parts() {
		for _, step := range p.Steps {
			made += ";\n" + step.SQL
		}
	}
	if _, err := empty.Exec(made); err != nil {
		t.Fatal(err)
	}
	rows, err := empty.Query(`select 'insert or replace into ' || s.name || ' values (' || group_concat(iif(c.type = 'TEXT', '''x''', '1')) || ')'
		from sqlite_schema s join pragma_table_info(s.name) c where s.type = 'table' and s.name not like 'sqlite%' group by s.name order by s.rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var insert string
		if err := rows.Scan(&insert); err != nil {
			t.Fatal(err)
		}
		inserts = append(inserts, insert)
	}
	if err := rows.Err(); err != nil || len(inserts) == 0 {
		t.Fatalf("%d tables, %v", len(inserts), err)
	}
	return inserts
}
