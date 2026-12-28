package detect

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// When Compose sets both fields, the shell must give back the same words.
func TestAStartCommandKeepsItsWords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipped: the command runs in a Linux container, and this machine has no sh")
	}
	words := func(line string) string {
		out, err := exec.Command("sh", "-c", "PORT='4 5'; set -- "+line+`; for w in "$@"; do printf '%s\n' "$w"; done`).Output()
		require.NoError(t, err)
		return string(out)
	}
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{`["nginx", "-g", "daemon off;"]`, []string{"nginx", "-g", "daemon off;"}},
		{`["sh", "-c", "node a.js && node b.js $PORT"]`, []string{"sh", "-c", "node a.js && node b.js $PORT"}},
		{`["echo", "it's, here", ""]`, []string{"echo", "it's, here", ""}},
		{`['a', 'b c']`, []string{"a", "b c"}},
	} {
		args, ok := dockerArray(tc.in)
		require.True(t, ok)
		line := displayArgv(args[0], args[1:])
		require.Equal(t, strings.Join(tc.want, "\n")+"\n", words(line), line)
	}
	svc := parseCompose(`services:
  web:
    command: ["sh", "-c", "echo $${PORT} \"x\" ` + "`y`" + ` $$Z"]`)
	require.Len(t, svc, 1)
	require.Empty(t, svc[0].omitted)
	require.Equal(t, []string{"sh", "-c", "echo ${PORT} \"x\" `y` $Z"}, svc[0].command)
	require.Equal(t, "node server.js --port 3000", displayArgv("node", []string{"server.js", "--port", "3000"}))
	require.True(t, parseDockerfile("FROM node\nCMD npm start && x").hasStart)
	require.Equal(t, []string{"a b"}, copySourcesOf(`["a b", "/app"]`))
	require.Equal(t, []string{"a"}, copySourcesOf("--chown=x a /app"))
}

func TestALoginInAQuotedWordIsFound(t *testing.T) {
	login := func(start string) string {
		services := parseCompose("services:\n  web:\n    command: " + start + "\n")
		require.Len(t, services, 1)
		require.NotEmpty(t, services[0].command)
		return commandLogin(strings.Join(services[0].command, " "))
	}
	for _, written := range []string{
		`["sh", "-c", "tool \"--password\" \"canary\""]`,
		`["sh", "-c", "tool --password=\"canary\""]`,
		`["sh", "-c", "tool \"--token\"=canary"]`,
		`["tool", "--password", "canary word"]`,
	} {
		require.NotEmpty(t, login(written), written)
	}
	require.Empty(t, login(`["sh", "-c", "tool \"a b\""]`))
}

func TestComposeAirflowAliases(t *testing.T) {
	services := parseCompose(`
x-env: &env {MODE: shared, FIRST: one}
x-extra: &extra {SECOND: two, FIRST: other}
x-start: &start [celery, worker]
x-build: &build {context: ./airflow, dockerfile: Airfile}
x-ports: &ports ["8080:8080"]
x-deps: &deps [scheduler]
x-common: &common
  build: *build
  environment: *env
services:
  scheduler:
    <<: *common
    command: scheduler
  web:
    <<: *common
    ports: *ports
    command: [api-server]
    environment:
      <<: *env
      MODE: web
  worker:
    <<: *common
    command: *start
    depends_on: *deps
    environment:
      <<: [*env, *extra]
      MODE: worker
`)
	require.Len(t, services, 3)
	for _, s := range services {
		require.Equal(t, "airflow", s.buildContext)
		require.Equal(t, "Airfile", s.dockerfile)
		require.NotContains(t, s.envNames, "<<")
	}
	require.Equal(t, []string{"scheduler"}, services[0].command)
	require.Equal(t, "shared", services[0].envValues["MODE"])
	require.Equal(t, 8080, services[1].port)
	require.Equal(t, []string{"api-server"}, services[1].command)
	require.Equal(t, map[string]string{"MODE": "web", "FIRST": "one"}, services[1].envValues)
	require.Equal(t, []string{"celery", "worker"}, services[2].command)
	require.Equal(t, []string{"scheduler"}, services[2].dependsOn)
	require.Equal(t, map[string]string{"MODE": "worker", "FIRST": "one", "SECOND": "two"}, services[2].envValues)
}
