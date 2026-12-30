package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ci.yml's runner tests and runner/runner.sh run the same tests for as long as both
// exist.
func TestTheRunnersTestsRunAsInCI(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		return string(raw)
	}
	ci, workflow, script := read("../../.github/workflows/ci.yml"), read("../../.github/workflows/dogfood-runner.yml"), read("runner/runner.sh")
	job := regexp.MustCompile(`(?ms)^  runner-tests:\n.*?^  runner:$`).FindString(ci)
	require.NotEmpty(t, job, "ci.yml has the runner tests")
	require.Contains(t, job, "        run: npm test\n")
	require.Contains(t, script, "own-network.sh env AF_SKIP_DESKTOP=1 AF_RUNNER_PART=\"$RUNNER_PART\" AF_RUNNER_PART_REPORT=\"$RUNNER_OUT/parts\" \\\n  npm test 2>&1 | tee")
	for _, setup := range []string{"node-version: '22'", "run: ../tools/ci/install-browser.sh", "npm ci --no-audit --no-fund"} {
		require.Contains(t, job, setup)
		require.Contains(t, workflow, setup)
	}

	// The same number of parts everywhere. One that is written too low leaves a part out,
	// and the job that adds them up is told how many there are by the parts themselves.
	require.Contains(t, job, "part: [1, 2, 3, 4]\n")
	require.Contains(t, workflow, `'["1","2","3","4"]'`)
	require.Contains(t, workflow, "RUNNER_PART: ${{ steps.part.outputs.part }}/4\n")
	require.Contains(t, workflow, `runner-part.sh "$PLANT" 4)`)
	require.Contains(t, workflow, `run: node scripts/partscheck.mjs "$REPORTS" test/*.test.ts`)
	require.Contains(t, workflow, "          pattern: dogfood-runner-part-*\n")

	// Nothing else waits for these parts, so without the lane a red one is seen by nobody.
	jobs := jobsOf(t, "ci.yml")
	require.Equal(t, "./.github/workflows/dogfood-runner.yml", jobs["own-runner-tests"].Uses)
	require.Empty(t, jobs["own-runner-tests"].If, "GitHub counts a skipped check as passed")
	require.Contains(t, jobs["blocking-lane"].waitsFor(t), "own-runner-tests")
	require.NotRegexp(t, `(?m)^  (push|pull_request|schedule):`, workflow)
	const keep = "\n  cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}\n"
	require.Contains(t, workflow, keep)

	// Each limit ends before the one around it, so the inner one can still say what hung.
	last := 0
	for _, limit := range [][2]string{
		{read("runner/antifailure.yaml"), `(?m)^    timeout: (\d+)m$`},
		{workflow, `af -C tools/dogfood/runner ci --timeout (\d+)m`},
		{workflow, `(?m)^    timeout-minutes: (\d+)\n    strategy:`},
	} {
		m := regexp.MustCompile(limit[1]).FindStringSubmatch(limit[0])
		require.NotNil(t, m, limit[1])
		minutes, err := strconv.Atoi(m[1])
		require.NoError(t, err)
		require.GreaterOrEqual(t, minutes, last+5, limit[1])
		last = minutes
	}
}

// The script that compares the verdict with the tests is the engine's, and has to look
// at the check it is asked about.
func TestTheRunnersVerdictIsComparedWithItsTests(t *testing.T) {
	const pass = `{"Checks":[{"Name":"runner-tests","Verdict":"pass"}]}`
	for name, tc := range map[string]struct {
		report, exit string
		green        bool
	}{
		"both say pass":           {pass, "0\n", true},
		"the tests failed":        {pass, "1\n", false},
		"the tests were cut off":  {pass, "", false},
		"the check was left out":  {`{"Checks":null}`, "0\n", false},
		"the check failed":        {strings.Replace(pass, "pass", "fail", 1), "0\n", false},
		"the engine's one passed": {strings.Replace(pass, "runner-tests", "engine-tests", 1), "0\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			report := filepath.Join(dir, "report.json")
			require.NoError(t, os.WriteFile(report, []byte(tc.report), 0o644))
			if tc.exit != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "exit"), []byte(tc.exit), 0o644))
			}
			out, err := exec.Command("bash", "engine-ran.sh", report, dir, "runner-tests").CombinedOutput()
			require.Equal(t, tc.green, err == nil, string(out))
		})
	}
}

// runner.sh with a stand-in for npm: it ends with what the tests came to, although their
// output goes through another program.
func TestAFailureOfTheRunnersTestsIsRed(t *testing.T) {
	bash, err := exec.LookPath("bash")
	require.NoError(t, err)
	script, err := os.ReadFile("runner/runner.sh")
	require.NoError(t, err)
	for tests, exit := range map[string]string{"exit 0": "0", "exit 3": "3"} {
		t.Run(tests, func(t *testing.T) {
			root, bin, out := t.TempDir(), t.TempDir(), t.TempDir()
			write := func(path, body string) {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o755))
			}
			at := filepath.Join(root, "tools", "dogfood", "runner", "runner.sh")
			write(at, string(script))
			write(filepath.Join(root, "tools", "ci", "own-network.sh"), "#!"+bash+"\nexec \"$@\"\n")
			require.NoError(t, os.MkdirAll(filepath.Join(root, "runner", "node_modules"), 0o755))
			write(filepath.Join(bin, "npm"), "#!"+bash+"\n"+`[ "$*" = test ] && [ "$AF_RUNNER_PART" = 2/4 ] && [ "$AF_SKIP_DESKTOP" = 1 ] && [ -n "$AF_RUNNER_PART_REPORT" ] || exit 9; echo said; echo failed >&2`+"\n"+tests+"\n")
			cmd := exec.Command(bash, at)
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "RUNNER_PART=2/4", "RUNNER_OUT=" + out}
			said, err := cmd.CombinedOutput()
			require.Equal(t, exit == "0", err == nil, string(said))
			came, err := os.ReadFile(filepath.Join(out, "exit"))
			require.NoError(t, err)
			require.Equal(t, exit, strings.TrimSpace(string(came)), string(said))
			log, err := os.ReadFile(filepath.Join(out, "log"))
			require.NoError(t, err)
			require.Equal(t, "said\nfailed\n", string(log))
		})
	}
}

// Each runner bug in dogfood-proof.yml has to lead to one part.
func TestAPlantedRunnerBugLeadsToOnePart(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/dogfood-proof.yml")
	require.NoError(t, err)
	_, after, found := strings.Cut(string(workflow), "\n  planted-in-the-runner:\n")
	require.True(t, found)
	list, _, found := strings.Cut(after, "\n    uses: ./.github/workflows/dogfood-runner.yml\n")
	require.True(t, found)
	plants := regexp.MustCompile(`(?m)^          - ([a-z-]+)$`).FindAllStringSubmatch(list, -1)
	require.NotEmpty(t, plants)
	for _, p := range plants {
		out, err := exec.Command("bash", "runner-part.sh", p[1], "4").CombinedOutput()
		require.NoError(t, err, string(out))
		require.Regexp(t, `^[1-4]\n$`, string(out))
	}
	for _, other := range []string{"migration-loses-data", "no-such-bug"} {
		out, err := exec.Command("bash", "runner-part.sh", other, "4").CombinedOutput()
		require.Error(t, err, string(out))
	}
}
