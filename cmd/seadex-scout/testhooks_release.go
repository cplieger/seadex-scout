//go:build !functional && !seadex_scout_e2e

package main

import (
	"context"

	"github.com/cplieger/seadex-scout/internal/passes"
)

// applyTestHooks does nothing in the release build.
func applyTestHooks() error { return nil }

// runTestCommand runs no subcommand in the release build.
func runTestCommand([]string) (int, bool) { return 0, false }

// startTestControl serves no control route in the release build.
func startTestControl(context.Context, *passes.Executor) func() { return func() {} }
