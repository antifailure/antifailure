package main

import (
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/antifailure/antifailure/engine/internal/modelcall"
)

// Synth asks a model to invent a response, and marks everything downstream of
// it as unverified rather than passed.
//
// It is an escape hatch, not a mode to rely on, and the design says so at
// every turn. A workflow that touched a synthesized response reports
// unverified, which is neither a pass nor a failure, because the answer came
// from a model rather than from the thing being tested. The response header
// says so too, so an application logging it can tell.
//
// It exists because the alternative is worse. Somebody exploring a provider
// with no sandbox and no fixtures gets a refusal and stops; with this they get
// something shaped right, keep moving, and are told plainly that nothing they
// just saw is evidence.
//
// The key is the user's, read from this process's environment. With none, a
// synth rule refuses and says which variable to set.

// synthConfig is where a model is reached.
type synthConfig struct {
	provider string
	apiKey   string
	model    string
	baseURL  string
}

// synthFromEnvironment reads a configuration, or nothing.
func synthFromEnvironment(getenv func(string) string) *synthConfig {
	if key := getenv("ANTHROPIC_API_KEY"); key != "" {
		return &synthConfig{
			provider: "anthropic", apiKey: key,
			model:   orDefault(getenv("AF_MODEL"), "claude-sonnet-5"),
			baseURL: orDefault(getenv("ANTHROPIC_BASE_URL"), "https://api.anthropic.com"),
		}
	}
	if key := getenv("OPENAI_API_KEY"); key != "" {
		return &synthConfig{
			provider: "openai", apiKey: key,
			model:   orDefault(getenv("AF_MODEL"), "gpt-4.1"),
			baseURL: orDefault(getenv("OPENAI_BASE_URL"), "https://api.openai.com"),
		}
	}
	return nil
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// serveSynth answers a request from a model, and reports whether it did.
func (p *proxy) serveSynth(w io.Writer, req *http.Request, host string, rec *record) bool {
	if p.synth == nil {
		rec.Status = http.StatusForbidden
		rec.Allowed = false
		rec.Reason = "This host is set to synth and no model key is available."
		writeRawStatus(w, http.StatusForbidden, "text/plain; charset=utf-8",
			"Antifailure could not synthesize a response.\n\n"+
				"  "+req.Method+" https://"+host+req.URL.Path+"\n\n"+
				"This host is set to synth, which asks a model to invent a response. Set\n"+
				"ANTHROPIC_API_KEY or OPENAI_API_KEY, or set the rule to mock and write a\n"+
				"fixture, which is the better answer for anything you intend to rely on.\n")
		return true
	}

	// Whatever is answered from here on was made up by us or by a model, a
	// refusal too. So the workflow that got it proves nothing, and the record has
	// to say so on every way out.
	rec.Synthesized = true
	calls := &p.synthCalls
	if p.parent != nil {
		// The browser spends from the one count its environment has.
		calls = &p.parent.synthCalls
	}
	if calls.Add(1) > synthCallLimit {
		rec.Status = http.StatusBadGateway
		rec.Allowed = false
		rec.Reason = modelcall.LimitReached
		writeRawStatus(w, http.StatusBadGateway, "text/plain; charset=utf-8",
			"Antifailure did not synthesize a response: "+modelcall.LimitReached+".\n")
		return true
	}

	body, _ := io.ReadAll(io.LimitReader(req.Body, synthBodyLimit+1))
	_ = req.Body.Close()
	cut := len(body) > synthBodyLimit
	if cut {
		body = body[:synthBodyLimit]
	}

	// Only the form of the request leaves. The values stay here, as marks.
	prompt, marks := modelcall.Reduce(modelcall.Request{
		Method: req.Method, Rule: rec.Rule, Host: host, Path: req.URL.EscapedPath(), Query: req.URL.RawQuery,
		ContentType: req.Header.Get("Content-Type"), ContentEncoding: req.Header.Get("Content-Encoding"),
		Body: body, Cut: cut,
	}, p.words)
	written, err := modelcall.Send(req.Context(), &http.Client{}, modelcall.Provider{
		Name: p.synth.provider, Key: p.synth.apiKey, Model: p.synth.model, BaseURL: p.synth.baseURL,
	}, prompt)
	if err != nil {
		rec.Status = http.StatusBadGateway
		rec.Allowed = false
		rec.Error = err.Error()
		writeRawStatus(w, http.StatusBadGateway, "text/plain; charset=utf-8",
			"Antifailure could not reach the model to synthesize a response: "+err.Error()+"\n")
		return true
	}

	answer, err := marks.Fill(written, host)
	if err != nil {
		// A model that did not answer with a response is reported rather than
		// guessed at. An empty 200 would let the application carry on with
		// nothing, which is the failure this mode is already closest to.
		answer = modelcall.Answer{Status: http.StatusBadGateway, Type: "application/json",
			Body: []byte(`{"error":{"message":"Antifailure could not read the synthesized response."}}`)}
	}
	rec.Status = answer.Status
	rec.Bytes = int64(len(answer.Body))

	// The header is not decoration. An application that logs its responses can
	// tell afterwards which ones were invented, and a workflow that touched
	// one reports unverified rather than passed. The headers are all ours: a
	// model chooses the status and the body and nothing else.
	// Not checked: a failure here means the client hung up mid response.
	head := "Content-Type: " + answer.Type + "\r\nContent-Length: " + strconv.Itoa(len(answer.Body)) + "\r\n"
	if answer.Status == http.StatusNoContent {
		head = ""
	}
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\n%sX-Antifailure-Synthesized: true\r\nConnection: close\r\n\r\n%s",
		answer.Status, http.StatusText(answer.Status), head, answer.Body)
	return true
}

const (
	// synthBodyLimit is how much of a request's body is read.
	synthBodyLimit = 64 << 10
	// synthCallLimit bounds the calls to the model in one environment. An answer
	// can send the application back with a new address each time, and each round
	// is a call somebody pays for.
	synthCallLimit = 200
)
