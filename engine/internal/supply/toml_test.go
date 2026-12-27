package supply_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/pip"
)

func TestSupplyTOMLLimits(t *testing.T) {
	var wide strings.Builder
	wide.WriteString("[packages]\n")
	for i := 0; i*(i-1)/2 <= pip.MaxSearch; i++ {
		fmt.Fprintf(&wide, "pkg%d='*'\n", i)
	}
	depth := pip.MaxNested + 1
	for _, tc := range []struct{ file, body, why string }{
		{"pyproject.toml", "#" + strings.Repeat("x", pip.MaxTOML), "larger than"},
		{"uv.lock", "package=[]\n" + strings.Repeat("x.", pip.MaxParts) + "y=1", "parts"},
		{"poetry.lock", "package=[]\nx=" + strings.Repeat("[", depth) + strings.Repeat("]", depth), "nested"},
		{"Pipfile", wide.String(), "too many keys"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			start := time.Now()
			_, err := compare(t, tc.file, nil, repo{tc.file: tc.body})
			require.Less(t, time.Since(start), 2*time.Second)
			require.ErrorContains(t, err, tc.file+": ")
			require.ErrorContains(t, err, "not checked")
			require.ErrorContains(t, err, tc.why)
		})
	}
}

func TestPDMOverrides(t *testing.T) {
	const file = "pyproject.toml"
	const header = "[tool.pdm.resolution.overrides]\n"
	before := repo{file: header + "a='1.2'\nb='>=2'\nc='git+https://git.test/c'"}
	after := repo{file: header + "a='https://user:secret@files.test/a.zip'\nb='git+https://git.test/b'\nc='git+https://git.test/c'\nd='~=3.0'"}
	detail, err := compare(t, file, before, after)
	require.NoError(t, err)
	require.Contains(t, detail, "a from a download link on files.test")
	require.Contains(t, detail, "b from a version control address on git.test")
	require.NotContains(t, detail, "secret")
	require.NotContains(t, detail, "c from")
	require.NotContains(t, detail, "d from")
}

func TestPDMOverrideEntries(t *testing.T) {
	const file = "pyproject.toml"
	detail, err := compare(t, file, nil, repo{file: "[tool.pdm.resolution.overrides]\nbad=42\nok={git='https://git.test/pkg'}"})
	require.ErrorContains(t, err, "a dependency entry could not be read")
	require.Contains(t, detail, "ok from a version control address on git.test")

	detail, err = compare(t, file, nil, repo{file: "[tool.pdm.resolution.overrides]\na=' @ https://files.test/a.zip'\nb='b @ https://files.test/b.zip or this'"})
	require.ErrorContains(t, err, file)
	require.Contains(t, detail, "a from a download link on files.test")
}

func TestPoetryPluginsAndBuildConstraints(t *testing.T) {
	const file = "pyproject.toml"
	detail, err := compare(t, file, nil, repo{file: "[tool.poetry.requires-plugins]\nplug={git='https://git.test/plug'}\n[tool.poetry.build-constraints.app]\nsetuptools={url='https://files.test/s.zip'}\n"})
	require.NoError(t, err)
	require.Contains(t, detail, "plug from a version control address on git.test")
	require.Contains(t, detail, "setuptools from a download link on files.test")
}

func TestUnreadToolTables(t *testing.T) {
	const file = "pyproject.toml"
	for _, tc := range []struct{ key, value string }{
		{"tool.uv.extra-build-dependencies", "{pkg=['wheel']}"},
		{"tool.uv.dependency-metadata", "[{name='pkg', requires-dist=['wheel']}]"},
		{"tool.pdm.plugins", "['pkg']"},
		{"tool.hatch.build.hooks.custom.dependencies", "['wheel']"},
		{"tool.pdm.resolution.constraints", "['wheel']"},
		{"tool.hatch.envs.test.overrides", "{platform.linux.dependencies=['wheel']}"},
		{"tool.hatch.envs.test.overrides.matrix.scripts", "{x.dependencies=['wheel']}"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			detail, err := compare(t, file, nil, repo{file: tc.key + "=" + tc.value + "\nproject.dependencies=['pkg @ https://files.test/pkg.zip']"})
			require.ErrorContains(t, err, file+": "+tc.key)
			require.ErrorContains(t, err, "not checked")
			require.Contains(t, detail, "pkg from a download link")
		})
	}
}

func TestReadToolTables(t *testing.T) {
	const file = "pyproject.toml"
	const body = `
[tool.pdm.dev-dependencies]
test = ["pytest"]
[tool.pdm.scripts]
dependencies = "echo ok"
[tool.uv]
override-dependencies = ["pkg==1"]
exclude-dependencies = ["wheel"]
dependency-groups.dev.requires-python = ">=3.12"
[tool.uv.sources]
requires = {workspace=true}
[tool.hatch.envs.test]
dependencies = ["a @ https://files.test/a.zip"]
extra-dependencies = ["b @ https://files.test/b.zip"]
overrides.platform.linux.env-vars = {MODE="test"}
`
	detail, err := compare(t, file, nil, repo{file: body})
	require.NoError(t, err)
	require.Contains(t, detail, "a from a download link")
	require.Contains(t, detail, "b from a download link")
}
