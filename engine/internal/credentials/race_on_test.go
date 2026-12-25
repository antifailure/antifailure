//go:build race

package credentials

// scanSlowdown scales the time limit on one scan. The race detector slows the
// regular expressions about seventeen times: the longest of these files takes 4
// seconds in a release build, and 72 with the detector.
const scanSlowdown = 15
