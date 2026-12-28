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
