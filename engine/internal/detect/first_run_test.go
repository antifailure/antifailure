package detect_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestComposeHelper(t *testing.T) {
	for _, tc := range []struct {
		name, dependency, profile string
		absent, optional          bool
	}{
		{"profile only", "", "profiles: [debug]", true, false},
		{"inactive alternative", "depends_on: {sink: {required: false}}", "profiles: [debug]", true, false},
		{"optional", "depends_on: {sink: {required: false}}", "", false, true},
		{"required", "depends_on: {sink: {condition: service_started}}", "profiles: [debug]", false, false},
		{"explicit host", "environment: [BACKEND=http://sink:8000]", "profiles: [debug]", false, false},
		{"default", "depends_on: [sink]", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"Dockerfile":   "FROM alpine\nEXPOSE 8000\nCMD serve\n",
				"compose.yaml": "services:\n  sink:\n    image: tools/sink\n    " + tc.profile + "\n  api:\n    image: tools/api\n    " + tc.dependency + "\n  site:\n    build: .\n    depends_on: [api]\n",
			}
			res := run(t, "site", files)
			requireDraftValidates(t, res.Draft, files)
			if tc.absent {
				require.NotContains(t, names(res), "sink")
				require.Len(t, res.LeftOut, 1)
				require.Equal(t, "sink", res.LeftOut[0].Name)
				require.Contains(t, res.LeftOut[0].Why, "profile")
				return
			}
			require.Equal(t, tc.optional, serviceNamed(t, res.Draft, "sink").Optional)
		})
	}
}

func TestPortBelongsToBuild(t *testing.T) {
	for _, tc := range []struct {
		source string
		want   int
	}{
		{"image: node:22", 80},
		{"build: {context: ., dockerfile: Dockerfile.dev}", 80},
		{"build: .", 5173},
		{"image: org/site:1", 5173},
	} {
		t.Run(tc.source, func(t *testing.T) {
			files := map[string]string{
				"Dockerfile":     "FROM nginx\nEXPOSE 80\n",
				"Dockerfile.dev": "FROM node\nEXPOSE 5173\n",
				"compose.yml":    "services:\n  site:\n    " + tc.source + "\n    ports: ['9000:5173']\n",
			}
			res := run(t, "site", files)
			require.Equal(t, tc.want, serviceNamed(t, res.Draft, "site").Port)
		})
	}
}

func TestStandaloneImage(t *testing.T) {
	for _, tc := range []struct {
		name, image string
		web         bool
	}{
		{"browser tests", "FROM mcr.microsoft.com/playwright:v1\nENTRYPOINT [\"/test.sh\"]", false},
		{"browser service", "FROM mcr.microsoft.com/playwright:v1\nEXPOSE 8000\nENTRYPOINT [\"/test.sh\"]", true},
		{"browser server command", "FROM mcr.microsoft.com/playwright:v1\nCMD node server.js", true},
		{"declared build", "FROM node\nEXPOSE 8080\nCMD npm run build", false},
		{"build", "FROM node\nCMD [\"npm\", \"run\", \"build\"]", false},
		{"compile then serve", "FROM node\nCMD npm run build && node app.js", true},
		{"make", "FROM alpine\nCMD make build", false},
		{"server", "FROM alpine\nCMD make serve", true},
		{"inherited server", "FROM alpine AS base\nCMD serve\nFROM base AS release", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"pkg/Dockerfile": tc.image + "\n", "Dockerfile": "FROM nginx\nEXPOSE 80\n"}
			res := run(t, "site", files)
			if tc.web {
				require.Contains(t, names(res), "pkg")
			} else {
				require.Equal(t, []string{"site"}, names(res))
				require.Contains(t, res.UnassignedImages, "pkg/Dockerfile")
			}
		})
	}
}

func TestWebBeforeDesktop(t *testing.T) {
	for _, tc := range []struct {
		name, extra, want string
	}{
		{"desktop", "", "portal"},
		{"explicit web", "services:\n  client:\n    build: ./apps/client\n    ports: [8080]\n", "client"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"package.json":             `{"workspaces":["apps/*"]}`,
				"apps/client/package.json": `{"name":"client","devDependencies":{"electron":"30"},"scripts":{"start":"nx start"}}`,
				"apps/portal/Dockerfile":   "FROM nginx AS web\nENV HTTP_PORT=8080\nHEALTHCHECK CMD wget http://localhost:$HTTP_PORT/\nFROM web AS final\n",
				"compose.yml":              tc.extra,
			}
			res := run(t, "project", files)
			require.Equal(t, tc.want, res.Draft.Services[0].Name)
			s := serviceNamed(t, res.Draft, "portal")
			require.Equal(t, 8080, s.Port)
			require.Equal(t, tc.want != "portal", s.Optional)
		})
	}
}

func TestStartIsOnlyABuild(t *testing.T) {
	for _, tc := range []struct {
		script, more, want string
	}{
		{"npm run build", "", ""},
		{"make", "", ""},
		{"make build", `,"serve":"node server.js"`, "npm run serve"},
		{"make dev", "", "npm run start"},
		{"npm run build && node server.js", "", "npm run start"},
	} {
		t.Run(tc.script, func(t *testing.T) {
			files := map[string]string{"package.json": `{"name":"web","dependencies":{"express":"5"},"scripts":{"start":"` + tc.script + `"` + tc.more + `}}`}
			res := run(t, "web", files)
			require.Equal(t, tc.want, serviceNamed(t, res.Draft, "web").Command)
			for _, q := range res.Questions {
				if q.ID == "service.web.command" {
					require.Empty(t, q.Default)
					require.Contains(t, q.Prompt, "server")
					return
				}
			}
			require.NotEmpty(t, tc.want)
		})
	}
}

func TestSourceInsteadOfUpload(t *testing.T) {
	for _, tc := range []struct {
		name, start, final, extra, want string
	}{
		{"build and start", "node app.js", "RUN tar -czf bundle.tgz dist", "", "npm run start"},
		{"no start", "", "RUN tar -czf bundle.tgz dist", "", ""},
		{"build only", "npm run build", "RUN tar -czf bundle.tgz dist", "", ""},
		{"server", "node app.js", "EXPOSE 8000\nCMD serve", "", ""},
		{"output present", "node app.js", "RUN tar -czf bundle.tgz dist", "dist/index.html", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"package.json":       `{"name":"shop","dependencies":{"express":"5"},"scripts":{"build":"vite build","start":"` + tc.start + `"}}`,
				"package-lock.json":  "{}",
				"app.js":             "require('http').createServer().listen(8000)",
				"docker/compose.yml": "services:\n  shop:\n    image: org/shop:1\n    ports: ['8000:8000']\n",
				"docker/dockerfile":  "FROM node AS app\nCOPY package.json .\nCOPY . .\nEXPOSE 8000\nCMD node app.js\nFROM alpine AS upload\nCOPY --from=app /app /app\n" + tc.final + "\n",
			}
			if tc.extra != "" {
				files[tc.extra] = "ok"
			}
			res := run(t, "shop", files)
			s := serviceNamed(t, res.Draft, "shop")
			require.Equal(t, tc.want, s.Command)
			if tc.want == "" {
				require.NotNil(t, s.Build)
				return
			}
			require.Nil(t, s.Build)
			require.Empty(t, s.Path)
			require.Equal(t, 8000, s.Port)
			requireDraftValidates(t, res.Draft, files)
		})
	}
}

func TestMissingBuildInput(t *testing.T) {
	const source = "FROM golang AS build\nCOPY . .\nRUN go build -o /srv .\nFROM alpine\nCOPY --from=build /srv /srv\nEXPOSE 8080\nENTRYPOINT [\"/srv\"]\n"
	for _, tc := range []struct {
		name, other, extra, want string
		note                     bool
	}{
		{"source", source, "", "Dockerfile.source", false},
		{"binary present", source, "srv", "Dockerfile", false},
		{"two candidates", source, "Dockerfile.build", "Dockerfile", true},
		{"no alternative", "", "", "Dockerfile", true},
		{"different server", "FROM nginx\nEXPOSE 8080\n", "", "Dockerfile", true},
		{"unrelated compiler", strings.Replace(source, "from=build", "from=registry.invalid/tools", 1), "", "Dockerfile", true},
		{"wrong binary", strings.Replace(source, "/srv /srv", "/other /other", 1), "", "Dockerfile", true},
		{"another missing input", "FROM alpine\nCOPY srv /srv\nEXPOSE 8080\nENTRYPOINT [\"/srv\"]\n", "", "Dockerfile", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"Dockerfile": "FROM alpine\nCOPY srv /srv\nEXPOSE 8080\nENTRYPOINT [\"/srv\"]\n",
				"go.mod":     "module example.org/site\ngo 1.24\n",
				"main.go":    "package main\nfunc main(){}\n",
			}
			if tc.other != "" {
				files["Dockerfile.source"] = tc.other
			}
			if tc.extra != "" {
				files[tc.extra] = source
			}
			res := run(t, "site", files)
			s := serviceNamed(t, res.Draft, "site")
			require.Equal(t, tc.want, s.Build.Dockerfile)
			if tc.note {
				require.Len(t, res.Unapplied, 1)
				require.Contains(t, res.Unapplied[0], "srv")
			} else {
				require.Empty(t, res.Unapplied)
			}
			requireDraftValidates(t, res.Draft, files)
		})
	}
}

func TestComposeRedis(t *testing.T) {
	for _, tc := range []struct {
		name, address, image, config string
		wire                         bool
	}{
		{"local", "redis://cache:6379/0", "redis:7-alpine", "", true},
		{"default port", "redis://cache", "redis:7", "", true},
		{"login", "redis://user:private-canary@cache:6379/0", "redis:7", "", false},
		{"external", "redis://cache.invalid:6379/0", "redis:7", "", false},
		{"custom port", "redis://cache:6380", "redis:7", "", false},
		{"custom server", "redis://cache:6379", "other/redis:7", "", false},
		{"custom command", "redis://cache:6379", "redis:7", "command: redis-server /app/config", false},
		{"other settings", "redis://cache:6379", "redis:7", "volumes: [./data:/data]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"Dockerfile":   "FROM python\nEXPOSE 8000\nCMD serve\n",
				"compose.yaml": "x-env: &defaults\n  APP_REDIS_URL: " + tc.address + "\nservices:\n  web:\n    build: .\n    depends_on: [cache]\n    environment:\n      <<: *defaults\n  cache:\n    image: " + tc.image + "\n    " + tc.config + "\n",
			}
			res := run(t, "demo", files)
			requireDraftValidates(t, res.Draft, files)
			require.NotContains(t, fmt.Sprint(res.Findings, res.Draft), "private-canary")
			app := res.Draft.Services[0]
			if !tc.wire {
				require.NotContains(t, names(res), "cache")
				require.Empty(t, app.Env)
				return
			}
			cache := serviceNamed(t, res.Draft, "cache")
			require.Equal(t, schema.ServiceWorker, cache.Kind)
			require.False(t, cache.Optional)
			require.Equal(t, tc.image, cache.Build.Image)
			require.Equal(t, []string{"cache"}, app.DependsOn)
			require.Equal(t, []schema.EnvVar{{Name: "APP_REDIS_URL", Value: "redis://cache:6379/0"}}, app.Env)
			require.Empty(t, res.Datastores)
			require.Equal(t, "value", res.Env[0].Class)
		})
	}
}

func TestSecondProcess(t *testing.T) {
	for _, tc := range []struct {
		dependency string
		optional   bool
	}{
		{"", true},
		{"depends_on: [tasks]", false},
		{"environment: [BACKEND=tasks:9000]", false},
	} {
		files := map[string]string{"compose.yaml": "services:\n  web:\n    image: org/service:2\n    ports: [8080]\n    " + tc.dependency + "\n  tasks:\n    image: org/service:2\n    command: run-queue\n"}
		res := run(t, "project", files)
		require.Equal(t, tc.optional, serviceNamed(t, res.Draft, "tasks").Optional)
		requireDraftValidates(t, res.Draft, files)
	}
}

func TestHealthPortNeedsLocalEvidence(t *testing.T) {
	for _, tc := range []struct {
		instructions string
		port         int
	}{
		{"HEALTHCHECK CMD curl http://elsewhere:5000/", 0},
		{"HEALTHCHECK CMD curl http://localhost:5000/\nHEALTHCHECK NONE", 0},
		{"HEALTHCHECK CMD curl http://localhost:5000/\nEXPOSE 80", 80},
		{"HEALTHCHECK CMD curl http://localhost:5000/\nFROM alpine\nCMD serve", 0},
		{"HEALTHCHECK CMD curl http://localhost:$WEB_PORT/\nFROM base\nENV WEB_PORT=9090", 9090},
	} {
		files := map[string]string{"Dockerfile": "FROM alpine AS base\nCMD serve\nENV WEB_PORT=8000\n" + tc.instructions + "\n"}
		require.Equal(t, tc.port, run(t, "site", files).Draft.Services[0].Port)
	}
}

func TestRedisSettingsAgree(t *testing.T) {
	for _, tc := range []struct {
		second string
		wire   bool
	}{
		{"redis://cache:6379/1", true},
		{"redis://cache:6379/2", false},
		{"redis://other:6379/1", false},
	} {
		files := map[string]string{
			"Dockerfile":   "FROM python\nEXPOSE 8000\nCMD serve\n",
			"compose.yaml": "services:\n  cache:\n    image: redis:7\n  api:\n    build: .\n    command: run-api\n    environment: [REDIS_URL=redis://cache:6379/1]\n  tasks:\n    build: .\n    command: run-tasks\n    environment: [REDIS_URL=" + tc.second + "]\n",
		}
		res := run(t, "site", files)
		if tc.wire {
			for _, name := range []string{"site", "api", "tasks"} {
				s := serviceNamed(t, res.Draft, name)
				require.Equal(t, []string{"cache"}, s.DependsOn)
				require.Equal(t, []schema.EnvVar{{Name: "REDIS_URL", Value: "redis://cache:6379/1"}}, s.Env)
			}
		} else {
			require.NotContains(t, names(res), "cache")
		}
	}
}

func TestRedisOnlyForConsumers(t *testing.T) {
	files := map[string]string{
		"Dockerfile": "FROM python\nEXPOSE 8000\nCMD serve\n",
		"compose.yml": `services:
  cache:
    image: redis:7
  api:
    build: .
    environment: [REDIS_URL=redis://cache]
    ports: [8000]
  docs:
    build: .
    command: preview
    ports: [9000]
`,
	}
	res := run(t, "site", files)
	require.NotEmpty(t, serviceNamed(t, res.Draft, "api").Env)
	side := serviceNamed(t, res.Draft, "docs")
	require.Empty(t, side.Env)
	require.Empty(t, side.DependsOn)
}
