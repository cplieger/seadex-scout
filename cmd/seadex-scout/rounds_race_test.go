//go:build race

package main

// rapidRounds is how many sequences a property test draws. Each round starts an app, which
// costs ten times as much under the race detector. Every run draws others, so many runs of
// few rounds see as much as few runs of many.
const rapidRounds = "25"
