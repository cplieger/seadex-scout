//go:build race

package episode

// slowdown stretches setBudget in a build with the race detector, in which the
// patterns run about 30 times slower and a title that is read in time
// everywhere else would be cut off.
const slowdown = 20
