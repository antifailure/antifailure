package cli_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

func TestInitImageEvidence(t *testing.T) {
	for _, tc := range []struct {
		instruction string
		exposed     bool
	}{
		{"EXPOSE 8080", true},
		{"HEALTHCHECK CMD wget http://localhost:8080/", false},
	} {
		t.Run(tc.instruction, func(t *testing.T) {
			dir := repoWith(t, map[string]string{
				"Dockerfile":        "FROM nginx\n" + tc.instruction + "\n",
				"bundle/Dockerfile": "FROM node\nCMD npm run build\n",
				"compose.yaml": `services:
  web:
    build: .
    environment: [REDIS_URL=redis://cache:6379]
    depends_on:
      tracing: {required: false}
  tracing:
    profiles: [debug]
    image: tools/tracing
  cache:
    image: redis:7
`,
			})
			got := runCLI(t, dir, nil, "init", "--non-interactive")
			require.Zero(t, got.code, got.stderr)
			m, err := manifest.Load(filepath.Join(dir, manifest.FileName))
			require.NoError(t, err)
			require.Len(t, m.Services, 2)
			require.Equal(t, 8080, m.Services[0].Port)
			require.Equal(t, []string{"cache"}, m.Services[0].DependsOn)
			require.False(t, m.Services[1].Optional)
			require.Contains(t, got.stdout, "tracing")
			require.Contains(t, got.stdout, "bundle/Dockerfile")
			require.NotContains(t, got.stdout, "Found no command")
			if tc.exposed {
				require.Contains(t, got.stdout, "exposes port 8080")
			} else {
				require.NotContains(t, got.stdout, "exposes port 8080")
			}
		})
	}
}

func TestInitCannotLeaveOnlyTheHelper(t *testing.T) {
	for _, tc := range []struct{ source, recipe string }{
		{"api = FastAPI()", ""},
		{"", "FROM python:3.12\nCOPY . .\nCMD [\"uvicorn\",\"pkg.server:app\",\"--port\",\"8123\"]\n"},
		{"", ""},
	} {
		files := map[string]string{
			".github/workflows/release.yml": "jobs:\n  publish:\n    steps:\n      - run: docker build -t team/shop .\n",
			"requirements.txt":              "fastapi\nuvicorn\n",
			"compose.yaml":                  "services:\n  tools: {image: org/dashboard, ports: [9000]}\n  shop: {image: team/shop}\n",
		}
		if tc.source != "" {
			files["main.py"] = tc.source
		}
		if tc.recipe != "" {
			files["Dockerfile"] = tc.recipe
		}
		dir := repoWith(t, files)
		got := runCLI(t, dir, nil, "init")
		file := filepath.Join(dir, manifest.FileName)
		if tc.source == "" && tc.recipe == "" {
			require.NotZero(t, got.code, got.stdout)
			require.Contains(t, got.stderr, "service.shop.command")
			require.NoFileExists(t, file)
			continue
		}
		require.Zero(t, got.code, got.stderr)
		m, err := manifest.Load(file)
		require.NoError(t, err)
		require.Equal(t, "shop", m.OpenedService())
		require.Equal(t, "shop", m.Name)
		require.False(t, m.Services[0].Optional)
		if tc.recipe == "" {
			require.Contains(t, m.Services[0].Command, "main:api")
		} else {
			require.Empty(t, m.Services[0].Command)
			require.Equal(t, 8123, m.Services[0].Port)
		}
	}
}
