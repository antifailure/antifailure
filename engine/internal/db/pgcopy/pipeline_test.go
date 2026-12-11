package pgcopy

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// waitFor runs runPipeline and fails the test if it does not return within
// three seconds. The bug this file exists to fix is a hang, so a bound that
// fails fast is the whole point of the test.
func waitFor(t *testing.T, ctx context.Context, dump, restore *exec.Cmd) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- runPipeline(ctx, secrets.Value{}, dump, restore)
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("runPipeline did not return within three seconds")
		return nil
	}
}

// bothWereWaited proves no child was left running behind the caller's back.
// pgrep is not allowed, so a non-nil ProcessState on each command is the only
// check available: Wait sets it, and runPipeline waits for both commands on
// every path.
func bothWereWaited(t *testing.T, dump, restore *exec.Cmd) {
	t.Helper()
	require.NotNil(t, dump.ProcessState)
	require.NotNil(t, restore.ProcessState)
}

func TestRunPipelineReportsRestoreFailureWithoutHangingOnTheDump(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dump := exec.CommandContext(ctx, "sh", "-c", `while true; do echo data; done`)
	restore := exec.CommandContext(ctx, "sh", "-c", `echo 'pg_restore: error: boom' >&2; exit 1`)

	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "boom")
	bothWereWaited(t, dump, restore)
}

func TestRunPipelineReportsDumpFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dump := exec.CommandContext(ctx, "sh", "-c", `echo 'pg_dump: error: nope' >&2; exit 2`)
	restore := exec.CommandContext(ctx, "sh", "-c", `cat >/dev/null`)

	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "nope")
	bothWereWaited(t, dump, restore)
}

func TestRunPipelineCleanCopyReturnsNil(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dump := exec.CommandContext(ctx, "sh", "-c", `echo hi`)
	restore := exec.CommandContext(ctx, "sh", "-c", `cat >/dev/null`)

	err := waitFor(t, ctx, dump, restore)
	require.NoError(t, err)
	bothWereWaited(t, dump, restore)
}

func TestRunPipelineCancelledContextIsAnInterruption(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	dump := exec.CommandContext(ctx, "sh", "-c", `while true; do echo data; done`)
	restore := exec.CommandContext(ctx, "sh", "-c", `cat >/dev/null`)

	time.AfterFunc(200*time.Millisecond, cancel)
	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	require.True(t, errors.Is(err, context.Canceled), "expected context.Canceled, got %v", err)
	bothWereWaited(t, dump, restore)
}

func TestRunPipelineScrubsQuotedRowDataFromRestoreError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pipeline tests run shell scripts")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The dump finishes first so the restore, which fails, is what is
	// reported; its error is scrubbed before it reaches the caller.
	dump := exec.CommandContext(ctx, "sh", "-c", `sleep 0.05; echo data`)
	restore := exec.CommandContext(ctx, "sh", "-c", `echo 'pg_restore: error: COPY failed' >&2; echo 'CONTEXT: COPY t, line 1: "secret-row-value"' >&2; exit 1`)

	err := waitFor(t, ctx, dump, restore)
	require.Error(t, err)
	require.Contains(t, err.Error(), "COPY failed")
	require.NotContains(t, err.Error(), "secret-row-value")
	bothWereWaited(t, dump, restore)
}

func TestScrubKeepsFirstLineAndSQLSTATECode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scrub is pure")
	}
	var longLine = "pg_restore: error: " + strings.Repeat("a", 400)
	got := scrub(longLine + "\nCONTEXT: COPY t, line 1: \"secret-row-value\"\nSQLSTATE 23505\n")
	require.Contains(t, got, "(SQLSTATE 23505)")
	require.NotContains(t, got, "CONTEXT")
	require.NotContains(t, got, "secret-row-value")
	// The first line is truncated to 300 characters before the code is
	// appended.
	idx := strings.Index(got, " (SQLSTATE")
	require.Equal(t, 300, idx)
}

func TestScrubDropsEverythingExceptTheFirstLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("scrub is pure")
	}
	got := scrub("first line\nsecond line\nthird line\n")
	require.Equal(t, "first line", got)
}
