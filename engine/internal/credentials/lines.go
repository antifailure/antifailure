package credentials

import (
	"context"
	"slices"
)

// Lines are the lines of a file that hold a live key or a private key, for a caller
// that has to leave them out. It judges as the check does, so the two agree about
// what a key is, except that a key marked as made up for a test counts here too. It
// is not ok when some of the file could not be read.
func Lines(ctx context.Context, body []byte, path string) (lines []int, ok bool) {
	hits, problem, finished := scanBody(ctx, body, path)
	for _, h := range hits {
		if !slices.Contains(lines, h.line) {
			lines = append(lines, h.line)
		}
	}
	slices.Sort(lines)
	return lines, finished && problem == ""
}
