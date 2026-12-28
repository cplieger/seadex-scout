//go:build functional || seadex_scout_e2e

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/cplieger/seadex-scout/internal/overrides"
	"github.com/cplieger/seadex-scout/internal/passes"
	"github.com/cplieger/seadex-scout/internal/settings"
	"github.com/cplieger/seadex-scout/internal/store"
)

// testStateCommand is the tagged binary's subcommand that prints TestState
// for the store at the daemon's path, so a test in another process reads
// what a start left without an authenticated route.
const testStateCommand = "test-state"

// TestState is what the stopped daemon's store holds of the settings, the
// overrides and the runs.
type TestState struct {
	Versions    map[settings.PartName]uint64
	Connections settings.Connections
	Indexer     settings.Indexer
	Overrides   []overrides.Override
	Runs        []TestRun
	Filters     settings.Filters
	Checks      settings.Checks
}

// TestRun is one run: its kind, what asked for it and how it ended.
type TestRun struct {
	Kind    passes.Kind
	Trigger passes.Source
	Result  passes.Result
}

// runTestCommand runs test-state when args name it and reports whether they
// did. The store must not be held: the command opens it with the daemon's
// schema and runs no start step.
func runTestCommand(args []string) (int, bool) {
	if len(args) != 1 || args[0] != testStateCommand {
		return 0, false
	}
	st, err := readTestState(context.Background(), defaultDataDir)
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(st)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, testStateCommand+":", err)
		return 1, true
	}
	return 0, true
}

func readTestState(ctx context.Context, dir string) (TestState, error) {
	s := newStoreSchema(time.Now)
	db, err := store.Open(ctx, dir, store.Options{Build: buildName(), BackupDir: defaultBackupDir})
	if err != nil {
		if oerr, ok := errors.AsType[*store.OpenError](err); ok {
			_ = oerr.Release()
		}
		return TestState{}, err
	}
	defer func() { _ = db.Close() }()
	var out TestState
	err = db.View(ctx, func(r *store.ReadTx) error {
		if serr := readTestSettings(r, s.settings, &out); serr != nil {
			return serr
		}
		return readTestRecords(r, &s, &out)
	})
	return out, err
}

func readTestRecords(r *store.ReadTx, s *storeSchema, out *TestState) (err error) {
	if out.Overrides, err = s.overrides.List(r); err != nil {
		return err
	}
	out.Runs, err = readTestRuns(r, s.runs)
	return err
}

func readTestSettings(r *store.ReadTx, t *settings.Tables, out *TestState) (err error) {
	out.Versions = map[settings.PartName]uint64{}
	for _, name := range settings.Parts() {
		m, merr := t.Meta(r, name)
		if merr != nil {
			return merr
		}
		out.Versions[name] = m.Version
	}
	if out.Connections, err = t.Connections(r); err != nil {
		return err
	}
	if out.Checks, err = t.Checks(r); err != nil {
		return err
	}
	if out.Filters, err = t.Filters(r); err != nil {
		return err
	}
	out.Indexer, err = t.Indexer(r)
	return err
}

// readTestRuns reads every run row, by id from 1.
func readTestRuns(r *store.ReadTx, t *passes.Tables) ([]TestRun, error) {
	var out []TestRun
	for id := uint64(1); ; id++ {
		rec, found, err := t.Run(r, id)
		if err != nil || !found {
			return out, err
		}
		out = append(out, TestRun{Kind: rec.Kind, Trigger: rec.Trigger, Result: rec.Result})
	}
}
