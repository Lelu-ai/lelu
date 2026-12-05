//go:build race

package injection_test

// raceSlowdown scales timing bounds: the race detector makes CPU-bound code
// several times slower.
const raceSlowdown = 10
