//go:build functional

// Package functional runs the real seadex-scout binary, built with the
// functional tag, against internal/fakeup's upstreams, and observes it the way
// an operator does: its exit codes, its log lines, its sockets, its listener
// and the store it leaves.
//
//	go test -tags functional ./tests/functional/...
package functional
