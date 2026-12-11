package schema_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestService_IsHTTPCron(t *testing.T) {
	t.Parallel()
	require.True(t, schema.Service{Kind: schema.ServiceCron, HealthPath: "/x"}.IsHTTPCron())
	require.False(t, schema.Service{Kind: schema.ServiceCron, HealthPath: "/x", Command: "node job.js"}.IsHTTPCron(),
		"a cron with a command runs it, whatever path it also names")
	require.False(t, schema.Service{Kind: schema.ServiceCron}.IsHTTPCron())
	require.False(t, schema.Service{Kind: schema.ServiceWeb, HealthPath: "/x"}.IsHTTPCron())
}

func TestService_CronMethod(t *testing.T) {
	t.Parallel()
	require.Equal(t, "GET", schema.Service{}.CronMethod())
	require.Equal(t, "POST", schema.Service{Method: "post"}.CronMethod())
	require.Equal(t, "POST", schema.Service{Method: " POST "}.CronMethod())
}

func TestManifest_CronTarget(t *testing.T) {
	t.Parallel()
	web := func(n string) schema.Service { return schema.Service{Name: n, Kind: schema.ServiceWeb} }
	worker := schema.Service{Name: "w", Kind: schema.ServiceWorker}
	cron := func(deps ...string) schema.Service {
		return schema.Service{Name: "c", Kind: schema.ServiceCron, HealthPath: "/c", DependsOn: deps}
	}
	cases := []struct {
		name string
		m    schema.Manifest
		c    schema.Service
		want string
	}{
		{"the only web service", schema.Manifest{Services: []schema.Service{web("a"), worker}}, cron(), "a"},
		{"named in depends_on among several", schema.Manifest{Services: []schema.Service{web("a"), web("b")}}, cron("b"), "b"},
		{"several and no name", schema.Manifest{Services: []schema.Service{web("a"), web("b")}}, cron(), ""},
		{"a worker is not a target", schema.Manifest{Services: []schema.Service{worker}}, cron("w"), ""},
		{"a worker named while one web exists falls back to it", schema.Manifest{Services: []schema.Service{web("a"), worker}}, cron("w"), "a"},
		{"no web service", schema.Manifest{Services: []schema.Service{worker}}, cron(), ""},
		{"two named", schema.Manifest{Services: []schema.Service{web("a"), web("b")}}, cron("a", "b"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, ok := c.m.CronTarget(c.c)
			require.Equal(t, c.want != "", ok)
			require.Equal(t, c.want, got.Name)
		})
	}
}

// A fire of a scheduled route gave up after a fixed 60 seconds while the route
// it calls may run 300 (fourth Posthouse proof, P4-10).
func TestService_CronTimeout(t *testing.T) {
	t.Parallel()
	require.Equal(t, schema.DefaultCronTimeout, schema.Service{Kind: schema.ServiceCron}.CronTimeout())
	require.Equal(t, 5*time.Minute, schema.DefaultCronTimeout)
	require.Equal(t, 90*time.Second, schema.Service{HealthTimeout: "90s"}.CronTimeout())
	require.Equal(t, schema.DefaultCronTimeout, schema.Service{HealthTimeout: "soon"}.CronTimeout(),
		"a value that is not a duration falls back rather than failing a fire")
	require.Equal(t, schema.DefaultCronTimeout, schema.Service{HealthTimeout: "0s"}.CronTimeout())
}
