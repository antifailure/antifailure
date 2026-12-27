package detect_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReliableMember(t *testing.T) {
	res := run(t, "site", map[string]string{"web/package.json": `{"workspaces":["apps/*"]}`, "web/apps/api/package.json": `{"name":"api","scripts":{"start":"node s.js"}}`, "web/apps/api/s.js": "require('http').createServer().listen(process.env.PORT||3000)", "web/apps/lib/package.json": `{"name":"lib"}`})
	require.Len(t, res.Draft.Services, 1)
	require.Equal(t, "web/apps/api", res.Draft.Services[0].Path)
}
func TestReliableCI(t *testing.T) {
	res := run(t, "site", map[string]string{"package.json": `{"scripts":{"lint":"eslint .","test":"vitest","ci":"pnpm test"}}`, ".github/workflows/test.yml": "jobs:\n  tests:\n    steps:\n      - run: pnpm ci\n"})
	require.True(t, proposedNamed(t, res, "lint").Drafted)
	require.True(t, proposedNamed(t, res, "test").Drafted)
}
func TestReliablePrerequisite(t *testing.T) {
	res := run(t, "site", map[string]string{"package-lock.json": "{}", "package.json": `{"scripts":{"start":"node server.js","generate":"node gen.js","test":"vitest"}}`, ".github/workflows/test.yml": "jobs:\n  tests:\n    steps:\n      - run: pnpm generate\n      - run: pnpm test\n"})
	require.Contains(t, proposedNamed(t, res, "test").Note, "generate")
}
func TestReliableArgument(t *testing.T) {
	for _, cmd := range []string{"node token-server.js", "serve /auth/token", "serve --tokenizer fast", "serve --token $TOKEN --verbose", "serve token list"} {
		res := run(t, "site", map[string]string{"compose.yml": "services:\n  api:\n    build: .\n    command: " + cmd + "\n    ports: [8080]\n"})
		svc := serviceNamed(t, res.Draft, "api")
		require.Empty(t, svc.Command)
		if strings.Contains(cmd, "$TOKEN") {
			require.Empty(t, svc.Args)
		} else {
			require.Equal(t, strings.Fields(cmd), svc.Args)
		}
	}
}
func TestReliableImageCommand(t *testing.T) {
	res := run(t, "site", map[string]string{"Dockerfile": "FROM node\nCMD [\"node\",\"app.js\"]", "Dockerfile.prod": "FROM node\nCMD [\"node\",\"prod.js\"]"})
	svc := serviceNamed(t, res.Draft, "site")
	require.Equal(t, "Dockerfile.prod", svc.Build.Dockerfile)
	require.Empty(t, svc.Command)
	require.Empty(t, svc.Args)
}

func TestReliableMigrationContext(t *testing.T) {
	res := run(t, "site", map[string]string{"migrations/alembic.ini": "[alembic]", "Dockerfile": "FROM python\nCOPY . /app\nCMD [\"serve\"]\nEXPOSE 8080\n", "dashboard/package.json": `{"name":"ui","dependencies":{"next":"15"}}`})
	require.Equal(t, "alembic -c migrations/alembic.ini upgrade head", serviceNamed(t, res.Draft, "site").Migrate)
}

func TestFlaskMigration(t *testing.T) {
	files := map[string]string{
		"Dockerfile":             "FROM python\nCOPY . /app\nCMD [\"serve\"]\nEXPOSE 8080\n",
		"manage.py":              "manager()",
		"migrations/alembic.ini": "[alembic]",
		"migrations/env.py":      `target_metadata = current_app.extensions["migrate"].db.metadata`,
	}
	require.Equal(t, "python manage.py db upgrade", serviceNamed(t, run(t, "site", files).Draft, "site").Migrate)
	delete(files, "migrations/env.py")
	require.Equal(t, "alembic -c migrations/alembic.ini upgrade head", serviceNamed(t, run(t, "site", files).Draft, "site").Migrate)
}
func TestReliableComposeFile(t *testing.T) {
	res := run(t, "site", map[string]string{"dev/docker/Dockerfile": "FROM alpine\nENTRYPOINT [\"/server\"]\nEXPOSE 9090\n", "compose.yaml": "services:\n  app:\n    build:\n      context: .\n      dockerfile: dev/docker/Dockerfile\n"})
	s := serviceNamed(t, res.Draft, "app")
	require.NotNil(t, s.Build)
	require.Equal(t, "dev/docker/Dockerfile", s.Build.Dockerfile)
}

func TestReliableReleaseFirst(t *testing.T) {
	res := run(t, "site", map[string]string{"compose.yml": "services:\n  aaa-dev:\n    image: demo/dev\n    ports:\n      - '8081:8081'\n  web:\n    image: demo/web\n    ports:\n      - '8080:8080'\n"})
	require.Equal(t, "web", res.Draft.Services[0].Name)
	require.Len(t, res.Draft.Services, 2)
}
func TestReliableArgumentValue(t *testing.T) {
	for _, arg := range []string{"API_TOKEN=example", "--token=example", "--token example"} {
		res := run(t, "site", map[string]string{"compose.yml": "services:\n  api:\n    build: .\n    command: serve " + arg + " --verbose\n    ports: [8080]\n"})
		require.Empty(t, serviceNamed(t, res.Draft, "api").Command)
		require.Empty(t, serviceNamed(t, res.Draft, "api").Args)
	}
}

func TestReliablePublishedStage(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"Dockerfile":                 "FROM node AS web\nCMD [\"web\"]\nEXPOSE 8000\nFROM alpine AS tools\nCMD [\"tools\"]\n",
		"compose.yml":                "services:\n  shop:\n    image: org/shop:latest\n    ports:\n      - '8000:8000'\n",
		".github/workflows/push.yml": "jobs:\n  publish:\n    steps:\n      - uses: docker/build-push-action@v6\n        with:\n          context: .\n          file: Dockerfile\n          target: web\n          tags: org/shop:latest\n",
	})
	s := serviceNamed(t, res.Draft, "shop")
	require.Equal(t, "web", s.Build.Target)
	require.Empty(t, s.Command)
}
func TestReliableFinalStage(t *testing.T) {
	res := run(t, "shop", map[string]string{"Dockerfile": "FROM node AS compiler\nCMD [\"compile\"]\nFROM nginx\nEXPOSE 80\n"})
	require.Empty(t, serviceNamed(t, res.Draft, "shop").Command)
}

func TestReliableNestedSetup(t *testing.T) {
	res := run(t, "site", map[string]string{"package-lock.json": "{}", "package.json": `{"scripts":{"start":"node server.js","generate":"node gen.js","ci":"pnpm generate && pnpm test","test":"vitest"}}`, ".github/workflows/test.yml": "jobs:\n  tests:\n    steps:\n      - run: pnpm ci\n"})
	require.Contains(t, proposedNamed(t, res, "test").Note, "generate")
}

func TestReliableDevCommand(t *testing.T) {
	res := run(t, "site", map[string]string{
		"Dockerfile":     "FROM node\nCMD [\"node\",\"production.js\"]\nEXPOSE 3000\n",
		"Dockerfile.dev": "FROM node\nCMD [\"node\",\"dev.js\"]\n",
		"compose.yml":    "services:\n  site:\n    build: {context: ., dockerfile: Dockerfile.dev}\n    ports: [3000]\n",
	})
	require.Equal(t, "Dockerfile", serviceNamed(t, res.Draft, "site").Build.Dockerfile)
}

func TestLastCI(t *testing.T) {
	files := map[string]string{"package.json": `{"scripts":{"test":"vitest","generate":"node gen.js","start":"node server.js"}}`, "package-lock.json": "{}", ".gitlab-ci.yml": "test: {}"}
	require.True(t, proposedNamed(t, run(t, "site", files), "test").Drafted)
	files["package.json"] = `{"scripts":{"test":"vitest","generate":"node gen.js"}}`
	files[".github/workflows/test.yml"] = "jobs:\n  unit:\n    steps:\n      - run: pnpm generate\n      - run: pnpm test\n"
	require.True(t, proposedNamed(t, run(t, "site", files), "test").Drafted)
}
func TestLastScoped(t *testing.T) {
	res := run(t, "site", map[string]string{"compose.yaml": "services:\n  api:\n    build: .\n    command: npx @company/server\n    ports: [8080]\n"})
	require.Equal(t, []string{"npx", "@company/server"}, serviceNamed(t, res.Draft, "api").Args)
}
func TestLastHelper(t *testing.T) {
	files := map[string]string{"script/hassfest/docker/Dockerfile": "FROM alpine\nCMD [\"check\"]\n"}
	require.Empty(t, run(t, "site", files).Draft.Services)
	files["compose.yaml"] = "services:\n  api:\n    build: ./script/hassfest/docker\n    ports: [8080]\n"
	require.Equal(t, "script/hassfest/docker/Dockerfile", serviceNamed(t, run(t, "site", files).Draft, "api").Build.Dockerfile)
	delete(files, "compose.yaml")
	files["Dockerfile"] = "FROM alpine\nEXPOSE 8080\nCMD [\"serve\"]"
	require.Len(t, run(t, "site", files).Draft.Services, 1)
}
