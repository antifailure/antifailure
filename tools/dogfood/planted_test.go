package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The bugs run only when tools/dogfood changes, and once a week. A change to the
// code that a bug breaks is neither, so without this nobody would hear that the
// bug can no longer be planted until long after the change was merged.
func TestEveryPlantedBugStillFitsTheCode(t *testing.T) {
	// Only the workflow that has just planted a bug says so. A commit cannot.
	if bug := os.Getenv("PLANTED_BUG"); bug != "" {
		require.FileExists(t, "planted/"+bug+".patch", "PLANTED_BUG names no planted bug")
		t.Skipf("%s is planted in this checkout, so the code is not the one the bugs are made for", bug)
	}
	files, err := filepath.Glob("planted/*.patch")
	require.NoError(t, err)
	require.NotEmpty(t, files, "no planted bug was found, so nothing below was tried")
	for _, f := range files {
		cmd := exec.Command("tools/dogfood/plant.sh", "--check", strings.TrimSuffix(filepath.Base(f), ".patch"))
		cmd.Dir = "../.."
		if said, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("tools/dogfood/%s: %v\n%s", f, err, said)
		}
	}
	t.Logf("%d planted bugs were tried", len(files))
}

// Said anywhere else, or as a fixed name, it would switch the test above off.
func TestOnlyAPlantedRunSaysThatABugIsPlanted(t *testing.T) {
	files, err := filepath.Glob("../../.github/workflows/*.yml")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	var said []string
	for _, f := range append(files, "../../justfile", "suites/gates.sh", "suites/antifailure.yaml") {
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		for _, line := range strings.Split(string(body), "\n") {
			if strings.Contains(line, "PLANTED_BUG") {
				said = append(said, filepath.Base(f)+": "+strings.TrimSpace(line))
			}
		}
	}
	require.Equal(t, []string{"dogfood-suites.yml: PLANTED_BUG: ${{ inputs.plant }}", "antifailure.yaml: env: [PLANTED_BUG]"}, said)
}

// A planted bug that no job runs proves nothing and looks as though it does, so
// the patches, the reasons and the workflow's list have to name the same bugs.
func TestEveryPlantedBugIsRunAndHasAReason(t *testing.T) {
	files, err := filepath.Glob("planted/*.patch")
	require.NoError(t, err)
	require.NotEmpty(t, files, "no planted bug was found, so nothing below was compared")
	var bugs []string
	for _, f := range files {
		bugs = append(bugs, strings.TrimSuffix(filepath.Base(f), ".patch"))
	}
	sort.Strings(bugs)

	workflow, err := os.ReadFile("../../.github/workflows/dogfood-proof.yml")
	require.NoError(t, err)
	var run []string
	for _, m := range regexp.MustCompile(`(?m)^          - ([a-z-]+)$`).FindAllStringSubmatch(string(workflow), -1) {
		run = append(run, m[1])
	}
	// A bug that dogfood cannot catch yet waits here with what it waits for. It
	// is in one list or the other, so none is forgotten and none is run for a red
	// that is already known.
	waiting, err := os.ReadFile("planted/waiting.txt")
	require.NoError(t, err)
	for _, line := range strings.Split(strings.TrimSpace(string(waiting)), "\n") {
		if line == "" {
			continue
		}
		name, until, _ := strings.Cut(line, " ")
		require.Containsf(t, until, "until ", "%s: planted/waiting.txt does not say what it waits for", name)
		t.Logf("not run yet: %s", line)
		run = append(run, name)
	}
	sort.Strings(run)
	require.Equal(t, bugs, run, "dogfood-proof.yml and planted/waiting.txt together have to name every bug in planted/ once")

	reasons, err := os.ReadFile("planted/reasons.txt")
	require.NoError(t, err)
	var named []string
	for _, line := range strings.Split(strings.TrimSpace(string(reasons)), "\n") {
		name, why, _ := strings.Cut(line, " ")
		_, err := regexp.Compile(why)
		require.NoErrorf(t, err, "%s: the reason is not a pattern", name)
		require.Greaterf(t, len(why), 15, "%s: %q would match almost any report", name, why)
		named = append(named, name)
	}
	sort.Strings(named)
	require.Equal(t, bugs, named, "planted/reasons.txt names a different set of bugs")
}
