package pgcopy

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// restoreJobs clamps the CPU count because the parallel part of a restore is
// index and constraint creation; more than four jobs adds contention, and a
// machine must always get at least one job. numCPU is a seam so this test does
// not depend on the machine it runs on.
func TestRestoreJobs_ClampsToOneAndFour(t *testing.T) {
	tests := []struct {
		name string
		cpus int
		want int
	}{
		{"one cpu", 1, 1},
		{"two cpus", 2, 2},
		{"four cpus", 4, 4},
		{"sixteen cpus", 16, 4},
		{"zero cpus is still one", 0, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			previous := numCPU
			numCPU = func() int { return tc.cpus }
			t.Cleanup(func() { numCPU = previous })
			require.Equal(t, tc.want, restoreJobs())
		})
	}
}

func fakeTools(t *testing.T, dumpScript, restoreScript string) string {
	t.Helper()
	// A real installation outside PATH must not win over the test tools.
	previous := searchDirs
	searchDirs = nil
	t.Cleanup(func() { searchDirs = previous })
	dir := t.TempDir()
	bindir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	// pg_dump pretends to dump: it only has to produce the archive file the
	// restore reads next. It also answers --version so toolMajor can parse it.
	if err := os.WriteFile(filepath.Join(bindir, "pg_dump"), []byte(dumpScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bindir, "pg_restore"), []byte(restoreScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bindir
}

func noDatabase(t *testing.T) (context.Context, secrets.Value, secrets.Value) {
	t.Helper()
	// Nothing is listening on port 1, so serverMajor cannot ask a server its
	// version, fails after fast connection refusals, and answers zero. A real
	// Postgres is not needed to check which flags the restore command gets.
	source := secrets.New("postgres://postgres:test@127.0.0.1:1/nonexistent?sslmode=disable")
	target := secrets.New("postgres://postgres:test@127.0.0.1:1/nonexistent?sslmode=disable")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx, source, target
}

func restoreArgsFromFile(t *testing.T, record string) []string {
	t.Helper()
	data, err := os.ReadFile(record)
	require.NoError(t, err)
	require.NotEmpty(t, string(data))
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func hasFlag(args []string, prefix string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func TestCopyThroughArchiveSendsJobsToPgRestore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	record := filepath.Join(t.TempDir(), "restore-args.txt")
	dump := `#!/bin/sh
for a in "$@"; do
	case $a in
		--file=*) f=${a#--file=}; printf 'dump\n' > "$f";;
	esac
done
exit 0
`
	restore := `#!/bin/sh
is_list=0
for a in "$@"; do
	case $a in
		--list) is_list=1;;
	esac
done
if [ "$is_list" = "0" ]; then
	printf '%s\n' "$@" >> ` + record + `
fi
if [ "$is_list" = "1" ]; then
	printf '1; 0 0 TABLE DATA public t1 postgres\n'
fi
exit 0
`
	fakeTools(t, dump, restore)

	ctx, source, target := noDatabase(t)
	require.NoError(t, copyThroughArchive(ctx, source, target, CopyOptions{}))

	args := restoreArgsFromFile(t, record)

	var jobs []string
	for _, a := range args {
		if strings.HasPrefix(a, "--jobs=") {
			jobs = append(jobs, a)
		}
	}
	require.Len(t, jobs, 1, "expected exactly one --jobs=N argument, got %v", args)
	n, err := strconv.Atoi(strings.TrimPrefix(jobs[0], "--jobs="))
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 1)
	require.LessOrEqual(t, n, 4)
	require.Contains(t, args, "--exit-on-error",
		"archive restore must still exit on error, got %v", args)
	require.True(t, hasFlag(args, "--use-list="),
		"archive restore must still use the filtered table of contents, got %v", args)
}

func TestCopyThroughPipeSendsNoJobsToPgRestore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	record := filepath.Join(t.TempDir(), "restore-args.txt")
	dump := `#!/bin/sh
printf 'dump\n'
exit 0
`
	restore := `#!/bin/sh
printf '%s\n' "$@" >> ` + record + `
while IFS= read -r line; do
	:
done
exit 0
`
	fakeTools(t, dump, restore)

	ctx, source, target := noDatabase(t)
	require.NoError(t, copyThroughPipe(ctx, source, target, CopyOptions{}))

	args := restoreArgsFromFile(t, record)
	for _, a := range args {
		require.False(t, strings.HasPrefix(a, "--jobs="),
			"pipe path must not send --jobs to pg_restore, got %v", args)
	}
	require.Contains(t, args, "--exit-on-error",
		"pipe restore must still exit on error, got %v", args)
}
