package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	azureServer    = "http://azure.archive.ubuntu.com/ubuntu/"
	archiveServer  = "https://archive.ubuntu.com/ubuntu/"
	securityServer = "https://security.ubuntu.com/ubuntu/"
)

type browserInstall struct {
	code   int
	out    string
	first  []string // the server apt would ask first, once per attempt
	limits []int    // the seconds each attempt was given
	list   string   // the server list afterwards
}

// installBrowser runs tools/ci/install-browser.sh over an install that never
// ends while apt's first server is one of slow, and that ends with exit code
// ends otherwise. list is the runner's list of package servers, "" for none.
func installBrowser(t *testing.T, list, slow, ends string, settings ...string) browserInstall {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "ci", "install-browser.sh"))
	require.NoError(t, err)
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if list != "" {
		require.NoError(t, os.WriteFile(at("servers"), []byte(list), 0o600))
	}
	for name, body := range map[string]string{
		// As apt reads it: the lowest priority number is asked first.
		"npx": `first=$(awk '{p=$0; sub(/.*priority:/, "", p); print p, $1}' "$SERVERS" 2>/dev/null | sort -n | head -n 1 | cut -d' ' -f2)
echo "${first:-none}" >> "$DIR/first"
case " $SLOW " in *" ${first:-none} "*) exit 99 ;; esac
exit "$ENDS"`,
		// Stands in for the bound: it stops the install that never ends.
		"timeout": `case "$1" in --kill-after=5) exit 0 ;; esac
echo "$2" >> "$DIR/limits"
shift 2
"$@"; code=$?
[ "$code" -ne 99 ] || { sleep "$NEVER_ENDS"; exit 124; }
exit "$code"`,
		"sudo":       `exec "$@"`,
		"pgrep":      `exit 1`,
		"apt-config": `printf 'Acquire::Retries "5";\nAcquire::http::Timeout "15";\nAcquire::https::Timeout "15";\n'`,
		"grep":       `case "$*" in *"/etc/apt/apt.conf"*) exit 0 ;; esac; exec /usr/bin/grep "$@"`,
	} {
		require.NoError(t, os.WriteFile(at(name), []byte("#!/bin/bash\n"+body+"\n"), 0o700))
	}
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "DIR="+dir, "SERVERS="+at("servers"),
		"SLOW="+slow, "ENDS="+ends, "AF_APT_SERVERS="+at("servers"), "AF_INSTALL_ATTEMPT_SECONDS=1", "NEVER_ENDS=1.1")
	cmd.Env = append(cmd.Env, settings...)
	out, _ := cmd.CombinedOutput()
	read := func(name string) []string {
		body, _ := os.ReadFile(at(name))
		return strings.Fields(string(body))
	}
	got := browserInstall{code: cmd.ProcessState.ExitCode(), out: string(out), first: read("first")}
	for _, s := range read("limits") {
		n, err := strconv.Atoi(s)
		require.NoError(t, err)
		got.limits = append(got.limits, n)
	}
	body, _ := os.ReadFile(at("servers"))
	got.list = string(body)
	return got
}

// On 2026-12-29 azure.archive.ubuntu.com sent 0.05 to 0.4 MB/s to some runners
// and at least 4 to the rest. The second attempt asked it again, so three jobs
// went red without having checked anything.
func TestASlowPackageServerIsNotAskedASecondTime(t *testing.T) {
	t.Parallel()
	// Not in the order they are asked: the number says that, not the line.
	list := securityServer + "\tpriority:3\n" + azureServer + "\tpriority:1\n" + archiveServer + "\tpriority:2\n"

	got := installBrowser(t, list, "", "0")
	require.Zero(t, got.code, got.out)
	require.Equal(t, []string{azureServer}, got.first)
	require.Equal(t, list, got.list, "a healthy install leaves the list alone")

	got = installBrowser(t, list, azureServer, "0")
	require.Zero(t, got.code, got.out)
	require.Equal(t, []string{azureServer, archiveServer}, got.first)
	require.Equal(t, archiveServer+"\tpriority:1\n"+securityServer+"\tpriority:2\n"+azureServer+"\tpriority:3\n", got.list,
		"the slow server is still there, for when the others are gone")

	got = installBrowser(t, list, azureServer+" "+archiveServer+" "+securityServer, "0")
	require.Equal(t, 1, got.code)
	require.Equal(t, []string{azureServer, archiveServer, securityServer}, got.first)
	require.Len(t, got.limits, 3)
	require.Equal(t, []int{1, 1}, got.limits[:2])
	require.Greater(t, got.limits[2], 300, "the last attempt has everything that is left, for when every server is slow")

	// A budget with room for one attempt or two, so that each one ends on its
	// bound and the third is never started.
	got = installBrowser(t, list, azureServer+" "+archiveServer, "0", "AF_INSTALL_BUDGET_SECONDS=139", "NEVER_ENDS=3.1")
	require.Equal(t, 1, got.code)
	require.Contains(t, got.out, "Network, not code")
	require.Contains(t, got.out, "had too little left")
}

func TestAnInstallThatFailsByItselfKeepsItsServer(t *testing.T) {
	t.Parallel()
	list := azureServer + "\tpriority:1\n" + archiveServer + "\tpriority:2\n"
	got := installBrowser(t, list, "", "7")
	require.Equal(t, 1, got.code)
	require.Equal(t, []string{azureServer, azureServer, azureServer}, got.first)
	require.Equal(t, list, got.list)
	require.Contains(t, got.out, "exited with code 7")
	require.NotContains(t, got.out, "Network, not code")
}

// The build machines of our own have no such list, and one server is no choice.
func TestWithNoOtherPackageServerTheInstallIsTriedAgain(t *testing.T) {
	t.Parallel()
	for _, list := range []string{"", azureServer + "\tpriority:1\n"} {
		got := installBrowser(t, list, "none "+azureServer, "0")
		require.Equal(t, 1, got.code)
		require.Len(t, got.first, 3, got.out)
		require.Equal(t, list, got.list)
	}
}
