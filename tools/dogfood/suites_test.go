package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// ci.yml and suites/antifailure.yaml run the same suites for as long as
// both exist. A setting raised in one of them alone would let the other pass
// with less.
func TestTheSuitesRunWhatCIRuns(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		return string(raw)
	}
	ci, manifest := read("../../.github/workflows/ci.yml"), read("suites/antifailure.yaml")
	lint, enterprise, edition := read("suites/lint.sh"), read("suites/enterprise.sh"), read("suites/edition.sh")

	web := read("suites/enterprise-web.sh")

	want := regexp.MustCompile(`(?m)^version=(v[0-9.]+)$`).FindStringSubmatch(lint)
	require.NotNil(t, want, "lint.sh names the linter's version")
	versions := regexp.MustCompile(`(?s)golangci/golangci-lint-action@[^\n]*\n\s+with:\n\s+version: (v[0-9.]+)`).FindAllStringSubmatch(ci, -1)
	require.NotEmpty(t, versions)
	for _, v := range versions {
		require.Equal(t, want[1], v[1], "lint.sh and ci.yml use one linter")
	}

	// In two parts, because the search below reads this file too.
	paid := "antifailure/antifailure" + "/ee"
	for _, both := range []struct{ line, script string }{
		{"go test ./... -race -count=1 -timeout 15m", enterprise},
		{"for f in soc2.md soc2.json hipaa.md hipaa.json coverage.md; do", enterprise},
		{"AF_REQUIRE_DATABASE", enterprise},
		{"grep -rn --include='*.go' '" + paid + "' engine tools", edition},
		{"grep -E 'antifailure/(antifailure/)?ee/'", edition},
		{"gofmt -l engine tools", lint},
		{"npm --prefix ee/web run typecheck\n", web},
		{"npm --prefix ee/web test\n", web},
		{"-e 'antifailure-ee' -e 'ee/web' web/apps web/packages", web},
	} {
		require.Contains(t, ci, both.line)
		require.Contains(t, both.script, both.line)
	}
	require.Contains(t, read("suites/postgres.sh"), "-c fsync=off", "with syncs these tests wait for whatever else uses the disk")
	require.Contains(t, enterprise, "start_postgres enterprise")
	require.Contains(t, web, "start_postgres enterprise-web")
	require.Contains(t, web, "export AF_REQUIRE_DATABASE=1\n")
	require.Contains(t, ci, "cd tools && go test ./... -count=1 -timeout 5m")
	require.Contains(t, read("suites/gates.sh"), "go test ./... -count=1 -timeout 5m")
	require.Contains(t, read("suites/runner.sh"), "own-network.sh env AF_SKIP_DESKTOP=1 npm test")

	// A script nobody declares is a suite nobody runs.
	scripts, err := filepath.Glob("suites/*.sh")
	require.NoError(t, err)
	for _, script := range scripts {
		if name := filepath.Base(script); name != "postgres.sh" {
			require.Contains(t, manifest, "command: ./"+name+"\n")
		}
	}
}

// `af ci` is green for a change it decides needs no check, so green alone does not
// say that the suites ran.
func TestARunThatLeftOutASuiteIsNotAPass(t *testing.T) {
	manifest, err := os.ReadFile("suites/antifailure.yaml")
	require.NoError(t, err)
	var all []string
	for _, m := range regexp.MustCompile(`(?m)^  - name: (.+)$`).FindAllStringSubmatch(string(manifest), -1) {
		all = append(all, `{"Name":"`+m[1]+`","Verdict":"pass"}`)
	}
	require.Len(t, all, 9)
	for name, tc := range map[string]struct {
		checks string
		green  bool
	}{
		"all passed":    {strings.Join(all, ","), true},
		"none ran":      {"", false},
		"one left out":  {strings.Join(all[1:], ","), false},
		"one blocked":   {strings.Join(all[1:], ",") + "," + strings.Replace(all[0], "pass", "blocked", 1), false},
		"none recorded": {"null", false},
	} {
		t.Run(name, func(t *testing.T) {
			report := filepath.Join(t.TempDir(), "report.json")
			body := `{"Checks":[` + tc.checks + `]}`
			if tc.checks == "null" {
				body = `{"Checks":null}`
			}
			require.NoError(t, os.WriteFile(report, []byte(body), 0o644))
			out, err := exec.Command("bash", "suites-ran.sh", report).CombinedOutput()
			require.Equal(t, tc.green, err == nil, string(out))
		})
	}
}

// The edition check says clean only when it searched and found nothing. It used
// to say so for a binary full of paid code, because head closed the pipe that
// grep was still writing to.
func TestTheEditionCheckSaysCleanOnlyWhenItLooked(t *testing.T) {
	const paid = "github.com/antifailure/antifailure" + "/ee/engine/license"
	bash, err := exec.LookPath("bash")
	require.NoError(t, err)
	script, err := os.ReadFile("suites/edition.sh")
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		strings string // the strings program, empty for none installed
		grep    string // a grep in place of the real one
		source  string
		green   bool
		says    string
	}{
		"none":                {strings: "echo main.main", green: true, says: "no enterprise symbols"},
		"one match":           {strings: "echo main.main; echo " + paid, says: "contains enterprise package paths"},
		"5000 matches":        {strings: `i=0; while [ $i -lt 5000 ]; do echo "` + paid + `/$i/a/longer/path/to/fill/the/pipe"; i=$((i+1)); done`, says: "contains enterprise package paths"},
		"no strings program":  {says: "was not searched"},
		"strings fails":       {strings: "echo main.main; exit 3", says: "was not searched"},
		"strings is empty":    {strings: "exit 0", says: "was not searched"},
		"grep fails":          {strings: "echo main.main", grep: `case "$1" in -E) exit 2 ;; *) exit 1 ;; esac`, says: "the community binary was not searched"},
		"an import":           {strings: "echo main.main", source: "import \"" + paid + "\"\n", says: "imports ee"},
		"an import, and more": {strings: "echo " + paid, source: "import \"" + paid + "\"\n", says: "contains enterprise package paths"},
	} {
		t.Run(name, func(t *testing.T) {
			root, bin := t.TempDir(), t.TempDir()
			write := func(path, body string, mode os.FileMode) {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(body), mode))
			}
			// Only these programs, so that none is what the machine has.
			for _, tool := range []string{"dirname", "grep", "mktemp", "rm", "head"} {
				if tool == "grep" && tc.grep != "" {
					continue
				}
				at, err := exec.LookPath(tool)
				require.NoError(t, err)
				require.NoError(t, os.Symlink(at, filepath.Join(bin, tool)))
			}
			sh := "#!" + bash + "\n"
			write(filepath.Join(bin, "go"), sh+`while [ "$1" != -o ]; do shift; done; echo binary > "$2"`+"\n", 0o755)
			if tc.strings != "" {
				write(filepath.Join(bin, "strings"), sh+tc.strings+"\n", 0o755)
			}
			if tc.grep != "" {
				write(filepath.Join(bin, "grep"), sh+tc.grep+"\n", 0o755)
			}
			write(filepath.Join(root, "engine", "cmd", "af", "main.go"), "package main\n"+tc.source, 0o644)
			write(filepath.Join(root, "tools", "tool.go"), "package tools\n", 0o644)
			write(filepath.Join(root, "tools", "dogfood", "suites", "edition.sh"), string(script), 0o755)

			cmd := exec.Command(bash, filepath.Join(root, "tools", "dogfood", "suites", "edition.sh"))
			cmd.Env = []string{"PATH=" + bin, "TMPDIR=" + t.TempDir()}
			out, err := cmd.CombinedOutput()
			require.Equal(t, tc.green, err == nil, string(out))
			require.Contains(t, string(out), tc.says)
			require.Less(t, strings.Count(string(out), "\n"), 12, "the reason stays inside the report")
		})
	}
}
