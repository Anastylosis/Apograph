//go:build race

package cli

// The race detector makes the fault test ten times slower, and it is not
// about races: the runs without the detector try every operation.
const faultStep = 7
