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

// ci.yml's engine tests and engine/engine.sh run the same tests for as long as both
// exist. A variable that only one of them sets can turn a test into a skip there.
func TestTheEnginesTestsRunAsInCI(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		return string(raw)
	}
	ci, workflow, script := read("../../.github/workflows/ci.yml"), read("../../.github/workflows/dogfood-engine.yml"), read("engine/engine.sh")
	job := regexp.MustCompile(`(?ms)^  engine-tests:\n.*?^      - name: Nothing was left behind$`).FindString(ci)
	require.NotEmpty(t, job, "ci.yml has the engine tests")
	step := job[strings.Index(job, "      - name: Test\n"):]

	const run = "go run ./tools/enginetest ."
	require.Contains(t, step, "        run: "+run+"\n")
	require.Contains(t, script, run+` 2>&1 | tee "$ENGINE_OUT/log" || status=$?`)

	want, got := map[string]string{}, map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^          ([A-Z_]+): (.*)$`).FindAllStringSubmatch(step, -1) {
		want[m[1]] = strings.Trim(m[2], "'")
	}
	for _, m := range regexp.MustCompile(`(?m)^export ([A-Z_]+)='(.*)'$`).FindAllStringSubmatch(script, -1) {
		got[m[1]] = m[2]
	}
	require.Equal(t, "${{ matrix.shard }}/6", want["AF_ENGINE_SHARD"])
	require.Contains(t, want, "AF_SHARD_REPORT")
	delete(want, "AF_ENGINE_SHARD")
	delete(want, "AF_SHARD_REPORT")
	require.NotEmpty(t, want)
	require.Equal(t, want, got)

	require.Contains(t, job, "shard: [1, 2, 3, 4, 5, 6]")
	require.Contains(t, workflow, `'["1","2","3","4","5","6"]'`)
	require.Contains(t, workflow, "ENGINE_PART: ${{ steps.part.outputs.part }}/6")

	// Both also run after a merge, and a run that has started there is not cut off.
	onMain := regexp.MustCompile(`(?m)^on:\n(?:  #.*\n)*  push:\n    branches: \[main\]\n`)
	require.Regexp(t, onMain, ci)
	// The new ones have no start of their own: ci.yml calls them and its required check
	// waits for them, for a draft too. tools/websiteonly holds when they may be left out.
	require.Contains(t, ci, "\n    uses: ./.github/workflows/dogfood-engine.yml\n")
	require.NotRegexp(t, `(?m)^  (push|pull_request|schedule):`, workflow)
	require.NotContains(t, workflow, "pull_request.draft")
	require.Contains(t, workflow, "        if: always()\n        run: cat \"$RUNNER_TEMP/engine-out/log\"")
	const keep = "\n  cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}\n"
	require.Contains(t, ci, keep)
	require.Contains(t, workflow, keep)

	// Each limit ends before the one around it, so the inner one can still say what hung.
	last := 0
	for _, limit := range [][2]string{
		{read("../enginetest/main.go"), `const testLimit = "-timeout=(\d+)m"`},
		{read("engine/antifailure.yaml"), `(?m)^    timeout: (\d+)m$`},
		{workflow, `af -C tools/dogfood/engine ci --timeout (\d+)m`},
		{workflow, `(?m)^    timeout-minutes: (\d+)\n    strategy:`},
	} {
		m := regexp.MustCompile(limit[1]).FindStringSubmatch(limit[0])
		require.NotNil(t, m, limit[1])
		minutes, err := strconv.Atoi(m[1])
		require.NoError(t, err)
		require.GreaterOrEqual(t, minutes, last+5, limit[1])
		last = minutes
	}

	for _, setup := range []string{"uses: ./.github/actions/engine-env", "uses: ./.github/actions/engine-services", "fetch-depth: 0", "fetch-tags: true"} {
		require.Contains(t, job, setup)
		require.Contains(t, workflow, setup)
	}
}

// The engine that judges its own tests can be the broken one, so its word alone is
// no pass.
func TestTheEnginesVerdictIsComparedWithItsTests(t *testing.T) {
	const pass = `{"Checks":[{"Name":"engine-tests","Verdict":"pass"}]}`
	for name, tc := range map[string]struct {
		report, exit string
		green        bool
	}{
		"both say pass":          {pass, "0\n", true},
		"the tests failed":       {pass, "1\n", false},
		"the tests were cut off": {pass, "", false},
		"the check was left out": {`{"Checks":null}`, "0\n", false},
		"the check was blocked":  {strings.Replace(pass, "pass", "blocked", 1), "0\n", false},
		"another check passed":   {strings.Replace(pass, "engine-tests", "other", 1), "0\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			report := filepath.Join(dir, "report.json")
			require.NoError(t, os.WriteFile(report, []byte(tc.report), 0o644))
			if tc.exit != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "exit"), []byte(tc.exit), 0o644))
			}
			out, err := exec.Command("bash", "engine-ran.sh", report, dir).CombinedOutput()
			require.Equal(t, tc.green, err == nil, string(out))
		})
	}
}

// engine.sh with a stand-in for go and for docker: what the tests came to is what it
// ends with, and what they left running is a failure too.
func TestAFailureOrALeftoverOfTheEnginesTestsIsRed(t *testing.T) {
	bash, err := exec.LookPath("bash")
	require.NoError(t, err)
	script, err := os.ReadFile("engine/engine.sh")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		tests, containers, networks, docker string
		exit                                string
		says                                string
	}{
		"clean":                   {exit: "0"},
		"the shared servers stay": {containers: "a1 af-clickhouse clickhouse-server\na2 af-mysql mysql-server", exit: "0"},
		"tests failed":            {tests: "exit 3", exit: "3"},
		"a container is left":     {containers: "a1 af-env-x service", exit: "1", says: "af-env-x"},
		"a network is left":       {networks: "af-net-x", exit: "1", says: "af-net-x"},
		"failed, and left one":    {tests: "exit 3", networks: "af-net-x", exit: "3", says: "af-net-x"},
		"docker does not answer":  {docker: "exit 1", exit: ""},
	} {
		t.Run(name, func(t *testing.T) {
			root, bin, out := t.TempDir(), t.TempDir(), t.TempDir()
			at := filepath.Join(root, "tools", "dogfood", "engine", "engine.sh")
			require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o755))
			require.NoError(t, os.WriteFile(at, script, 0o755))
			program := func(name, body string) {
				require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!"+bash+"\n"+body+"\n"), 0o755))
			}
			program("go", `[ "$AF_ENGINE_SHARD" = 2/5 ] && [ -n "$AF_SHARD_REPORT" ] || exit 9; echo said; echo failed >&2`+"\n"+tc.tests)
			program("docker", tc.docker+"\n"+`case "$1" in ps) printf '%s' "$CONTAINERS" ;; network) printf '%s' "$NETWORKS" ;; esac`)
			cmd := exec.Command(bash, at)
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "ENGINE_PART=2/5", "ENGINE_OUT=" + out, "CONTAINERS=" + tc.containers, "NETWORKS=" + tc.networks}
			said, err := cmd.CombinedOutput()
			require.Equal(t, tc.exit == "0", err == nil, string(said))
			require.Contains(t, string(said), tc.says)
			came, _ := os.ReadFile(filepath.Join(out, "exit"))
			require.Equal(t, tc.exit, strings.TrimSpace(string(came)), string(said))
			log, _ := os.ReadFile(filepath.Join(out, "log"))
			for _, line := range []string{"said", "failed", tc.says} {
				require.Contains(t, string(log), line, "a line that is not in the log is lost")
			}
		})
	}
}

// Each engine bug in dogfood-proof.yml has to lead to one part.
func TestAPlantedEngineBugLeadsToOnePart(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/dogfood-proof.yml")
	require.NoError(t, err)
	_, engine, found := strings.Cut(string(workflow), "\n  planted-in-the-engine:\n")
	require.True(t, found)
	plants := regexp.MustCompile(`(?m)^          - ([a-z-]+)$`).FindAllStringSubmatch(engine, -1)
	require.NotEmpty(t, plants)
	for _, p := range plants {
		out, err := exec.Command("bash", "engine-part.sh", p[1], "6").CombinedOutput()
		require.NoError(t, err, string(out))
		require.Regexp(t, `^[1-6]\n$`, string(out))
	}
	out, err := exec.Command("bash", "engine-part.sh", "migration-loses-data", "6").CombinedOutput()
	require.Error(t, err, string(out))
}
