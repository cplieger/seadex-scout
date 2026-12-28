//go:build functional && !seadex_scout_e2e

package main

import (
	"context"

	"github.com/cplieger/seadex-scout/internal/passes"
)

// applyE2EHooks adds nothing to the functional build's hooks.
func applyE2EHooks() error { return nil }

// startTestControl serves no control route in the functional build.
func startTestControl(context.Context, *passes.Executor) func() { return func() {} }
