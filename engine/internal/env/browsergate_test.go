package env

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const password = "Proxy-Authorization: Basic dXNlcjpwYXNz\r\n"

func gateFor(t *testing.T, own []string, open func(context.Context) (io.ReadWriteCloser, error), complain func(error)) *browserGate {
	t.Helper()
	return &browserGate{own: own, username: "user", password: "pass", open: open, complain: complain, stranger: func(error) {}}
}

func askGate(t *testing.T, address, says string) string {
	t.Helper()
	c := dialGate(t, address)
	_, err := io.WriteString(c, says)
	require.NoError(t, err)
	all, _ := io.ReadAll(c)
	return string(all)
}

func dialGate(t *testing.T, address string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", address)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
	return c
}

func TestTheGateJoinsEachConnectionToItsOwnTunnel(t *testing.T) {
	far := make(chan net.Conn, 2)
	address, stop, err := gateFor(t, nil, func(context.Context) (io.ReadWriteCloser, error) {
		near, other := net.Pipe()
		far <- other
		return near, nil
	}, func(err error) { t.Errorf("nothing went wrong, and it said %v", err) }).serve(context.Background())
	require.NoError(t, err)

	saysA, saysB := "GET http://a.example.test/ HTTP/1.1\r\n"+password+"\r\n", "GET http://b.example.test/ HTTP/1.1\r\n"+password+"\r\nand a body"
	first, second := dialGate(t, address), dialGate(t, address)
	speak := func(c net.Conn, what string) net.Conn {
		t.Helper()
		_, err := io.WriteString(c, what)
		require.NoError(t, err)
		return <-far
	}
	// Neither has said anything, and the browser keeps spare connections.
	time.Sleep(100 * time.Millisecond)
	require.Empty(t, far, "a connection that says nothing costs no exec")
	a := speak(first, saysA)
	b := speak(second, saysB)
	for _, pair := range []struct {
		browser, sidecar net.Conn
		says             string
	}{{first, a, saysA}, {second, b, saysB}} {
		got := make([]byte, len(pair.says))
		_, err := io.ReadFull(pair.sidecar, got)
		require.NoError(t, err)
		require.Equal(t, pair.says, string(got), "every word arrives, and nothing is added")
		_, err = io.WriteString(pair.sidecar, "back\n")
		require.NoError(t, err)
		line, err := bufio.NewReader(pair.browser).ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, "back\n", line)
	}

	// The browser hangs up, and its tunnel ends with it.
	_ = first.Close()
	_ = a.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = a.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)

	// Stopping ends the one that is still open, and nobody is let in after it.
	stop()
	_, err = second.Read(make([]byte, 1))
	require.Error(t, err)
	_, err = net.Dial("tcp", address)
	require.Error(t, err)
}

func TestAGateThatCannotReachTheSidecarClosesAndSaysWhyOnce(t *testing.T) {
	complaints := make(chan error, 4)
	address, stop, err := gateFor(t, nil, func(context.Context) (io.ReadWriteCloser, error) {
		return nil, errors.New("no sidecar")
	}, once(func(err error) { complaints <- err })).serve(context.Background())
	require.NoError(t, err)
	defer stop()
	ask := func() string {
		return askGate(t, address, "GET http://fonts.example.test/ HTTP/1.1\r\n"+password+"\r\n")
	}
	require.Contains(t, ask(), "502 Bad Gateway", "a connection nothing can carry is answered, never sent on")
	select {
	case err := <-complaints:
		require.EqualError(t, err, "no sidecar")
	case <-time.After(10 * time.Second):
		t.Fatal("nobody was told that the browser reaches nothing outside")
	}
	_ = ask()
	stop()
	require.Empty(t, complaints, "a page asks many times, and one line is enough")
}

// Every job that drives a page reaches the runner through invokeRunner, so the
// document it writes is where a forgotten gate would show.
func TestEveryJobWithAPageCarriesAGate(t *testing.T) {
	dir := t.TempDir()
	runner := filepath.Join(dir, "runner.mjs")
	require.NoError(t, os.WriteFile(runner, []byte("process.stdin.pipe(process.stdout)\n"), 0o600))
	o := orchestratorFor(t, dir, steeringManifest())
	sent := func(job jobDocument) *gateDoc {
		t.Helper()
		job.Artifacts = filepath.Join(dir, "artifacts")
		out, err := o.invokeRunner(context.Background(), runner, job)
		require.NoError(t, err)
		var doc struct {
			Gate *gateDoc `json:"gate"`
		}
		require.NoError(t, json.Unmarshal(out, &doc), "%s", out)
		return doc.Gate
	}
	gate := sent(jobDocument{BaseURL: "http://127.0.0.1:4000"})
	require.NotNil(t, gate)
	require.Contains(t, gate.Proxy, "http://127.0.0.1:")
	require.Equal(t, []string{"127.0.0.1:4000", "localhost:4000", "[::1]:4000"}, gate.Own, "names of one place")
	require.Len(t, gate.Password, 64)
	require.NotEqual(t, gate.Password, sent(jobDocument{BaseURL: "http://127.0.0.1:4000"}).Password, "new for each run")
	require.Nil(t, sent(jobDocument{}), "a run with no page has no browser")
	require.Nil(t, sent(jobDocument{BaseURL: "http://127.0.0.1:4000", Surface: "terminal"}))

	// The gate goes when the runner does.
	_, err := net.Dial("tcp", gate.Proxy[len("http://"):])
	require.Error(t, err)
}

func TestTheRollingCheckNamesTheEnvironmentItDrives(t *testing.T) {
	require.Equal(t, "env-previous", documentFor(runnerJob{EnvID: "env-previous"}, "").envID)
}

func TestAServersFailureIsNotExcusedByWhatThePageWasRefused(t *testing.T) {
	now := time.Now()
	got := refusals([]local.Decision{
		{Host: "fonts.example.test", Mode: "block", At: now, Browser: true},
		{Host: "api.example.test", Mode: "block", At: now},
	}, now)
	require.Len(t, got, 1)
	require.Equal(t, "api.example.test", got[0].Host)
}

type publishing struct {
	provider.Runtime
	urls []string
}

func (p publishing) Status(context.Context, string) (provider.Env, error) {
	var e provider.Env
	for _, u := range p.urls {
		e.Services = append(e.Services, provider.RunningService{URL: u})
	}
	return e, nil
}

func TestTheApplicationsOtherAddressesAreNotOutside(t *testing.T) {
	rt := publishing{urls: []string{"https://Web.preview.example", "https://api.preview.example:8443", "", "https://web.preview.example"}}
	require.Equal(t, []string{"web.preview.example:443", "api.preview.example:8443"},
		ownOrigins(context.Background(), rt, "env", "https://web.preview.example/start"))
}

// Playwright's own requests ask the proxy for the application too. The gate lets
// those through itself, and another port of the same machine goes to the sidecar.
func TestTheGateOpensTheApplicationAndNothingBesideIt(t *testing.T) {
	serve := func(says string) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = io.WriteString(c, says)
				_ = c.Close()
			}
		}()
		return ln.Addr().String()
	}
	app, beside := serve("the application"), serve("a database console")
	asked := make(chan string, 1)
	address, stop, err := gateFor(t, []string{app}, func(context.Context) (io.ReadWriteCloser, error) {
		near, far := net.Pipe()
		go func() {
			defer func() { _ = far.Close() }()
			_ = far.SetDeadline(time.Now().Add(5 * time.Second))
			r := bufio.NewReader(far)
			first, _ := r.ReadString('\n')
			second, _ := r.ReadString('\n')
			asked <- first + second
		}()
		return near, nil
	}, func(error) {}).serve(context.Background())
	require.NoError(t, err)
	defer stop()
	tunnel := func(to string) string {
		return askGate(t, address, "CONNECT "+to+" HTTP/1.1\r\n"+password+"Host: "+to+"\r\n\r\n")
	}
	require.Equal(t, "HTTP/1.1 200 Connection Established\r\n\r\nthe application", tunnel(app))
	require.Empty(t, tunnel(beside))
	require.Equal(t, "CONNECT "+beside+" HTTP/1.1\r\n"+password, <-asked, "the sidecar is asked, with every word the browser said")
}

func TestAPageKeptFromAHostNobodyNamedIsKnown(t *testing.T) {
	now := time.Now()
	require.Equal(t, []string{"js.example.test"}, unruled([]local.Decision{
		{Host: "js.example.test", Mode: "block", At: now, Browser: true},
		{Host: "js.example.test", Mode: "block", At: now, Browser: true},
		{Host: "ads.example.test", Mode: "block", Rule: "ads.example.test", At: now, Browser: true},
		{Host: "api", Mode: "block", Via: "internal", At: now, Browser: true},
		{Host: "127.0.0.1:9000", Mode: "block", At: now, Browser: true},
		{Host: "api.example.test", Mode: "block", At: now},
		{Host: "earlier.example.test", Mode: "block", At: now.Add(-time.Hour), Browser: true},
	}, now))
}

// Every program on the machine can open the port.
func TestNobodyWithoutThePasswordUsesTheGate(t *testing.T) {
	opened, strangers := make(chan struct{}, 64), make(chan struct{}, 64)
	g := gateFor(t, []string{"127.0.0.1:4000"}, func(context.Context) (io.ReadWriteCloser, error) {
		opened <- struct{}{}
		return nil, errors.New("opened")
	}, func(error) {})
	g.stranger = func(error) { strangers <- struct{}{} }
	address, stop, err := g.serve(context.Background())
	require.NoError(t, err)
	defer stop()
	for _, said := range []string{"", "Proxy-Authorization: Basic YTpi\r\n", "Proxy-Authorization: Basic Og==\r\n", "Proxy-Authorization: Bearer pass\r\n", "Authorization: Basic dXNlcjpwYXNz\r\n"} {
		for _, first := range []string{"POST http://api.stripe.com/v1/customers", "CONNECT api.stripe.com:443", "CONNECT 127.0.0.1:4000", "GET http://" + gateItself + "/"} {
			got := askGate(t, address, first+" HTTP/1.1\r\n"+said+"Content-Length: 5\r\n\r\nhello")
			require.True(t, strings.HasPrefix(got, "HTTP/1.1 407 "), "%s with %q got %q", first, said, got)
			require.Contains(t, got, "Proxy-Authenticate: Basic")
		}
	}
	require.Empty(t, opened, "the sidecar was never asked, so its log says nothing")
	require.Len(t, strangers, 12, "a wrong password is told, and none is how every browser begins")
	require.Contains(t, askGate(t, address, "GET http://"+gateItself+"/ HTTP/1.1\r\n"+password+"\r\n"), "204 No Content")
	require.Empty(t, opened)
	// What is no request is hung up on.
	require.Empty(t, askGate(t, address, "hello\r\n\r\n"))
	require.Empty(t, askGate(t, address, "GET http://a.example.test/ HTTP/1.1\r\nX: "+strings.Repeat("x", maxGateHead)+"\r\n\r\n"))
}

func TestTheGateCarriesSoManyAndNoMore(t *testing.T) {
	g := gateFor(t, nil, func(context.Context) (io.ReadWriteCloser, error) { return nil, errors.New("no") }, func(error) {})
	address, stop, err := g.serve(context.Background())
	require.NoError(t, err)
	defer stop()
	for range gateAtOnce {
		dialGate(t, address)
	}
	require.Eventually(t, func() bool {
		c := dialGate(t, address)
		_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		_, err := c.Read(make([]byte, 1))
		return errors.Is(err, io.EOF)
	}, 10*time.Second, 50*time.Millisecond, "one more than the limit is hung up on")
}

// An exec on a busy machine can end before it carried anything.
func TestAnEntranceThatEndsWithoutAnAnswerIsTriedAgain(t *testing.T) {
	ask := func(first string, ends int) (string, int, []string) {
		var mu sync.Mutex
		opened, said := 0, []string{}
		g := gateFor(t, nil, func(context.Context) (io.ReadWriteCloser, error) {
			near, far := net.Pipe()
			mu.Lock()
			defer mu.Unlock()
			opened++
			dies := opened <= ends
			go func() {
				defer func() { _ = far.Close() }()
				_, _ = far.Read(make([]byte, 4096))
				if !dies {
					_, _ = io.WriteString(far, "HTTP/1.1 200 OK\r\n\r\n")
				}
			}()
			return near, nil
		}, func(err error) {
			mu.Lock()
			defer mu.Unlock()
			said = append(said, err.Error())
		})
		address, stop, err := g.serve(context.Background())
		require.NoError(t, err)
		got := askGate(t, address, first+" HTTP/1.1\r\n"+password+"\r\n")
		stop()
		return got, opened, said
	}
	got, opened, said := ask("CONNECT a.example.test:443", 1)
	require.Contains(t, got, "200 OK")
	require.Equal(t, 2, opened)
	require.Empty(t, said)

	got, opened, said = ask("CONNECT a.example.test:443", 9)
	require.Contains(t, got, "502 Bad Gateway")
	require.Equal(t, 2, opened)
	require.Contains(t, said[0], "without an answer")

	// A plain request may have been carried out, so it is not sent twice.
	got, opened, said = ask("POST http://a.example.test/pay", 1)
	require.Contains(t, got, "502 Bad Gateway")
	require.Equal(t, 1, opened)
	require.NotEmpty(t, said)
}
