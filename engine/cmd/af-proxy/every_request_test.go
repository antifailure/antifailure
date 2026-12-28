package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// keptDoors are the ways in that keep a connection open, each as a function that opens one
// connection and returns how to send a request on it. The answer is its status and body,
// or an error when the connection is closed.
var keptDoors = []string{"proxy", "connect", "connect to a plain port", "transparent", "inspected", "http2", "h2c"}

type send func(method, path string) (int, string, error)

func (r *spelledRig) open(t *testing.T, way string) send {
	t.Helper()
	switch way {
	case "http2", "h2c":
		return r.openH2(t, way == "h2c")
	}
	conn := r.raw(t, way)
	reader := bufio.NewReader(conn)
	return func(method, path string) (int, string, error) {
		target := path
		if way == "proxy" {
			target = "http://" + spelledHost + path
		}
		if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer from-the-app\r\n\r\n",
			method, target, spelledHost); err != nil {
			return 0, "", err
		}
		return readAnswer(reader, method)
	}
}

func (r *spelledRig) openH2(t *testing.T, cleartext bool) send {
	t.Helper()
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: r.roots, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}
	scheme, address := "https", r.openTLS
	if cleartext {
		scheme, address = "http", r.openHTTP
		tr.Protocols = h2cPriorKnowledge()
	}
	opened := 0
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		opened++
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
	// A ClientConn is one connection and cannot dial another. The transport by itself can,
	// although the first is good: it hands a new connection to the request before it puts
	// it where the next request looks.
	conn, err := tr.NewClientConn(t.Context(), scheme, net.JoinHostPort(spelledHost, scheme))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return func(method, path string) (int, string, error) {
		req, err := http.NewRequestWithContext(t.Context(), method, scheme+"://"+spelledHost+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer from-the-app")
		resp, err := conn.RoundTrip(req)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, 2, resp.ProtoMajor)
		require.Equal(t, 1, opened, "the requests did not share a connection")
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), err
	}
}

// decided are the decisions on requests, without the one a tunnel is opened with.
func (r *spelledRig) decided() []record {
	var out []record
	for _, rec := range r.decisions() {
		if rec.Event == "decision" && rec.Method != http.MethodConnect {
			out = append(out, rec)
		}
	}
	return out
}

// modeRow is what one mode does with a request for /v1/charges.
type modeRow struct {
	rule   schema.EgressRule
	status int
	// arrives is the Authorization the service gets, or empty when nothing arrives.
	arrives string
	// emulated is whether what arrives went to the emulator.
	emulated bool
	allowed  bool
}

var modeRows = map[schema.Mode]modeRow{
	schema.ModeBlock:   {status: 403},
	schema.ModeAllow:   {status: 200, arrives: "Bearer from-the-app", allowed: true},
	schema.ModeSandbox: {rule: schema.EgressRule{Credential: "PATH_KEY"}, status: 200, arrives: "Bearer sk_test_path", allowed: true},
	schema.ModeCapture: {status: 200},
	schema.ModeMock:    {rule: schema.EgressRule{Fixtures: "charges"}, status: 200},
	schema.ModeEmulate: {rule: schema.EgressRule{Emulator: "local"}, status: 200, arrives: "Bearer from-the-app", emulated: true},
	// No model is set up here, which synth says instead of asking the service.
	schema.ModeSynth: {status: 403},
}

// The table: every mode, on every way in, as the first, second and third request of one
// connection, after requests that another rule allows.
func TestEveryRequestOfAConnectionIsDecided(t *testing.T) {
	for _, mode := range schema.AllModes() {
		row, ok := modeRows[mode]
		require.True(t, ok, "the mode %s has no row: say what it does with a request, and every way in is checked", mode)
		row.rule.Mode, row.rule.Paths = mode, []string{"/v1/charges"}
		rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/ok"}}, row.rule)
		for _, way := range keptDoors {
			for position := 1; position <= 3; position++ {
				t.Run(fmt.Sprintf("%s/%s/%d", mode, way, position), func(t *testing.T) {
					before := len(rig.decided())
					rig.service.take()
					ask := rig.open(t, way)
					for range position - 1 {
						status, _, err := ask("GET", "/ok")
						require.NoError(t, err)
						require.Equal(t, 200, status)
					}
					require.Len(t, rig.service.take(), position-1)
					status, body, err := ask("GET", "/v1/charges")
					require.NoError(t, err)
					require.Equal(t, row.status, status, body)

					require.Eventually(t, func() bool { return len(rig.decided()) == before+position }, 5*time.Second, time.Millisecond,
						"every request has its line in the log")
					recs := rig.decided()[before:]
					for _, rec := range recs[:position-1] {
						require.Equal(t, "/ok", rec.Path)
						require.Equal(t, "allow", rec.Mode)
					}
					last := recs[position-1]
					require.Equal(t, "/v1/charges", last.Path)
					require.Equal(t, string(mode), last.Mode)
					require.Equal(t, row.allowed, last.Allowed)
					require.Equal(t, mode == schema.ModeSandbox, last.Substituted)

					heads := rig.service.takeHeads()
					if row.arrives == "" {
						require.Empty(t, rig.service.take(), "the service was asked")
						return
					}
					require.Equal(t, []string{"/v1/charges"}, rig.service.take())
					head := heads[len(heads)-1]
					require.Equal(t, row.arrives, head.Get("Authorization"))
					require.Equal(t, row.emulated, head.Get("X-Antifailure-Emulated") != "")
				})
			}
		}
	}
}

// A new function that asks the policy is a new way in, and needs a row in keptDoors or a
// reason here.
func TestEveryPlaceThatDecidesIsInTheTable(t *testing.T) {
	known := map[string]string{
		"serveRequest":        "transparent, inspected, connect, connect to a plain port",
		"decideH2":            "http2, h2c",
		"serveHTTP":           "proxy",
		"serveConnect":        "the tunnel itself, one decision for each",
		"serveTransparentTLS": "a connection nobody reads inside, one decision for each",
		"serveStream":         "a database or mail connection, one decision for each",
	}
	files, err := parser.ParseDir(token.NewFileSet(), ".", nil, 0) //nolint:staticcheck // one package, no build tags to mind
	require.NoError(t, err)
	found := map[string]bool{}
	for name, file := range files["main"].Files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Evaluate" {
					found[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	for name := range found {
		require.Contains(t, known, name, "%s decides requests and is not in the table", name)
	}
	require.Len(t, found, len(known))
}

// everyHTTP1 are the ways in that share serveRequests.
var everyHTTP1 = []string{"transparent", "inspected", "connect", "connect to a plain port"}

func chargesBlocked(t *testing.T) *spelledRig {
	return newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}})
}

// What a client writes in one go is read by one parser. Whatever follows a body by that
// reading is the next request and is decided, and what has two readings is not sent on.
func TestARequestBehindABodyIsDecided(t *testing.T) {
	const hidden = "GET /v1/charges HTTP/1.1\r\nHost: " + spelledHost + "\r\n\r\n"
	rig := chargesBlocked(t)
	for name, c := range map[string]struct {
		sent     string
		statuses []int
		arrived  []string
	}{
		"pipelined": {
			"GET /a HTTP/1.1\r\nHost: " + spelledHost + "\r\n\r\nGET /b HTTP/1.1\r\nHost: " + spelledHost + "\r\n\r\n" + hidden,
			[]int{200, 200, 403}, []string{"/a", "/b"}},
		"behind a body": {
			"POST /a HTTP/1.1\r\nHost: " + spelledHost + "\r\nContent-Length: 3\r\n\r\nabc" + hidden,
			[]int{200, 403}, []string{"/a"}},
		"behind chunks": {
			"POST /a HTTP/1.1\r\nHost: " + spelledHost + "\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\r\n\r\n" + hidden,
			[]int{200, 403}, []string{"/a"}},
		"a length beside chunks": {
			fmt.Sprintf("POST /a HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n%s", spelledHost, 5+len(hidden), hidden),
			[]int{200, 403}, []string{"/a"}},
		"a request inside a body is a body": {
			fmt.Sprintf("POST /a HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%sGET /b HTTP/1.1\r\nHost: %s\r\n\r\n", spelledHost, len(hidden), hidden, spelledHost),
			[]int{200, 200}, []string{"/a", "/b"}},
		"two lengths": {
			"POST /a HTTP/1.1\r\nHost: " + spelledHost + "\r\nContent-Length: 0\r\nContent-Length: 60\r\n\r\n" + hidden, []int{400}, nil},
		"an encoding nobody knows": {
			"POST /a HTTP/1.1\r\nHost: " + spelledHost + "\r\nTransfer-Encoding: xchunked\r\n\r\n" + hidden, []int{400}, nil},
		"a space before the colon": {
			"POST /a HTTP/1.1\r\nHost: " + spelledHost + "\r\nTransfer-Encoding : chunked\r\n\r\n" + hidden, []int{400}, nil},
		"a websocket with a body": {
			"GET /a HTTP/1.1\r\nHost: " + spelledHost + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nContent-Length: 60\r\n\r\n" + hidden, []int{400}, nil},
		"a tunnel inside": {
			"CONNECT " + spelledHost + ":443 HTTP/1.1\r\nHost: " + spelledHost + "\r\n\r\n", []int{400}, nil},
	} {
		for _, way := range everyHTTP1 {
			t.Run(name+"/"+way, func(t *testing.T) {
				rig.service.take()
				before := len(rig.lines())
				conn := rig.raw(t, way)
				go func() { _, _ = io.WriteString(conn, c.sent) }()
				reader := bufio.NewReader(conn)
				var statuses []int
				for range c.statuses {
					status, _, err := readAnswer(reader, "GET")
					require.NoError(t, err)
					statuses = append(statuses, status)
				}
				require.Equal(t, c.statuses, statuses)
				require.Equal(t, c.arrived, rig.service.take())
				extra := 0
				if strings.HasPrefix(way, "connect") {
					extra = 1
				}
				require.Eventually(t, func() bool { return len(rig.lines()) == before+len(c.statuses)+extra }, 5*time.Second, time.Millisecond,
					"every request has its line in the log, a refused one too")
			})
		}
	}
}

// The host is asked for each request, and a header cannot choose the port.
func TestEachRequestNamesItsOwnHost(t *testing.T) {
	rig := chargesBlocked(t)
	for _, way := range everyHTTP1 {
		conn := rig.raw(t, way)
		reader := bufio.NewReader(conn)
		for host, want := range map[string]int{spelledHost: 200, spelledHost + ":6379": 200} {
			_, err := fmt.Fprintf(conn, "GET /a HTTP/1.1\r\nHost: %s\r\n\r\n", host)
			require.NoError(t, err)
			status, _, err := readAnswer(reader, "GET")
			require.NoError(t, err)
			require.Equal(t, want, status)
		}
		_, err := io.WriteString(conn, "GET /a HTTP/1.1\r\nHost: other.test\r\n\r\n")
		require.NoError(t, err)
		status, _, err := readAnswer(reader, "GET")
		require.NoError(t, err)
		require.Equal(t, 403, status, way)
	}
	for _, address := range rig.dialed() {
		require.Contains(t, []string{spelledHost + ":80", spelledHost + ":443"}, address)
	}
}

func TestATunnelIsDecidedAndDialedOnItsOwnPort(t *testing.T) {
	rig := chargesBlocked(t)
	conn := rig.raw(t, "connect to port 8443")
	_, err := io.WriteString(conn, "GET /a HTTP/1.1\r\nHost: "+spelledHost+"\r\n\r\n")
	require.NoError(t, err)
	status, _, err := readAnswer(bufio.NewReader(conn), "GET")
	require.NoError(t, err)
	require.Equal(t, 200, status)
	require.Equal(t, []string{spelledHost + ":8443"}, rig.dialed())
	require.Equal(t, 8443, rig.waitFor(t, func(rec record) bool { return rec.Path == "/a" }).Port)
}

// What worked while the bytes were passed on unread has to work now that they are read.
func TestWhatAConnectionCarriesStillArrives(t *testing.T) {
	rig := chargesBlocked(t)
	release := make(chan struct{})
	rig.service.answer = func(w http.ResponseWriter, r *http.Request) bool {
		flusher, _ := w.(http.Flusher)
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: 1\n\n")
			flusher.Flush()
			<-release
			_, _ = io.WriteString(w, "data: 2\n\n")
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			_, _ = fmt.Fprintf(w, "%s trailer=%s expect=%s", body, r.Trailer.Get("X-Sum"), r.Header.Get("Expect"))
		case "/early", "/silent":
			// Answers before it has the body, and says nothing about the connection.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return true
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
			_, _ = io.Copy(io.Discard, conn)
		case "/cut":
			w.Header().Set("Content-Length", "10")
			_, _ = io.WriteString(w, "half")
			flusher.Flush()
			panic(http.ErrAbortHandler)
		case "/head":
			_, _ = fmt.Fprintf(w, "agent=%q encoding=%q upgrade=%q expect=%q", r.Header["User-Agent"], r.Header["Accept-Encoding"], r.Header["Upgrade"], r.Header["Expect"])
		case "/socket":
			if r.Header.Get("Upgrade") != "websocket" {
				w.WriteHeader(http.StatusUpgradeRequired)
				return true
			}
			conn, buffered, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return true
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\nhello ")
			line, _ := buffered.ReadString('\n')
			_, _ = io.WriteString(conn, "back "+line)
		default:
			return false
		}
		return true
	}
	asked := 0 // each one gets one line in the log, which can come after its answer
	logged := func() bool { return len(rig.decided()) == asked }
	request := func(first string, headers ...string) string {
		asked++
		var b strings.Builder
		b.WriteString(first + "\r\nHost: " + spelledHost + "\r\n")
		for _, h := range headers {
			b.WriteString(h + "\r\n")
		}
		return b.String() + "\r\n"
	}
	for _, way := range everyHTTP1 {
		t.Run(way, func(t *testing.T) {
			conn := rig.raw(t, way)
			reader := bufio.NewReader(conn)
			write := func(s string) {
				t.Helper()
				_, err := io.WriteString(conn, s)
				require.NoError(t, err)
			}

			write(request("GET /head HTTP/1.1"))
			_, body, err := readAnswer(reader, "GET")
			require.NoError(t, err)
			require.Equal(t, `agent=[] encoding=[] upgrade=[] expect=[]`, body, "nothing is added to a request")

			write(request("GET /head HTTP/1.1", "Connection: Upgrade", "Upgrade: h2c"))
			_, body, err = readAnswer(reader, "GET")
			require.NoError(t, err)
			require.Contains(t, body, "upgrade=[]", "after another upgrade nobody could read the requests")

			// The second is a stream, which is sent on while it is read.
			for _, kind := range []string{"text/plain", "application/grpc"} {
				write(request("POST /echo HTTP/1.1", "Content-Type: "+kind, "Transfer-Encoding: chunked", "Trailer: X-Sum") +
					"3\r\nabc\r\n0\r\nX-Sum: 7\r\n\r\n")
				_, body, err = readAnswer(reader, "POST")
				require.NoError(t, err)
				require.Equal(t, "abc trailer=7 expect=", body, kind)
			}

			// The client waits to be asked before it sends the body.
			write(request("POST /echo HTTP/1.1", "Content-Length: 3", "Expect: 100-continue"))
			line, err := reader.ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "HTTP/1.1 100 Continue\r\n", line)
			_, err = reader.ReadString('\n')
			require.NoError(t, err)
			write("abc")
			_, body, err = readAnswer(reader, "POST")
			require.NoError(t, err)
			require.Equal(t, "abc trailer= expect=", body)

			// An event arrives when it is sent and not when the answer ends.
			write(request("GET /events HTTP/1.1"))
			resp, err := http.ReadResponse(reader, nil)
			require.NoError(t, err)
			one := make([]byte, len("data: 1\n\n"))
			_, err = io.ReadFull(resp.Body, one)
			require.NoError(t, err)
			release <- struct{}{}
			rest, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, "data: 1\n\ndata: 2\n\n", string(one)+string(rest))

			// HEAD has a length and no body, and the connection goes on after it.
			write(request("HEAD /ok HTTP/1.1") + request("GET /ok HTTP/1.1"))
			status, body, err := readAnswer(reader, "HEAD")
			require.NoError(t, err)
			require.Equal(t, 200, status)
			require.Empty(t, body)
			status, _, err = readAnswer(reader, "GET")
			require.NoError(t, err)
			require.Equal(t, 200, status)

			// An answer that breaks off reaches the client as one, and ends the connection.
			write(request("GET /cut HTTP/1.1"))
			_, body, err = readAnswer(reader, "GET")
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			require.Equal(t, "half", body)

			// A client that asks for the end of the connection gets it.
			conn = rig.raw(t, way)
			write(request("GET /silent HTTP/1.1", "Connection: close"))
			all, err := io.ReadAll(conn)
			require.NoError(t, err)
			require.Contains(t, string(all), "Connection: close")

			// A client of HTTP/1.0 gets an answer without chunks.
			conn = rig.raw(t, way)
			write(request("GET /events HTTP/1.0"))
			go func() { release <- struct{}{} }()
			all, err = io.ReadAll(conn)
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(string(all), "HTTP/1.0 200"), string(all))
			require.NotContains(t, strings.ToLower(string(all)), "chunked")
			require.True(t, strings.HasSuffix(string(all), "\r\n\r\ndata: 1\n\ndata: 2\n\n"), string(all))

			// The service answers before it read a stream to its end. What is left of the
			// body is not taken for a request, so the connection ends with the answer.
			require.Eventually(t, logged, 5*time.Second, time.Millisecond, "a line of a request before this one is missing")
			conn = rig.raw(t, way)
			early := request("POST /early HTTP/1.1", "Content-Type: application/grpc", "Content-Length: 40000000")
			go func(conn net.Conn) {
				_, _ = io.WriteString(conn, early)
				_, _ = conn.Write(bytes.Repeat([]byte("GET /v1/charges HTTP/1.1\r\n\r\n"), 1<<20))
			}(conn)
			reader = bufio.NewReader(conn)
			resp, err = http.ReadResponse(reader, nil)
			require.NoError(t, err)
			require.Equal(t, 200, resp.StatusCode)
			require.True(t, resp.Close)
			_ = resp.Body.Close()
			// The proxy really ends it, and does not only say so.
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
			_, err = io.Copy(io.Discard, reader)
			require.NotErrorIs(t, err, os.ErrDeadlineExceeded, "the connection is still open after a body that nobody read")
			_ = conn.Close()
			require.Eventually(t, logged, 5*time.Second, time.Millisecond, "one line for the request, and none for what is in its body")

			// A websocket, which is decided once and then belongs to both ends.
			conn = rig.raw(t, way)
			write(request("GET /socket HTTP/1.1", "Connection: keep-alive, Upgrade", "Upgrade: websocket", "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==") + "ping\n")
			all, err = io.ReadAll(conn)
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(string(all), "HTTP/1.1 101 "), string(all))
			require.True(t, strings.HasSuffix(string(all), "\r\n\r\nhello back ping\n"), string(all))
			require.Eventually(t, func() bool {
				lines := rig.decided()
				last := lines[len(lines)-1]
				return last.Status == 101 && last.Allowed && strings.HasSuffix(last.Reason, "nothing sent inside it was looked at.")
			}, 5*time.Second, time.Millisecond, "the log says what was not looked at")
			for _, rec := range rig.decided() {
				require.NotEqual(t, "/v1/charges", rec.Path, "a body was read as a request")
			}
		})
	}
}

// A service cannot make a tunnel of a connection by answering 101. Only a websocket that
// was asked for and that the service agreed to is joined, on every way in and in every
// mode that asks a service.
func TestAnAnswerCannotOpenATunnel(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow}, schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/v1/charges"}},
		schema.EgressRule{Mode: schema.ModeEmulate, Emulator: "local", Paths: []string{"/emulated"}})
	var mu sync.Mutex
	var got []byte
	heads := map[string]string{
		"/plain": "", "/emulated": "",
		"/websocket":  "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n",
		"/other":      "Connection: Upgrade\r\nUpgrade: other\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n",
		"/no-accept":  "Connection: Upgrade\r\nUpgrade: websocket\r\n",
		"/not-agreed": "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: AAAAAAAAAAAAAAAAAAAAAAAAAAA=\r\n",
	}
	rig.service.answer = func(w http.ResponseWriter, r *http.Request) bool {
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return false // HTTP/2, which has no 101
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n"+heads[r.URL.Path]+"\r\n")
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		all, _ := io.ReadAll(buffered)
		mu.Lock()
		got = append(got, all...)
		mu.Unlock()
		return true
	}
	const asks = "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
	for _, way := range append([]string{"proxy"}, everyHTTP1...) {
		for _, c := range []struct{ path, headers string }{
			{"/plain", ""}, {"/websocket", ""}, {"/emulated", ""}, {"/emulated", asks},
			{"/plain", asks}, {"/other", asks}, {"/no-accept", asks}, {"/not-agreed", asks},
		} {
			if way == "proxy" && c.headers != "" {
				continue // an upgrade is not passed on there
			}
			conn := rig.raw(t, way)
			target := c.path
			if way == "proxy" {
				target = "http://" + spelledHost + c.path
			}
			_, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\n%s\r\nGET /v1/charges HTTP/1.1\r\nHost: %s\r\n\r\n", target, spelledHost, c.headers, spelledHost)
			require.NoError(t, err)
			status, _, err := readAnswer(bufio.NewReader(conn), "GET")
			require.NoError(t, err)
			require.Equal(t, 502, status, "%s %s", way, c.path)
			_ = conn.Close()
		}
	}
	mu.Lock()
	defer mu.Unlock()
	require.Empty(t, string(got), "the service was sent something nobody decided")
}

// One client cannot fill the memory with a request that has no end.
func TestARequestHeadHasALimit(t *testing.T) {
	rig := chargesBlocked(t)
	rig.service.answer = func(_ http.ResponseWriter, r *http.Request) bool {
		_, _ = io.Copy(io.Discard, r.Body)
		return false
	}
	for _, way := range everyHTTP1 {
		for name, start := range map[string]string{
			"line": "GET /", "header": "GET /ok HTTP/1.1\r\nHost: " + spelledHost + "\r\nX: ",
		} {
			before := len(rig.lines())
			want := before + 4
			if strings.HasPrefix(way, "connect") {
				want++
			}
			conn := rig.raw(t, way)
			// A first request as long as this shows that the limit begins again for each.
			long := strings.Repeat("a", 700_000)
			reader := bufio.NewReader(conn)
			for range 2 {
				_, err := io.WriteString(conn, "GET /ok HTTP/1.1\r\nHost: "+spelledHost+"\r\nX: "+long+"\r\n\r\n")
				require.NoError(t, err)
				status, _, err := readAnswer(reader, "GET")
				require.NoError(t, err)
				require.Equal(t, 200, status, way)
			}
			// A body may be longer than a head.
			_, err := fmt.Fprintf(conn, "POST /ok HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", spelledHost, 2*maxRequestHead, strings.Repeat("a", 2*maxRequestHead))
			require.NoError(t, err)
			status, _, err := readAnswer(reader, "POST")
			require.NoError(t, err)
			require.Equal(t, 200, status, way)

			_, err = io.WriteString(conn, start+strings.Repeat("a", maxRequestHead-len(start)))
			require.NoError(t, err)
			status, _, err = readAnswer(reader, "GET")
			require.NoError(t, err)
			require.Equal(t, http.StatusRequestHeaderFieldsTooLarge, status, "%s %s", way, name)
			require.Eventually(t, func() bool { return len(rig.lines()) == want }, 5*time.Second, time.Millisecond)
			require.Equal(t, http.StatusRequestHeaderFieldsTooLarge, rig.lines()[want-1].Status)
		}
	}
}

// A sandbox rule promises that no real key leaves, and a message inside a websocket could
// carry one.
func TestASandboxRuleOpensNoWebsocket(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow}, schema.EgressRule{Mode: schema.ModeSandbox, Credential: "PATH_KEY", Paths: []string{"/v1"}})
	for i, way := range everyHTTP1 {
		conn := rig.raw(t, way)
		_, err := io.WriteString(conn, "GET /v1/live HTTP/1.1\r\nHost: "+spelledHost+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		require.NoError(t, err)
		status, body, err := readAnswer(bufio.NewReader(conn), "GET")
		require.NoError(t, err)
		require.Equal(t, 403, status, way)
		require.Contains(t, body, socketInSandbox)
		require.Empty(t, rig.service.take(), way)
		var last record
		require.Eventually(t, func() bool {
			lines := rig.decided()
			if len(lines) != i+1 {
				return false
			}
			last = lines[i]
			return true
		}, 5*time.Second, time.Millisecond, way)
		require.Equal(t, socketInSandbox, last.Reason)
		require.False(t, last.Allowed)
		require.Equal(t, "block", last.Mode, "it is no sandbox call that left without its key")
	}
}

// The provider's own header is picked by the name of the host, so the name has one form
// when it is picked, however the client wrote it.
func TestASandboxKeyIsPutInHoweverTheHostIsWritten(t *testing.T) {
	for _, c := range []struct{ host, header, sent, want string }{
		{"api.postmarkapp.com", "X-Postmark-Server-Token", "own", "sk_test_path"},
		{"api.stripe.com", "Authorization", "Bearer own", "Bearer sk_test_path"},
		{"api.sendgrid.com", "Authorization", "Bearer own", "Bearer sk_test_path"},
		{"api.twilio.com", "Authorization", "Basic QUMxOm93bg==", "Basic QUMxOnNrX3Rlc3RfcGF0aA=="},
		{"api.other.com", "X-Api-Key", "own", "sk_test_path"},
	} {
		rig := newSpelledRig(t, schema.EgressRule{Host: c.host, Mode: schema.ModeSandbox, Credential: "PATH_KEY"})
		for _, written := range []string{c.host, strings.ToUpper(c.host), c.host + ".", strings.ToUpper(c.host[:5]) + c.host[5:] + ":80"} {
			for _, way := range []string{"proxy", "transparent"} {
				rig.service.takeHeads()
				conn := rig.raw(t, way)
				target := "/x"
				if way == "proxy" {
					target = "http://" + written + "/x"
				}
				_, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\n%s: %s\r\n\r\n", target, written, c.header, c.sent)
				require.NoError(t, err)
				status, _, err := readAnswer(bufio.NewReader(conn), "GET")
				require.NoError(t, err)
				require.Equal(t, 200, status, "%s %s", way, written)
				heads := rig.service.takeHeads()
				require.Len(t, heads, 1)
				require.Equal(t, c.want, heads[0].Get(c.header), "%s %s", way, written)
			}
		}
	}
}

// A connection that stops in its first bytes does not hold the sidecar.
func TestAConnectionThatStopsIsNotWaitedForLong(t *testing.T) {
	for _, sent := range []string{"", "P", "PR", "PRI", "PRI * HTTP/2.0"} {
		client, server := net.Pipe()
		go func() { _, _ = io.WriteString(client, sent) }()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, isH2C, err := opening(server, bufio.NewReader(server), 50*time.Millisecond)
			if isH2C || (sent == "") != (err != nil) {
				t.Errorf("%q: %v %v", sent, isH2C, err)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%q holds the connection", sent)
		}
		_ = client.Close()
		_ = server.Close()
	}
}

// A CONNECT on a connection that is already to a service, which HTTP/2 writes with no
// scheme and no path.
func TestATunnelInsideHTTP2IsRefused(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow}, schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/never"}})
	h2 := &tls.Config{ServerName: spelledHost, RootCAs: rig.roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}}
	for i, open := range []func() net.Conn{
		func() net.Conn { return tls.Client(dialTo(t, rig.openTLS), h2) },
		func() net.Conn { return dialTo(t, rig.openHTTP) },
	} {
		rig.dialed()
		answer := askH2Fields(t, open(), [][2]string{{":method", "CONNECT"}, {":authority", spelledHost + ":443"}})
		require.Equal(t, "400\n"+tunnelInside+"\n", answer)
		require.Empty(t, rig.service.take())
		require.Empty(t, rig.dialed())
		require.Eventually(t, func() bool {
			var refused int
			for _, rec := range rig.lines() {
				if rec.Reason == tunnelInside && !rec.Allowed && rec.Status == 400 {
					refused++
				}
			}
			return refused == i+1
		}, 5*time.Second, time.Millisecond, "a refusal has its line in the log")
	}
}

func TestARequestWithoutAHostSaysSo(t *testing.T) {
	rig := chargesBlocked(t)
	conn := rig.raw(t, "transparent")
	_, err := io.WriteString(conn, "GET /ok HTTP/1.1\r\n\r\n")
	require.NoError(t, err)
	status, body, err := readAnswer(bufio.NewReader(conn), "GET")
	require.NoError(t, err)
	require.Equal(t, 400, status)
	require.Contains(t, body, noHostHeader)
	require.Equal(t, noHostHeader, rig.waitFor(t, func(rec record) bool { return rec.Status == 400 }).Reason)
}

// A user and password in an address stay here: the service gets neither, in a header or in
// the request line.
func TestAUserInAnAddressIsNotPassedOn(t *testing.T) {
	rig := chargesBlocked(t)
	for _, way := range append([]string{"proxy"}, everyHTTP1...) {
		rig.service.take()
		rig.service.takeHeads()
		conn := rig.raw(t, way)
		_, err := fmt.Fprintf(conn, "GET http://me:%s@%s/ok HTTP/1.1\r\nHost: %s\r\n\r\n", liveKey(), spelledHost, spelledHost)
		require.NoError(t, err)
		status, _, err := readAnswer(bufio.NewReader(conn), "GET")
		require.NoError(t, err)
		require.Equal(t, 200, status, way)
		heads := rig.service.takeHeads()
		require.Len(t, heads, 1, way)
		require.NotContains(t, heads[0], "Authorization", way)
		require.Equal(t, []string{"/ok"}, rig.service.take(), way)
		require.Equal(t, spelledHost, rig.service.host, way)
	}
}

// A live credential in a trailer comes after the body, and is not passed on either.
func TestALiveCredentialInATrailerIsNotPassedOn(t *testing.T) {
	rig := chargesBlocked(t)
	var mu sync.Mutex
	var got []byte
	rig.service.answer = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/quiet/") {
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			got = fmt.Append(got, r.Trailer)
			mu.Unlock()
			return false
		}
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return true
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\nok\r\n")
		all, _ := io.ReadAll(buffered)
		mu.Lock()
		got = append(got, all...)
		mu.Unlock()
		return true
	}
	start := func(path, kind string) string {
		return "POST " + path + " HTTP/1.1\r\nHost: " + spelledHost + "\r\nContent-Type: " + kind +
			"\r\nTransfer-Encoding: chunked\r\nTrailer: X-Sum\r\n\r\n3\r\nabc\r\n"
	}
	end := "0\r\nX-Sum: " + liveKey() + "\r\n\r\n"
	last := func(t *testing.T, before int) {
		t.Helper()
		require.Eventually(t, func() bool { return len(rig.decided()) == before+1 }, 5*time.Second, time.Millisecond)
		rec := rig.decided()[before]
		require.False(t, rec.Allowed)
		require.Contains(t, rec.Reason, "This request carries a live credential: ")
		mu.Lock()
		defer mu.Unlock()
		require.NotContains(t, string(got), liveKey())
	}
	// Each request has a path of its own. A stream reaches the service before it is refused,
	// and the service can note it only when the next case has begun. Nothing but the streams
	// may ever arrive, under any path.
	quiet := func(way, kind string) string { return "/quiet/" + strings.ReplaceAll(way, " ", "-") + "/" + kind }
	streams := []string{"/duplex"}
	onlyStreams := func(t *testing.T) {
		t.Helper()
		for _, path := range rig.service.take() {
			require.Contains(t, streams, path, "the service was asked")
		}
	}
	for _, way := range everyHTTP1 {
		for _, kind := range []string{"text/plain", "application/grpc"} {
			t.Run(way+"/"+kind, func(t *testing.T) {
				before := len(rig.decided())
				conn := rig.raw(t, way)
				path := quiet(way, kind)
				if kind != "text/plain" {
					streams = append(streams, path)
				}
				_, err := io.WriteString(conn, start(path, kind)+end)
				require.NoError(t, err)
				status, body, err := readAnswer(bufio.NewReader(conn), "POST")
				require.NoError(t, err)
				require.Equal(t, 403, status)
				require.NotContains(t, body, liveKey())
				last(t, before)
				onlyStreams(t)
			})
		}
		t.Run(way+"/after the answer began", func(t *testing.T) {
			before := len(rig.decided())
			conn := rig.raw(t, way)
			_, err := io.WriteString(conn, start("/duplex", "application/grpc"))
			require.NoError(t, err)
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			require.NoError(t, err)
			_, err = io.WriteString(conn, end)
			require.NoError(t, err)
			_, err = io.ReadAll(resp.Body)
			require.Error(t, err)
			_ = resp.Body.Close()
			last(t, before)
		})
	}
	// The explicit proxy and HTTP/2 read the same trailers from net/http.
	for _, way := range []string{"proxy", "http2", "h2c"} {
		for _, kind := range []string{"text/plain", "application/grpc"} {
			t.Run(way+"/"+kind, func(t *testing.T) {
				tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: rig.roots, MinVersion: tls.VersionTLS12}}
				scheme, address := "http", rig.explicit
				switch way {
				case "proxy":
					tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: rig.explicit})
				case "http2":
					scheme, address, tr.ForceAttemptHTTP2 = "https", rig.openTLS, true
				case "h2c":
					address, tr.Protocols = rig.openHTTP, h2cPriorKnowledge()
				}
				tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", address)
				}
				defer tr.CloseIdleConnections()
				req, err := http.NewRequestWithContext(t.Context(), "POST", scheme+"://"+spelledHost+quiet(way, kind), io.MultiReader(strings.NewReader("abc")))
				require.NoError(t, err)
				req.Header.Set("Content-Type", kind)
				req.Trailer = http.Header{"X-Sum": {liveKey()}}
				if kind != "text/plain" {
					streams = append(streams, quiet(way, kind))
				}
				resp, err := tr.RoundTrip(req)
				require.NoError(t, err)
				_ = resp.Body.Close()
				if kind == "text/plain" {
					require.Equal(t, 403, resp.StatusCode)
				}
				onlyStreams(t)
				mu.Lock()
				defer mu.Unlock()
				require.NotContains(t, string(got), liveKey())
			})
		}
	}
}
