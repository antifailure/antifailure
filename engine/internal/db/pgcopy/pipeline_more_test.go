package pgcopy

import (
	"context"
	"os/exec"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRunPipelineRestoreFailureIsReportedAsTheSecondExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The dump finishes first, so the failing restore is the second exit and
	// its scrubbed stderr is what reaches the caller.
	dump := exec.CommandContext(ctx, "sh", "-c", `echo hi`)
	restore := exec.CommandContext(ctx, "sh", "-c", `sleep 0.2; echo 'pg_restore: error: COPY failed' >&2; echo 'CONTEXT: COPY t, line 1: "secret-row-value"' >&2; exit 1`)

	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "COPY failed")
	require.NotContains(t, err.Error(), "secret-row-value")
	bothWereWaited(t, dump, restore)
}

func TestRunPipelineRestoreStartFailureKillsAndWaitsForTheDump(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dump := exec.CommandContext(ctx, "sh", "-c", `while true; do echo data; done`)
	restore := exec.CommandContext(ctx, "/nonexistent/pg_restore_binary")

	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "start pg_restore")
	require.NotNil(t, dump.ProcessState, "the dump child was killed and waited, not leaked")
}

func TestRunPipelineEmptyRestoreStderrDoesNotHang(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dump := exec.CommandContext(ctx, "sh", "-c", `while true; do echo data; done`)
	restore := exec.CommandContext(ctx, "sh", "-c", `exit 1`)

	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	bothWereWaited(t, dump, restore)
}
