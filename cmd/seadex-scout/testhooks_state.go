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

// testStateCommand is the tagged binary's subcommand that prints testState
// for the store at the daemon's path, so a test in another process reads
// what a start left without an authenticated route.
const testStateCommand = "test-state"

// testState is what the stopped daemon's store holds of the settings, the
// overrides and the runs.
type testState struct {
	Connections settings.Connections
	Indexer     settings.Indexer
	Overrides   []overrides.Override
	Runs        []testRun
	Filters     settings.Filters
	Checks      settings.Checks
}

// testRun is one run: its kind, what asked for it and how it ended.
type testRun struct {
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
	dir, err := readDataDir()
	var st testState
	if err == nil {
		st, err = readTestState(context.Background(), dir)
	}
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(st)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, testStateCommand+":", err)
		return 1, true
	}
	return 0, true
}

func readTestState(ctx context.Context, dir string) (testState, error) {
	s := newStoreSchema(time.Now)
	db, err := store.Open(ctx, dir, store.Options{Build: buildName()})
	if err != nil {
		if oerr, ok := errors.AsType[*store.OpenError](err); ok {
			_ = oerr.Release()
		}
		return testState{}, err
	}
	defer func() { _ = db.Close() }()
	var out testState
	err = db.View(ctx, func(r *store.ReadTx) error {
		if serr := readTestSettings(r, s.settings, &out); serr != nil {
			return serr
		}
		return readTestRecords(r, &s, &out)
	})
	return out, err
}

func readTestRecords(r *store.ReadTx, s *storeSchema, out *testState) (err error) {
	if out.Overrides, err = s.overrides.List(r); err != nil {
		return err
	}
	out.Runs, err = readTestRuns(r, s.runs)
	return err
}

func readTestSettings(r *store.ReadTx, t *settings.Sections, out *testState) error {
	var errs [4]error
	out.Connections, errs[0] = t.Connections(r.SQL())
	out.Checks, errs[1] = settings.Valid(t.Checks.Get(r.SQL()))
	out.Filters, errs[2] = settings.Valid(t.Filters.Get(r.SQL()))
	out.Indexer, errs[3] = settings.Valid(t.Indexer.Get(r.SQL()))
	return errors.Join(errs[:]...)
}

// readTestRuns reads every run row, by id from 1.
func readTestRuns(r *store.ReadTx, t *passes.Tables) ([]testRun, error) {
	var out []testRun
	for id := uint64(1); ; id++ {
		rec, found, err := t.Run(r, id)
		if err != nil || !found {
			return out, err
		}
		out = append(out, testRun{Kind: rec.Kind, Trigger: rec.Trigger, Result: rec.Result})
	}
}
