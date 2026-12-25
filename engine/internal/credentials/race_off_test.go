//go:build !race

package credentials

// scanSlowdown leaves the time limit on one scan as it is in a release build.
const scanSlowdown = 1
