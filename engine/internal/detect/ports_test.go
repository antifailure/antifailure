package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStagePorts(t *testing.T) {
	const file = "FROM alpine AS base\nEXPOSE 8080\nFROM base AS dev\nEXPOSE 16157\nFROM base\nEXPOSE 6157 3000\n"
	for _, tc := range []struct {
		name, compose, target string
		ports                 []string
	}{
		{"final", "", "", []string{"8080", "6157", "3000"}},
		{"published", "build: .\n    ports: [\"80:6157\"]", "", []string{"6157", "8080", "3000"}},
		{"long", "build: .\n    ports:\n      - 53:53/udp\n      - target: 3000\n        published: 80", "", []string{"3000", "8080", "6157"}},
		{"selected", "build:\n      context: .\n      target: dev", "dev", []string{"8080", "16157"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"Dockerfile": file}
			if tc.compose != "" {
				files["compose.yaml"] = "services:\n  web:\n    " + tc.compose + "\n"
			}
			res := run(t, "web", files)
			s := serviceNamed(t, res.Draft, "web")
			require.Equal(t, tc.target, s.Build.Target)
			for _, q := range res.Questions {
				if q.ID == "service.web.port" {
					require.Equal(t, tc.ports, q.Options)
					require.Equal(t, tc.ports[0], q.Default)
					return
				}
			}
			t.Fatal("missing port choices")
		})
	}
}

func TestThePublishedServiceIsTheApp(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"alpha/Dockerfile": "FROM alpine\nEXPOSE 8000\nCMD [\"a\"]\n",
		"zeta/Dockerfile":  "FROM alpine\nEXPOSE 8000\nCMD [\"z\"]\n",
		"compose.yaml":     "services:\n  alpha:\n    build: ./alpha\n  zeta:\n    build: ./zeta\n    ports: [\"80:8000\"]\n",
	})
	require.Equal(t, "zeta", res.Draft.Services[0].Name)
	require.False(t, res.Draft.Services[0].Optional)
	require.True(t, serviceNamed(t, res.Draft, "alpha").Optional)
}

func TestANodeImageThatComposeNamesUsesThePackageScript(t *testing.T) {
	res := run(t, "web", map[string]string{
		"deploy/web.Dockerfile": "FROM node:22\nCOPY . .\nEXPOSE 8000\n",
		"package.json":          `{"name":"web","scripts":{"start":"node index.js"}}`,
		"compose.yaml":          "services:\n  web:\n    build:\n      context: .\n      dockerfile: deploy/web.Dockerfile\n",
	})
	require.Equal(t, "npm run start", serviceNamed(t, res.Draft, "web").Command)
}
