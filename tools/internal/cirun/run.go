// Package cirun compares and describes workflow runs for the CI checks.
package cirun

import "time"

// Newer prefers the higher run ID within one second. Exact ties keep the first run.
func Newer(created time.Time, id int64, prior time.Time, priorID int64) bool {
	if created.Equal(prior) {
		return id > priorID
	}
	return created.After(prior)
}

// StatusWords turns the API's own status into something readable without
// pretending to know statuses it does not.
func StatusWords(status string) string {
	switch status {
	case "queued", "pending", "waiting", "requested":
		return status + " and has not started"
	case "in_progress":
		return "still running"
	default:
		return status
	}
}
