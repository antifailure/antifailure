package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/stretchr/testify/require"
)

func TestInitPortNote(t *testing.T) {
	for _, tc := range []struct {
		name, file, body, answer string
		guess                    bool
	}{
		{"default", "Dockerfile", "FROM alpine\nCMD [\"serve\"]", "", true},
		{"framework", "package.json", `{"name":"web","scripts":{"start":"node index.js"},"dependencies":{"express":"5"}}`, "", true},
		{"project", "Dockerfile", "FROM alpine\nEXPOSE 3000 6060", "", false},
		{"user", "Dockerfile", "FROM alpine\nCMD [\"serve\"]", "3000", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "web")
			require.NoError(t, os.Mkdir(dir, 0755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.body), 0600))
			args := []string{"init", "--non-interactive"}
			if tc.answer != "" {
				args = append(args, "--answer", "service.web.port="+tc.answer)
			}
			got := runCLI(t, dir, nil, args...)
			require.Zero(t, got.code, got.stderr)
			m, body, err := manifest.LoadWithSource(filepath.Join(dir, "antifailure.yaml"))
			require.NoError(t, err)
			require.Equal(t, tc.guess, strings.Contains(string(body), "port: 3000 # Starting point. af init guessed port 3000."))
			require.Equal(t, tc.guess, m.Services[0].PortGuessed)
			edited, err := manifest.Parse([]byte(strings.Replace(string(body), "port: 3000", "port: 4000", 1)), "antifailure.yaml", dir)
			require.NoError(t, err)
			require.False(t, edited.Services[0].PortGuessed)
		})
	}
}
