package detect_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// This is the Bonfire layout with no credentials or trading implementation.
func TestRuntimeOwnership_HelperImageIsNotAWebService(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json":           `{"name":"research-dashboard","dependencies":{"next":"15"},"scripts":{"start":"next start -p 3100"}}`,
		"dashboard/Dockerfile":             "FROM node:22\nEXPOSE 3100\nCMD [\"node\",\"server.js\"]\n",
		"engine/agents/sandbox/Dockerfile": "FROM python:3.12-slim\nWORKDIR /sandbox\nUSER nobody\n",
		"alembic.ini":                      "[alembic]\nscript_location = migrations\n",
	})
	require.Len(t, res.Draft.Services, 1)
}

func TestRuntimeOwnership_OrphanMigrationRequiresAnOwner(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"alembic.ini":            "[alembic]\n",
	})
	var migration string
	for _, q := range res.Questions {
		if q.ID == "migration.research.service" {
			migration = q.Migration
		}
	}
	require.Equal(t, "alembic upgrade head", migration)
}

func TestRuntimeOwnership_OrphanMigrationIsNotAssignedBySortOrder(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"alembic.ini":            "[alembic]\n",
	})
	require.Empty(t, serviceNamed(t, res.Draft, "dashboard").Migrate)
}

func TestRuntimeOwnership_ComposeCanSupplyTheImageCommand(t *testing.T) {
	res := run(t, "research", map[string]string{
		"compose.yaml":       "services:\n  api:\n    build: ./runtime\n    command: python app.py\n    ports:\n      - '8080:8080'\n",
		"runtime/Dockerfile": "FROM python:3.12-slim\nWORKDIR /app\n",
	})
	svc := serviceNamed(t, res.Draft, "api")
	var dockerfile string
	if svc.Build != nil {
		dockerfile = svc.Build.Dockerfile
	}
	require.Equal(t, "runtime/Dockerfile", dockerfile)
}

func TestRuntimeOwnership_UniqueLocalMigrationKeepsItsOwner(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"ui","dependencies":{"next":"15"}}`,
		"dashboard/alembic.ini":  "[alembic]\n",
	})
	require.Equal(t, "alembic upgrade head", serviceNamed(t, res.Draft, "ui").Migrate)
}

func TestRuntimeOwnership_InheritedRuntimeIsReportedAsUnassigned(t *testing.T) {
	res := run(t, "research", map[string]string{
		"dashboard/package.json": `{"name":"dashboard","dependencies":{"next":"15"}}`,
		"proxy/Dockerfile":       "FROM nginx:stable\n",
	})
	require.Equal(t, []string{"proxy/Dockerfile"}, res.UnassignedImages)
}

func TestRuntimeOwnership_AssignedImageIsNotReportedMissing(t *testing.T) {
	res := run(t, "research", map[string]string{
		"compose.yaml":       "services:\n  api:\n    build: ./runtime\n    command: python app.py\n    ports:\n      - '8080:8080'\n",
		"runtime/Dockerfile": "FROM python:3.12-slim\nWORKDIR /app\n",
	})
	require.Empty(t, res.UnassignedImages)
}

// Two Vercel crons and one web service at the root, with supabase db push in
// the repository, used to ask which image runs the migration: the crons sat
// at the root too, so three candidates looked equally like an owner. A cron
// only calls a route on the web service, so the web service is the one owner
// and the question is not asked.
func TestRuntimeOwnership_VercelCronsDoNotCompeteForTheMigrationOwner(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"package.json":         `{"name":"shop","dependencies":{"next":"16"},"scripts":{"start":"next start"}}`,
		"supabase/config.toml": "project_id = \"abc\"\n",
		"vercel.json": `{"crons":[` +
			`{"path":"/api/cron/publish","schedule":"0 * * * *"},` +
			`{"path":"/api/cron/metrics","schedule":"0 2 * * *"}]}`,
	})
	for _, q := range res.Questions {
		require.NotEqual(t, "migration.supabase.service", q.ID, "a cron is not an owner, so there is nothing to ask")
	}
	for _, s := range res.Draft.Services {
		if s.Kind == schema.ServiceCron {
			require.Empty(t, s.Migrate, "%s is a schedule and must not run a migration", s.Name)
		}
	}
}

func TestComposeStart(t *testing.T) {
	for _, tc := range []struct {
		field   string
		args    []string
		command string
	}{
		{"command: start-single-node --store 'a b'", []string{"start-single-node", "--store", "a b"}, ""},
		{"command: [start-single-node, 'a b', '', '$$HOME']", []string{"start-single-node", "a b", "", "$HOME"}, ""},
		{"command:\n      - start-single-node\n      - 'a b'", []string{"start-single-node", "a b"}, ""},
		{"entrypoint: [sh, -c]\n    command: ['echo $$HOME']", nil, "sh -c 'echo $HOME'"},
		{"command: [serve, '$LOGIN']", nil, ""},
		{"command: serve ${PORT}", nil, ""},
		{"command: [serve, --password, canarytext]", nil, ""},
	} {
		res := run(t, "demo", map[string]string{
			"compose.yaml": "services:\n  db:\n    build: .\n    ports: [8080]\n    " + tc.field + "\n",
			"Dockerfile":   "FROM scratch\nENTRYPOINT [\"/db\"]\nCMD [\"help\"]\n",
			".env":         "LOGIN=canarytext\n",
		})
		s := serviceNamed(t, res.Draft, "db")
		require.Equal(t, tc.command, s.Command, tc.field)
		require.Equal(t, tc.args, s.Args, tc.field)
		require.NotContains(t, fmt.Sprint(res.Findings), "canarytext")
	}
}

func TestStartBelongsToBuild(t *testing.T) {
	for _, tc := range []struct {
		base, start, want string
	}{
		{"nginx", "", ""},
		{"alpine", "ENTRYPOINT [\"/app\"]", ""},
		{"node:22", "CMD [\"node\",\"app.js\"]", ""},
		{"node:22", "", "npm run start"},
	} {
		files := map[string]string{
			"package.json": `{"name":"demo","scripts":{"start":"node index.js"},"dependencies":{"express":"5"}}`,
			"Dockerfile":   "FROM node AS builder\nCOPY . .\nFROM " + tc.base + "\nCOPY . .\nEXPOSE 8080\n" + tc.start + "\n",
		}
		s := serviceNamed(t, run(t, "demo", files).Draft, "demo")
		require.Equal(t, tc.want, s.Command, tc.base)
		require.Empty(t, s.Args)
		require.Equal(t, 8080, s.Port)
	}
	local := run(t, "demo", map[string]string{
		"web/package.json": `{"name":"web","scripts":{"start":"node index.js"},"dependencies":{"express":"5"}}`,
		"web/Dockerfile":   "FROM node AS base\nFROM base\nCOPY . .\nEXPOSE 8080\n",
	})
	require.Equal(t, "npm run start", serviceNamed(t, local.Draft, "web").Command)
	other := run(t, "demo", map[string]string{
		"web/package.json": `{"name":"demo","scripts":{"start":"node index.js"},"dependencies":{"express":"5"}}`,
		"Dockerfile":       "FROM node\nCOPY . .\nEXPOSE 8080\n",
	})
	require.Empty(t, serviceNamed(t, other.Draft, "demo").Command)
	res := run(t, "demo", map[string]string{
		"Dockerfile":   "FROM nginx\nEXPOSE 8080\n",
		"compose.yaml": "services:\n  demo:\n    image: other/tool:1\n    command: npm start\n    ports:\n      - '8080:8080'\n",
	})
	s := serviceNamed(t, res.Draft, "demo")
	require.Equal(t, "Dockerfile", s.Build.Dockerfile)
	require.Empty(t, s.Command)
	require.Empty(t, s.Args)
}

func TestPackageStartNeedsNode(t *testing.T) {
	files := map[string]string{
		"go.mod":          "module test.invalid/demo\ngo 1.25\n",
		"ui/package.json": `{"name":"static","scripts":{"preview":"vite preview"},"dependencies":{"vite":"6"}}`,
	}
	s := serviceNamed(t, run(t, "demo", files).Draft, "static")
	require.Equal(t, "ui", s.Path)
	require.Empty(t, s.Command)
	require.Empty(t, s.Args)
	files[".dockerignore"] = "go.mod\n"
	require.Equal(t, "npm run preview", serviceNamed(t, run(t, "demo", files).Draft, "static").Command)
}

func TestComposeReadsServiceFieldsOnly(t *testing.T) {
	for _, field := range []string{
		"build: .\n    environment: {entrypoint: private-canary}",
		"build: .\n    environment:\n      command: private-canary",
		"build: .\n    labels:\n      entrypoint: private-canary\n      image: other/app\n      ports: [9000]",
		"build:\n      context: .\n      args:\n        command: private-canary\n        dockerfile: other",
	} {
		res := run(t, "web", map[string]string{
			"compose.yaml": "services:\n  web:\n    ports: [8000]\n    " + field + "\n",
		})
		s := serviceNamed(t, res.Draft, "web")
		require.Empty(t, s.Args, field)
		require.Empty(t, s.Command, field)
		require.Nil(t, s.Build, field)
		require.Equal(t, 8000, s.Port, field)
	}
}

func TestProcfileStartsImageWithoutCMD(t *testing.T) {
	files := map[string]string{
		"Dockerfile": "FROM python:3.12-slim\nWORKDIR /app\nCOPY . .\nEXPOSE 8000\n",
		"Procfile":   "web: python -m http.server 8000\n",
	}
	require.Equal(t, "python -m http.server 8000", serviceNamed(t, run(t, "web", files).Draft, "web").Command)
	files["Dockerfile"] += "CMD [\"serve\"]\n"
	require.Empty(t, serviceNamed(t, run(t, "web", files).Draft, "web").Command)
}

func TestNodeBaseAfterPlatformFlag(t *testing.T) {
	res := run(t, "web", map[string]string{
		"Dockerfile":   "FROM --platform=linux/amd64 node:22\nCOPY . .\nEXPOSE 8000\n",
		"package.json": `{"name":"web","scripts":{"start":"node index.js"}}`,
	})
	require.Equal(t, "npm run start", serviceNamed(t, res.Draft, "web").Command)
}

// A published image can hold one program and no shell. A program that this
// repository builds in is a choice, so it stays.
func TestAnEntrypointThatNamesTheImagesOwnStart(t *testing.T) {
	for from, want := range map[string]string{"image: acme/app:1": "", "build: .": "/app"} {
		res := run(t, "web", map[string]string{"compose.yaml": "services:\n  web:\n    " + from + "\n    ports: [8000]\n    entrypoint: [/app]\n"})
		s := serviceNamed(t, res.Draft, "web")
		require.Equal(t, want, s.Command, from)
		require.Empty(t, s.Args)
	}
}

func TestComposeOrdinaryStarts(t *testing.T) {
	for _, tc := range []struct {
		field   string
		args    []string
		command string
	}{
		{"command: curl --user-agent app", []string{"curl", "--user-agent", "app"}, ""},
		{"command: gunicorn -u www-data", []string{"gunicorn", "-u", "www-data"}, ""},
		{"command: postgres -c max_connections=200", []string{"postgres", "-c", "max_connections=200"}, ""},
		{"command: redis-server --requirepass $$REDIS_PASSWORD", []string{"redis-server", "--requirepass", "$REDIS_PASSWORD"}, ""},
		{"command: python -u app.py", []string{"python", "-u", "app.py"}, ""},
		{"command: mysqld --user=mysql", []string{"mysqld", "--user=mysql"}, ""},
		{"command: gunicorn --user nobody app", []string{"gunicorn", "--user", "nobody", "app"}, ""},
		{`command: "serve -u alice:"`, []string{"serve", "-u", "alice:"}, ""},
		{`command: sh -c 'exec redis-server --requirepass "$$REDIS_PASSWORD"'`, []string{"sh", "-c", `exec redis-server --requirepass "$REDIS_PASSWORD"`}, ""},
		{`command: [serve, --password, '$$PASS canarytext']`, nil, ""},
		{`command: [serve, --password, '$${PASS:-canarytext}']`, nil, ""},
		{`command: serve --port ${PORT:-3000}`, []string{"serve", "--port", "3000"}, ""},
		{`command: [serve, '${PORT-3000}']`, []string{"serve", "3000"}, ""},
		{`entrypoint: ${APP:-serve} --port ${PORT-3000}`, nil, "serve --port 3000"},
		{`command: serve ${PORT:-${OTHER:-3000}}`, nil, ""},
		{`command: serve ${PORT:?canarytext}`, nil, ""},
		{`command: serve --token ${TOKEN:-canarytext}`, nil, ""},
		{`command: serve $${PORT:-3000}`, []string{"serve", "${PORT:-3000}"}, ""},
	} {
		t.Run(tc.field, func(t *testing.T) {
			res := run(t, "web", map[string]string{"compose.yaml": "services:\n  web:\n    build: .\n    ports: [8000]\n    " + tc.field + "\n"})
			s := serviceNamed(t, res.Draft, "web")
			require.Equal(t, tc.args, s.Args)
			require.Equal(t, tc.command, s.Command)
			require.NotContains(t, fmt.Sprint(res.Findings), "canarytext")
		})
	}
}
