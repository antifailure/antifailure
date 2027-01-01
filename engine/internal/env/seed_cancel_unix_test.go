//go:build !windows

package env_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

const seedCancelManifest = `
version: 1
name: seedtest
services:
  - name: web
    kind: web
    port: 3000
    build:
      strategy: image
      image: nginx:alpine
database:
  provider: docker
  seed: 'true'
`

// A seed command is a shell line, and what it starts is not the shell: npm run
// seed is a shell that starts npm that starts node. Cancelling the run kills
// the shell and nothing under it, and whatever is left still holds the pipe
// the engine reads the command's output from. The engine waited on that pipe,
// so a cancelled af up sat there, holding the branch's lock, until the seed
// finished by itself.
//
// The command here hands the test a line through a named pipe once its child
// is running, so the cancel lands while the child is alive and nothing is
// timed. The child prints its line three seconds later: an engine that waited
// for it carries that line in the failure it returns, and one that stopped
// waiting at the cancel never saw it.
func TestDatabaseSeed_ACancelledRunDoesNotWaitForWhatTheCommandStarted(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, seedCancelManifest)
	o := orchestratorFor(t, root)
	require.NoError(t, syscall.Mkfifo(filepath.Join(root, "ready"), 0o600))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- env.RunSeedForTest(ctx, o,
			"(sleep 3; echo outlived-the-cancel) & echo started > ready; wait",
			"postgres://x@127.0.0.1/y")
	}()

	// Blocks until the command opens the pipe to write, which is after it
	// started its child.
	started, err := os.ReadFile(filepath.Join(root, "ready"))
	require.NoError(t, err)
	require.Equal(t, "started\n", string(started))
	cancel()

	err = <-result
	require.Error(t, err, "a seed that was cancelled did not finish, and must not be reported as one that did")
	require.Contains(t, err.Error(), "AF-DB-013")
	require.NotContains(t, err.Error(), "outlived-the-cancel",
		"the run went on waiting for the command's child after it was cancelled")
}

// The other half, which is what must not change. A seed that hands part of its
// work to a child and exits is still seeding until that child is done, and the
// engine has always waited for it, because the child holds the same pipe. The
// child here cannot finish until the test lets it, and the test lets it only
// once the command itself has exited, which it learns from a second named pipe
// that only the command holds open. So a run that returned when the command
// did has nothing of the child's to print.
func TestDatabaseSeed_ARunThatIsNotCancelledStillWaitsForWhatTheCommandStarted(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, seedCancelManifest)
	require.NoError(t, syscall.Mkfifo(filepath.Join(root, "gate"), 0o600))
	require.NoError(t, syscall.Mkfifo(filepath.Join(root, "exited"), 0o600))

	var mu sync.Mutex
	var lines []string
	m, err := manifest.Load(filepath.Join(root, "antifailure.yaml"))
	require.NoError(t, err)
	o, err := env.New(env.Options{
		Root: root, Manifest: m, Branch: "main",
		Clock:    clock.NewFake(time.Date(2026, 8, 29, 0, 0, 0, 0, time.UTC)),
		Redactor: redact.New(),
		Progress: func(line string) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, line)
		},
	})
	require.NoError(t, err)

	result := make(chan error, 1)
	go func() {
		result <- env.RunSeedForTest(context.Background(), o,
			"(read line < gate; echo from-the-child) & exec 3> exited; exit 0",
			"postgres://x@127.0.0.1/y")
	}()

	// Ends when the command exits: it is the only writer, and it opened the
	// pipe after its child was started, so the child holds no copy of it.
	_, err = os.ReadFile(filepath.Join(root, "exited"))
	require.NoError(t, err)
	// Blocks until the child is reading, then lets it go.
	require.NoError(t, os.WriteFile(filepath.Join(root, "gate"), []byte("go\n"), 0o600))
	require.NoError(t, <-result)

	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, strings.Join(lines, "\n"), "from-the-child",
		"the run returned before the command's child had finished")
}
