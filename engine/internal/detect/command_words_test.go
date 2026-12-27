package detect

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The start command runs in a shell, so the shell has to give back the words.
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
		line := normalizeDockerArgs(tc.in)
		require.Equal(t, strings.Join(tc.want, "\n")+"\n", words(line), line)
	}
	require.Equal(t, "sh\n-c\necho 4 5 \"x\" `y` $Z\n", words(composeArgs(`["sh", "-c", "echo ${PORT} \"x\" `+"`y`"+` $$Z"]`)))
	require.Equal(t, "node server.js --port 3000", normalizeDockerArgs(`["node","server.js","--port","3000"]`))
	require.Equal(t, "npm start && x", normalizeDockerArgs(" npm start && x"))
	require.Equal(t, []string{"a b"}, copySourcesOf(`["a b", "/app"]`))
	require.Equal(t, []string{"a"}, copySourcesOf("--chown=x a /app"))
}

func TestALoginInAQuotedWordIsFound(t *testing.T) {
	for _, written := range []string{
		`["sh", "-c", "tool \"--password\" \"canary\""]`,
		`["sh", "-c", "tool --password=\"canary\""]`,
		`["sh", "-c", "tool \"--token\"=canary"]`,
		`["tool", "--password", "canary word"]`,
	} {
		cmd, left := safeCommand(composeArgs(written))
		require.Empty(t, cmd, written)
		require.NotEmpty(t, left)
	}
	cmd, _ := safeCommand(composeArgs(`["sh", "-c", "tool \"a b\""]`))
	require.NotEmpty(t, cmd)
}
