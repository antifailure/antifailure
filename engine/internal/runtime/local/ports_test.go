package local_test

import (
	"strings"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestUpOtherPort(t *testing.T) {
	r := requireRuntime(t)
	img := scriptImage(t, `#!/bin/sh
body="$PORT $AF_PUBLIC_URL"
while true; do
  printf 'HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s' "${#body}" "$body" | nc -l -p 8080 -s 0.0.0.0
done
`)
	var lines []string
	spec := provider.EnvSpec{
		EnvID: envID(t, r, "otherport"), Branch: "test",
		Services: []provider.ServiceSpec{{
			Name: "web", Kind: "web", Image: img, Port: 3000, PortGuessed: true, HealthTimeout: 15 * time.Second,
		}},
		Progress: func(line string) { lines = append(lines, line) }}
	for range 2 {
		lines = nil
		env, err := r.Up(t.Context(), spec)
		require.NoError(t, err)
		require.Equal(t, "3000 "+env.URL(), get(t, env.URL()))
		require.Equal(t, 1, strings.Count(strings.Join(lines, "\n"), "web listens on 8080, not on 3000. Using 8080. Write port: 8080 in antifailure.yaml to skip this check."))
	}
	// A helper port can also serve a real page.
	spec.Services[0].Image = tinyWebImage(t, 9000, "web")
	env, err := r.Up(t.Context(), spec)
	require.NoError(t, err)
	require.Equal(t, "web", get(t, env.URL()))
}

func TestUpPortRefusal(t *testing.T) {
	r := requireRuntime(t)
	for _, tc := range []struct{ name, cmd, hint string }{
		{"written", "nc -l -p 8080 -s 0.0.0.0", "8080"},
		{"local", "nc -l -p 8080 -s 127.0.0.1", "0.0.0.0"},
		{"several", "nc -l -p 8080 & nc -l -p 8081", "8080, 8081"},
		// Stay bound between the HTTP request and the raw TCP check.
		{"helper", "exec nc -lk -p 9000 -e /bin/cat", "9000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			img := scriptImage(t, "#!/bin/sh\n"+tc.cmd+"\n")
			_, err := r.Up(t.Context(), provider.EnvSpec{
				EnvID: envID(t, r, "port"+tc.name), Branch: "test",
				Services: []provider.ServiceSpec{{
					Name: "web", Kind: "web", Image: img, Port: 3000, PortGuessed: tc.name != "written", HealthTimeout: 8 * time.Second,
				}},
			})
			require.ErrorContains(t, err, tc.hint)
			require.ErrorContains(t, err, "AF-RUN-004")
		})
	}
}
