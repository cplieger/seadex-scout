//go:build race

package indexer

// rapidRounds is how many sequences a property test draws. Each round costs ten times as much
// under the race detector. Every run draws others, so many runs of few rounds see as much as
// few runs of many.
const rapidRounds = "25"
