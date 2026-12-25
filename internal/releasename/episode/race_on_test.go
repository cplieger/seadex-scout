//go:build race

package episode

// underRace is true in a build with the race detector, in which the rules run
// about 30 times slower.
const underRace = true
