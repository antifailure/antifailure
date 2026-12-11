package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const cronBase = `
version: 1
name: crons
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
`

func TestParse_AcceptsAPlatformCronWithAMethod(t *testing.T) {
	t.Parallel()
	m := mustParse(t, cronBase+`  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /api/cron/tick
    method: POST
    depends_on: [web]
`)
	cron := m.Services[1]
	require.True(t, cron.IsHTTPCron())
	require.Equal(t, "POST", cron.CronMethod())
}

func TestParse_RefusesAMethodThatIsNotGETOrPOST(t *testing.T) {
	t.Parallel()
	err := mustFail(t, cronBase+`  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /api/cron/tick
    method: DELETE
`)
	require.Contains(t, err.Error(), "method")
}

func TestParse_RefusesAMethodOnAServiceThatIsNotACron(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"web", "worker"} {
		port := ""
		if kind == "web" {
			port = "    port: 3001\n"
		}
		err := mustFail(t, cronBase+`  - name: other
    kind: `+kind+`
    command: node x.js
`+port+`    method: GET
`)
		require.Contains(t, err.Error(), "method", kind)
	}
}

func TestParse_RefusesAPlatformCronPathWithoutALeadingSlash(t *testing.T) {
	t.Parallel()
	err := mustFail(t, cronBase+`  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: api/cron/tick
`)
	require.Contains(t, err.Error(), "slash")
}
