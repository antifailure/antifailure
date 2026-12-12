//go:build race

package mockpack

// sanitizeSlowdown scales the time limit on one Sanitize call. The race
// detector slows regular expression scans about thirteen times, so a body that
// finishes in a fifth of a second in a release build needs the larger budget.
const sanitizeSlowdown = 15
