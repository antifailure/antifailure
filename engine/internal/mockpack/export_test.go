package mockpack

import "time"

// SanitizeWithDeadlineForTest runs the sanitizer over one body with the given
// deadline, and returns the output, the number of steps it counted and the number
// of attribute renames it made. A zero deadline is never reached. It lets a test
// count the work a run does.
func SanitizeWithDeadlineForTest(contentType string, body []byte, deadline time.Time) (out []byte, steps, renames int) {
	s := &sanitizer{deadline: deadline}
	out, _ = sanitizeWith(s, contentType, body)
	return out, s.steps, s.renames
}

// LeaksForTest lets the external test package call the unexported leaks check.
// It reports whether a string still holds a credential or personal shape.
var LeaksForTest = leaks

// FakeParts lets the external test package join fake secret parts at run time,
// the way the internal tests do, so no literal has the shape of a real key.
var FakeParts = fakeParts

// SanitizeWithClockForTest runs the sanitizer over one body with the given
// deadline and a clock the test controls, and returns the output and the number
// of steps counted. It lets a test decide when a run is past its deadline.
func SanitizeWithClockForTest(contentType string, body []byte, deadline time.Time, clock func() time.Time) (out []byte, steps int) {
	s := &sanitizer{deadline: deadline, clock: clock}
	out, _ = sanitizeWith(s, contentType, body)
	return out, s.steps
}

// HiddenByEncodingForTest reports whether the encodings of one value hide a
// credential, and how many probes the check made. It lets a test count the work.
func HiddenByEncodingForTest(in string) (hidden bool, probes int) {
	return hiddenByEncodingCount(in, nil)
}

// SetCrossGapWorkBudgetForTest sets the crossGapWorkBudget for testing and
// returns a function that restores the previous value.
func SetCrossGapWorkBudgetForTest(n int) (restore func()) {
	old := crossGapWorkBudget
	crossGapWorkBudget = n
	return func() { crossGapWorkBudget = old }
}

// SanitizeBoundedForTest runs Sanitize with its own limit and clock.
func SanitizeBoundedForTest(contentType string, body []byte, limit time.Duration, now func() time.Time) []byte {
	out, _ := sanitizeBounded(contentType, body, limit, now)
	return out
}

// CountReadForTest counts the bytes that filling placeholders goes through, until stop
// is called. A test that uses it is not parallel.
func CountReadForTest() (read *int, stop func()) {
	read = new(int)
	testHookRead = func(n int) { *read += n }
	return read, func() { testHookRead = nil }
}
