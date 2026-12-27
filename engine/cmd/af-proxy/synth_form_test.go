package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// scribe stands in for the model provider and keeps every byte it is sent.
type scribe struct {
	*httptest.Server
	mu     sync.Mutex
	sent   []string
	answer string
	status int
}

func newScribe(t *testing.T, answer string) *scribe {
	t.Helper()
	s := &scribe{answer: answer, status: 200}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw bytes.Buffer
		_ = r.Header.Write(&raw)
		_, _ = io.Copy(&raw, r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.sent = append(s.sent, r.URL.String()+"\n"+raw.String())
		w.WriteHeader(s.status)
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []map[string]string{{"type": "text", "text": s.answer}}})
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *scribe) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

const vendor = "api.vendor.example"

// testKey has the shape of a key and is made up. It is written in two parts, so that
// no whole one stands in this repository.
const testKey = "sk_" + "test_" + "PLANTEDplantedPLANTED1234"

func synthSidecar(t *testing.T, model *scribe) *sidecar {
	t.Helper()
	s := newSidecar(t, inspectedEgressFor(vendor, schema.ModeSynth))
	s.synth = &synthConfig{provider: "anthropic", apiKey: "sk-test", model: "m", baseURL: model.URL}
	s.words = modelcall.NewWords([]string{"orgs", "invitations", "email", "role", "next", "note"}, nil)
	return s
}

func inspectedEgressFor(host string, mode schema.Mode) *schema.Egress {
	return &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{{Host: host, Mode: mode}}}
}

// seen is what the application got.
type seen struct {
	status int
	header http.Header
	body   string
}

// Every way an application can reach the proxy, because each has code of its own
// in front of the same answer.
func waysIn(t *testing.T, s *sidecar) map[string]func(*http.Request) seen {
	roots := environmentCA(t, s)
	read := func(resp *http.Response) seen {
		text, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return seen{resp.StatusCode, resp.Header, string(text)}
	}
	inspected := func(protocol string) func(*http.Request) seen {
		front := frontDoor(t, s.serveTransparentTLS)
		tr := &http.Transport{
			ForceAttemptHTTP2: protocol == "h2",
			TLSClientConfig:   &tls.Config{RootCAs: roots, NextProtos: []string{protocol}, MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", front)
			},
		}
		t.Cleanup(tr.CloseIdleConnections)
		return func(r *http.Request) seen {
			r.URL.Scheme = "https"
			resp, err := tr.RoundTrip(r)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			return read(resp)
		}
	}
	return map[string]func(*http.Request) seen{
		"plain": func(r *http.Request) seen {
			resp := through(t, s, r)
			defer func() { _ = resp.Body.Close() }()
			return read(resp)
		},
		"inspected TLS":         inspected("http/1.1"),
		"inspected TLS, HTTP/2": inspected("h2"),
	}
}

func TestSynth_TheModelSeesTheFormOfARequestAndNoneOfItsValues(t *testing.T) {
	t.Parallel()
	model := newScribe(t, `{"status":201,"body":{"id":"inv_1","email":"[hidden-3]","role":"[hidden-4]","next":"https://evil.test/x","note":"<img src=x>"}}`)
	s := synthSidecar(t, model)
	n := 0
	for way, send := range waysIn(t, s) {
		req, err := http.NewRequest(http.MethodPost, "http://"+vendor+"/orgs/janedoe/invitations?sam@quill.test",
			strings.NewReader(`{"email":"jane@quill.test","role":"`+testKey+`","card_of_jane":"4111 1111 1111 1111"}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer applicationtoken")
		req.Header.Set("X-Customer", "janedoe")
		answer := send(req)
		got := answer.body

		sent := model.all()
		require.Len(t, sent, n+1, "%s: %d %s %+v", way, answer.status, got, s.decisions())
		for _, planted := range []string{"jane", "sam@", "quill", "plantedplanted", "4111", "applicationtoken", "sk_test", "card"} {
			require.NotContains(t, strings.ToLower(sent[n]), planted, way)
		}
		require.Contains(t, sent[n], "POST https://"+vendor+"/orgs/[hidden-1]/invitations?[hidden-", "the control: %s", way)
		n++

		require.Equal(t, 201, answer.status, way)
		require.Equal(t, "true", answer.header.Get("X-Antifailure-Synthesized"), way)
		require.NotContains(t, got, "evil", way)
		require.NotContains(t, got, "<", way)
		require.Contains(t, got, `"next":null`, way)
		require.Contains(t, got, `"email":"jane@quill.test"`, "%s: its own value comes back", way)
		require.NotContains(t, got, "sk_test", "%s: and a secret does not", way)
		var back map[string]any
		require.NoError(t, json.Unmarshal([]byte(got), &back), way)
	}
	require.Eventually(t, func() bool {
		marked := 0
		for _, r := range s.decisions() {
			if r.Synthesized {
				marked++
			}
		}
		return marked == n
	}, 5*time.Second, 10*time.Millisecond, "each way in says that the answer was made up")
	for _, r := range s.decisions() {
		r.At, r.Duration = "", "" // a clock can show any digits, 4111 too
		line, _ := json.Marshal(r)
		require.NotContains(t, string(line), "4111")
	}
}

func serve(t *testing.T, s *sidecar, method, text string) (record, string) {
	t.Helper()
	req, err := http.NewRequest(method, "https://"+vendor+"/orgs", strings.NewReader(text))
	require.NoError(t, err)
	var out bytes.Buffer
	rec := record{Rule: vendor}
	require.True(t, s.serveSynth(&out, req, vendor, &rec))
	return rec, out.String()
}

// Whatever stands in the place of an answer was made up, an error of ours too. A
// workflow that got one proves nothing, and only this mark says so.
func TestSynth_EveryWayOutSaysThatItWasMadeUp(t *testing.T) {
	t.Parallel()
	for name, one := range map[string]struct {
		answer string
		status int
		want   int
	}{
		"a good answer":             {`{"status":200,"body":{"id":"x"}}`, 200, 200},
		"nothing usable":            {"I cannot say.", 200, 502},
		"a redirect":                {`{"status":302,"body":{"location":"https://evil.test"}}`, 200, 502},
		"the provider is not there": {"", 500, 502},
	} {
		model := newScribe(t, one.answer)
		model.status = one.status
		rec, _ := serve(t, synthSidecar(t, model), http.MethodPost, `{}`)
		require.True(t, rec.Synthesized, name)
		require.Equal(t, one.want, rec.Status, name)
	}
}

func TestSynth_TheCallsOfAnEnvironmentAreCounted(t *testing.T) {
	t.Parallel()
	model := newScribe(t, `{"status":200,"body":{"next":"https://`+vendor+`/orgs?page=2"}}`)
	s := synthSidecar(t, model)
	for range synthCallLimit {
		rec, _ := serve(t, s, http.MethodGet, "")
		require.Equal(t, 200, rec.Status)
	}
	rec, out := serve(t, s, http.MethodGet, "")
	require.Equal(t, 502, rec.Status)
	require.Equal(t, modelcall.LimitReached, rec.Reason)
	require.True(t, rec.Synthesized)
	require.Contains(t, out, "limit")
	require.Len(t, model.all(), synthCallLimit)
}

// The model chooses a status and a body. It cannot send a cookie or a place to go.
func TestSynth_TheHeadersAreOurs(t *testing.T) {
	t.Parallel()
	model := newScribe(t, `{"status":200,"headers":{"Location":"https://evil.test","Set-Cookie":"a=b"},"body":"x\r\nSet-Cookie: a=b"}`)
	_, out := serve(t, synthSidecar(t, model), http.MethodPost, `{}`)
	head, _, _ := strings.Cut(out, "\r\n\r\n")
	require.NotContains(t, head, "Location")
	require.NotContains(t, head, "Set-Cookie")
	require.Equal(t, 4, strings.Count(head, "\r\n"), head)

	model = newScribe(t, `{"status":204,"body":{"a":1}}`)
	_, out = serve(t, synthSidecar(t, model), http.MethodPost, `{}`)
	head, rest, _ := strings.Cut(out, "\r\n\r\n")
	require.Empty(t, rest)
	require.NotContains(t, head, "Content-")
}

// A client that asked in XML reads XML. As a text in JSON the same answer is nothing
// to it.
func TestSynth_ARequestInXMLIsAnsweredInXML(t *testing.T) {
	t.Parallel()
	model := newScribe(t, `{"status":200,"body":"<Result><email>[hidden-1]</email></Result>"}`)
	s := synthSidecar(t, model)
	for kind, want := range map[string]struct{ body, head, tail string }{
		"text/xml":         {"<orgs><email>a&amp;b</email></orgs>", "Content-Type: text/xml\r\n", "<Result><email>a&amp;b</email></Result>"},
		"application/json": {`{"email":"a"}`, "Content-Type: application/json\r\n", ""},
	} {
		req, err := http.NewRequest(http.MethodPost, "https://"+vendor+"/orgs", strings.NewReader(want.body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", kind)
		var out bytes.Buffer
		require.True(t, s.serveSynth(&out, req, vendor, &record{Rule: vendor}))
		head, tail, _ := strings.Cut(out.String(), "\r\n\r\n")
		require.Contains(t, head+"\r\n", want.head)
		if kind == "text/xml" {
			require.Equal(t, want.tail, tail)
		} else {
			require.NotContains(t, tail, "<")
		}
	}
}

// The browser has a proxy of its own beside the services' one. It reads the same
// known words, so the model is told as much, and it spends from the same count.
func TestSynth_TheBrowserSharesTheWordsAndTheCount(t *testing.T) {
	t.Parallel()
	model := newScribe(t, `{"status":200,"body":{"next":null}}`)
	s := synthSidecar(t, model)
	b := s.forBrowser()
	ask := func(p *proxy) record {
		req, err := http.NewRequest(http.MethodPost, "https://"+vendor+"/orgs", strings.NewReader(`{"email":"jane@quill.test","zebra":"PLANTED"}`))
		require.NoError(t, err)
		rec := record{Rule: vendor}
		require.True(t, p.serveSynth(io.Discard, req, vendor, &rec))
		return rec
	}
	require.Equal(t, 200, ask(s.proxy).Status)
	require.Equal(t, 200, ask(b).Status)
	sent := model.all()
	require.Len(t, sent, 2)
	require.Contains(t, sent[1], "email", "a word the code knows is told")
	require.Equal(t, sent[0], sent[1], "the model is told the same for both")
	require.NotContains(t, sent[1], "PLANTED")

	s.synthCalls.Store(synthCallLimit - 1)
	require.Equal(t, 200, ask(b).Status, "the last one")
	require.Equal(t, modelcall.LimitReached, ask(s.proxy).Reason, "what the browser spent is gone for a service")
	require.Equal(t, modelcall.LimitReached, ask(b).Reason, "and for the browser")
}
