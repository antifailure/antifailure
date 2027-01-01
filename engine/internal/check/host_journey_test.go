package check

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestJourneyFallbackFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	r := Runner{Root: t.TempDir(), DockerDown: func(context.Context) bool { return true }}
	script := "echo Cannot connect to the Docker daemon >&2; echo fallback failed; exit 1"
	got := r.Run(t.Context(), []Spec{{Command: "sh", Args: []string{"-c", script, "--af-journey-v1"}, Timeout: time.Minute}})[0]
	require.Equal(t, VerdictFail, got.Verdict)
}
