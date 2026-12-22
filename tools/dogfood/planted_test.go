package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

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
	sort.Strings(run)
	require.Equal(t, bugs, run, "dogfood-proof.yml runs a different set of bugs from the one in planted/")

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
