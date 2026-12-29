//go:build race

package review

// longLine is a quarter of the length that a very long line is read in, and withRace says
// that the race detector is on. It takes about thirty times as long. Beyond
// 10,000 characters the hider reads some lines in parts, so longLine is above that.
const longLine, withRace = 10 << 10, true
