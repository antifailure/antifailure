//go:build !race

package mockpack

// sanitizeSlowdown scales the time limit on one Sanitize call. A release build
// runs at full speed, so the limit is not scaled.
const sanitizeSlowdown = 1
