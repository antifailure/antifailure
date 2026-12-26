package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
)

// inspectionPatience is how long past the time it was given an inspection of the
// interface may take before its process is ended.
//
// The runner holds itself to a limit and reports what it did not look at. This
// is behind that one, for a runner that cannot: its own process stuck, or its
// browser. Without it such a run went on until the machine it was on was taken
// away, and said nothing.
var inspectionPatience = 15 * time.Minute

// withinInspectionLimit runs the inspection and ends it when it does not end.
//
// The limit grows with the time given, because the runner's own does.
func withinInspectionLimit(
	ctx context.Context, given time.Duration, inspect func(context.Context) ([]byte, error),
) ([]byte, error) {
	return endAfter(ctx, 3*given+inspectionPatience, inspect)
}

func endAfter(
	ctx context.Context, most time.Duration, inspect func(context.Context) ([]byte, error),
) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	out, err := inspect(limited)
	// Only when this limit is what ended it. Somebody who pressed Ctrl-C is not
	// told that the inspection was too slow, and a report that arrived in time
	// is a report.
	if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		return stoppedReport(most)
	}
	return out, err
}

// stoppedReport is what the runner would have said had it been able to: that the
// interface was not judged. It is a report and not an error, so that it takes the
// one way there is into the verdict and into the list of what is unfinished.
func stoppedReport(after time.Duration) ([]byte, error) {
	return json.Marshal(map[string]any{"ui": map[string]any{
		"verdict": "blocked",
		"detail": fmt.Sprintf(
			"The inspection stopped: it had not ended after %s, so its process was ended and the interface was not judged.",
			after.Round(time.Second)),
		"missing": []string{"Did not finish the inspection. What it had found by then is lost."},
	}})
}

// runnerGrace is how long a runner that is told to stop has to close its
// browser and remove the browser's profile.
const runnerGrace = 10 * time.Second

// endWithItsBrowser lets a runner that is stopped clean up after itself.
//
// Killed outright it could not, and a child that still held its output kept the
// wait for it open for as long as the child lived.
func endWithItsBrowser(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if runtime.GOOS == "windows" {
			return cmd.Process.Signal(os.Kill)
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = runnerGrace
}
