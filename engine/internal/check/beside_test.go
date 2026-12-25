//go:build !windows

package check

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// besideRunner runs up to six checks at once.
func besideRunner(t *testing.T) *Runner {
	t.Helper()
	r := runner(t)
	r.AtOnce = 6
	return r
}

func besideSpec(name, script string) Spec {
	s := orderedSpec(name, script)
	s.Beside = true
	return s
}

func orderedSpec(name, script string) Spec { return shellSpec(name, script, 0, 30*time.Second) }

// meets is a script that passes only when all of n checks are running at once.
func meets(dir, name string, n int) string {
	return fmt.Sprintf(`touch %s/%s; i=0; while [ $(ls %s | wc -l) -lt %d ]; do i=$((i+1)); [ $i -gt 200 ] && exit 1; sleep 0.05; done`, dir, name, dir, n)
}

func verdicts(results []Result) (out []string) {
	for _, r := range results {
		out = append(out, r.Name+" "+r.Verdict)
	}
	return out
}

func TestBeside_ChecksAreRunningAtTheSameTimeAndListedInOrder(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	got := r.Run(context.Background(), []Spec{
		besideSpec("slow", meets(dir, "a", 3)+"; sleep 0.5; echo from-slow"),
		besideSpec("middle", meets(dir, "b", 3)+"; echo from-middle"),
		besideSpec("quick", meets(dir, "c", 3)+"; echo from-quick"),
	})
	require.Equal(t, []string{"slow pass", "middle pass", "quick pass"}, verdicts(got))
	for _, res := range got {
		require.Equal(t, "from-"+res.Name+"\n", res.Output, "each check has its own output")
		require.Empty(t, res.Note, "a pass beside the others is not asked for again")
	}
}

func TestBeside_NoMoreThanAllowedRunAtOnce(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	r.AtOnce = 2
	script := func(n string) string {
		return fmt.Sprintf(`touch %s/run-%s; sleep 0.3; ls %s | grep -c run- >> %s/seen; rm %s/run-%s`, dir, n, dir, dir, dir, n)
	}
	got := r.Run(context.Background(), []Spec{besideSpec("a", script("a")), besideSpec("b", script("b")), besideSpec("c", script("c")), besideSpec("d", script("d"))})
	require.Len(t, got, 4)
	seen, err := os.ReadFile(filepath.Join(dir, "seen"))
	require.NoError(t, err)
	require.NotContains(t, string(seen), "3")
	require.NotContains(t, string(seen), "4")
}

// Three checks want one port, three empty and fill one folder, and three keep one
// cache that is broken while it is written. In turn all of them pass.
func TestBeside_ChecksThatGetInEachOthersWayStillPass(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	python, err := exec.LookPath("python3")
	require.NoError(t, err, "this test binds a real port with python3")

	for name, script := range map[string]func(dir string) string{
		"port": func(string) string {
			return fmt.Sprintf(`%s -c "import socket,time; s=socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(('127.0.0.1',%d)); s.listen(); time.sleep(0.6)"`, python, port)
		},
		"folder": func(dir string) string {
			return fmt.Sprintf(`rm -rf %s/out; mkdir %s/out && echo $$ > %s/out/who && sleep 0.4 && [ "$(cat %s/out/who)" = $$ ]`, dir, dir, dir, dir)
		},
		"cache": func(dir string) string {
			return fmt.Sprintf(`[ ! -e %s/cache ] || grep -q whole %s/cache || exit 1; echo half > %s/cache; sleep 0.4; echo whole > %s/cache`, dir, dir, dir, dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			got := besideRunner(t).Run(context.Background(), []Spec{
				besideSpec("one", script(dir)), besideSpec("two", "sleep 0.1; "+script(dir)), besideSpec("three", "sleep 0.2; "+script(dir)),
			})
			require.Equal(t, []string{"one pass", "two pass", "three pass"}, verdicts(got))
			notes := 0
			for _, res := range got {
				if res.Note != "" {
					require.Equal(t, notePassedAlone, res.Note)
					notes++
				}
			}
			require.Positive(t, notes, "nothing got in anything's way, so this proves nothing")
		})
	}
}

// A check that is really broken fails both times, and the others are not touched.
func TestBeside_ARealFailureStaysOne(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	got := r.Run(context.Background(), []Spec{
		besideSpec("fine", "sleep 0.3; echo x >> "+dir+"/fine"),
		besideSpec("broken", "echo x >> "+dir+"/broken; echo '✖ adds (1ms)'; exit 1"),
		besideSpec("also-fine", "sleep 0.3"),
	})
	require.Equal(t, []string{"fine pass", "broken fail", "also-fine pass"}, verdicts(got))
	require.Equal(t, "FAILED adds", got[1].Failures)
	require.Equal(t, noteFailedAlone, got[1].Note)
	for name, times := range map[string]string{"fine": "x\n", "broken": "x\nx\n"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		require.Equal(t, times, string(b), name)
	}
}

// Without the key nothing changes: in order, one at a time, and a failure is not
// asked for again.
func TestBeside_ChecksWithoutTheKeyRunInOrder(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	got := r.Run(context.Background(), []Spec{
		orderedSpec("build", "sleep 0.3; echo built > "+dir+"/app"),
		orderedSpec("size", "test -s "+dir+"/app"),
		orderedSpec("broken", "echo x >> "+dir+"/broken; exit 1"),
	})
	require.Equal(t, []string{"build pass", "size pass", "broken fail"}, verdicts(got))
	b, err := os.ReadFile(filepath.Join(dir, "broken"))
	require.NoError(t, err)
	require.Equal(t, "x\n", string(b))
}

// The others keep their order while a beside check runs, do not wait for it, and
// are not run again when they fail.
func TestBeside_TheOthersKeepTheirOrderAndDoNotWait(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	got := r.Run(context.Background(), []Spec{
		besideSpec("suite", `i=0; while [ ! -e `+dir+`/last ]; do i=$((i+1)); [ $i -gt 200 ] && exit 1; sleep 0.05; done`),
		orderedSpec("build", "sleep 0.3; echo built > "+dir+"/app"),
		orderedSpec("size", "test -s "+dir+"/app"),
		orderedSpec("broken", "echo x >> "+dir+"/broken; exit 1"),
		orderedSpec("last", "touch "+dir+"/last"),
	})
	require.Equal(t, []string{"suite pass", "build pass", "size pass", "broken fail", "last pass"}, verdicts(got))
	require.Empty(t, got[0].Note, "it passed only because the others did not wait for it")
	b, err := os.ReadFile(filepath.Join(dir, "broken"))
	require.NoError(t, err)
	require.Equal(t, "x\n", string(b), "a check without the key is run once")
}

// The second run is alone: nothing else is still going when it starts.
func TestBeside_TheSecondRunIsAlone(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	got := r.Run(context.Background(), []Spec{
		besideSpec("needs-quiet", "test ! -e "+dir+"/busy || exit 1; sleep 0.2; test ! -e "+dir+"/busy"),
		besideSpec("noisy", "touch "+dir+"/busy; sleep 0.8; rm "+dir+"/busy"),
	})
	require.Equal(t, []string{"needs-quiet pass", "noisy pass"}, verdicts(got))
	require.Equal(t, notePassedAlone, got[0].Note)
}

// One check has nothing to get in its way, so its failure is not doubtful.
func TestBeside_OneCheckAloneIsRunOnce(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	got := r.Run(context.Background(), []Spec{besideSpec("only", "echo x >> "+dir+"/only; exit 1")})
	require.Empty(t, got[0].Note)
	b, err := os.ReadFile(filepath.Join(dir, "only"))
	require.NoError(t, err)
	require.Equal(t, "x\n", string(b))
}

func TestBeside_ACancelledRunLeavesNothingRunning(t *testing.T) {
	r, dir := besideRunner(t), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	alive := func(n string) string {
		return fmt.Sprintf("(while :; do date +%%s%%N > %s/%s; sleep 0.05; done) & wait", dir, n)
	}
	go func() {
		for {
			_, a := os.Stat(filepath.Join(dir, "a"))
			_, b := os.Stat(filepath.Join(dir, "b"))
			if a == nil && b == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	got := r.Run(ctx, []Spec{besideSpec("a", alive("a")), besideSpec("b", alive("b"))})
	require.Equal(t, []string{"a blocked", "b blocked"}, verdicts(got))
	last, err := os.ReadFile(filepath.Join(dir, "a"))
	require.NoError(t, err)
	time.Sleep(300 * time.Millisecond)
	now, err := os.ReadFile(filepath.Join(dir, "a"))
	require.NoError(t, err)
	require.Equal(t, string(last), string(now), "a check was still writing after the run had returned")
}
