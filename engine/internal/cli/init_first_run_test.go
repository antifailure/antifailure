package cli_test

import (
	"os"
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

func TestInitKeepsReleaseConfiguration(t *testing.T) {
	dir := repoWith(t, map[string]string{
		"Dockerfile":                    "FROM python\nCOPY . /app\nEXPOSE 8080\nCMD serve",
		".devcontainer/compose.yml":     "services:\n  devcontainer: {build: .}\n",
		".devcontainer/Dockerfile":      "FROM python\nCMD debug",
		"manage.py":                     "# manager",
		"migrations/alembic.ini":        "[alembic]",
		"migrations/env.py":             `current_app.extensions["migrate"]`,
		"bin/docker-entrypoint":         "create_db() {\n exec /app/manage.py database create_tables\n}\n",
		".github/workflows/release.yml": "jobs:\n  publish:\n    steps:\n      - run: docker build -t team/site .\n",
		"compose.yaml": `services:
  site:
    image: team/site
    ports: [8080]
    environment: [ROOT_URL=http://localhost,PORT=8080]
    depends_on: [helper]
  helper:
    image: tools/adapter
    environment: {MODE: basic, STORAGE_SERVICE: "${STORE:-}", OPTIONAL_KEY: "${APP_KEY:-}"}
`})
	got := runCLI(t, dir, nil, "init")
	require.Zero(t, got.code, got.stderr)
	m, err := manifest.Load(filepath.Join(dir, manifest.FileName))
	require.NoError(t, err)
	require.Len(t, m.Services, 2)
	site := m.Services[0]
	require.Equal(t, "site", site.Name)
	require.Equal(t, "/app/manage.py database create_tables", site.CreateIfEmpty)
	require.Equal(t, "python manage.py db upgrade", site.Migrate)
	require.Equal(t, []string{"helper"}, site.DependsOn)
	require.Len(t, site.Env, 2)
	require.True(t, site.Env[1].PublicURL)
	require.Len(t, m.Services[1].Env, 2)
	require.Equal(t, "basic", m.Services[1].Env[0].Value)
	empty := m.Services[1].Env[1]
	require.Equal(t, "STORAGE_SERVICE", empty.Name)
	require.Empty(t, empty.Value)
	require.Empty(t, empty.StoredName("helper"))
}

func TestInitNamedRecipeAnswer(t *testing.T) {
	const tail = ` AS release
COPY ./meter/. /app/meter/
EXPOSE 61208
CMD ["sh","-c","python -m meter ${METER_OPT}"]
FROM release AS full
FROM full AS dev
`
	files := map[string]string{
		"docker-files/alpine.Dockerfile": "FROM alpine" + tail,
		"docker-files/ubuntu.Dockerfile": "FROM ubuntu" + tail,
		"pyproject.toml":                 "[project]\nname='meter'\ndependencies=['fastapi']\n[project.scripts]\nmeter='meter:main'\n",
		"docker-compose/compose.yaml":    "services:\n  meter:\n    image: org/meter:latest-full\n    environment: [METER_OPT=-w]\n",
		"meter/main.py":                  "# test\n",
		".dockerignore":                  "*\n!meter/**/*.py\n!pyproject.toml\n",
	}
	for _, doc := range []bool{true, false} {
		if doc {
			files["README.md"] = "docker build -f docker-files/ubuntu.Dockerfile --target full .\n"
		} else {
			delete(files, "README.md")
		}
		dir := repoWith(t, files)
		got := runCLI(t, dir, nil, "init")
		f := filepath.Join(dir, manifest.FileName)
		if !doc {
			require.NotZero(t, got.code)
			require.NoFileExists(t, f)
			const answer = "service.meter.dockerfile=docker-files/ubuntu.Dockerfile"
			require.Contains(t, prose(got.stderr), "--answer "+answer)
			got = runCLI(t, dir, nil, "init", "--answer", answer)
		} else {
			body, err := os.ReadFile(f)
			require.NoError(t, err, got.stderr)
			require.Contains(t, string(body), "docker-files/alpine.Dockerfile")
		}
		require.Zero(t, got.code, got.stderr)
		m, err := manifest.Load(f)
		require.NoError(t, err)
		require.Len(t, m.Services, 1)
		s := m.Services[0]
		require.Equal(t, "docker-files/ubuntu.Dockerfile", s.Build.Dockerfile)
		require.Equal(t, "full", s.Build.Target)
		require.Equal(t, 61208, s.Port)
		require.Empty(t, s.Command)
		require.Equal(t, "-w", s.Env[0].Value)
	}
}

func TestInitWebpackMakeNote(t *testing.T) {
	files := map[string]string{
		"package.json":      `{"scripts":{"start":"make dev"},"devDependencies":{"webpack-dev-server":"5.2.6"}}`,
		"Makefile":          "SERVER = ./node_modules/.bin/webpack serve --mode development\ndev: css\n\t$(SERVER)\n",
		"webpack.config.js": `module.exports = {devServer: {host:'localhost',server: process.env.CLOUD ? 'http' : 'https'}}`,
	}
	body, _ := initManifest(t, files)
	const note = "# Make still builds the assets. Webpack listens beyond localhost so the app copy can reach it over HTTP."
	require.Contains(t, body, note+"\n    command: npm run start -- \"SERVER=CLOUD=1 ")
	files["Makefile"] = "dev: css\n\tstart-server\n"
	body, _ = initManifest(t, files)
	require.Contains(t, body, "command: npm run start\n")
	require.NotContains(t, body, note)
}
