// Package modelcall is the one way from the engine and the proxy to a model
// provider, and it takes only text that went through a guard.
//
// A Safe can be made here and nowhere else. So a caller cannot forget the guard:
// a prompt that did not pass one does not compile.
package modelcall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Safe is text that may leave for a model provider. instruction is a fixed text of
// ours that a provider is given apart from the rest, and is often empty.
//
// caught says that the guard still found something to hide in it.
type Safe struct {
	text, instruction string
	caught            bool
}

// LimitReached is what the decision log says when an environment has made all the
// calls it may make. The engine looks for it to put it in the report.
const LimitReached = "this environment has reached its limit of calls to the model"

// Provider is where a model is reached.
type Provider struct {
	// Name is anthropic or openai.
	Name    string
	Key     string
	Model   string
	BaseURL string
	// Tokens is how long an answer may be, and Within how long it may take. Zero is
	// what a made up answer gets.
	Tokens int
	Within time.Duration
}

// Refused is a provider that answered with something else than a success.
type Refused struct {
	Status int
	// Body is what it said, which can repeat the key. So it is not in Error.
	Body []byte
}

func (r *Refused) Error() string { return fmt.Sprintf("the model answered %d", r.Status) }

// ErrNoCompletion says that a success held no answer of a model.
var ErrNoCompletion = errors.New("the model's answer could not be read")

const (
	answerTokens = 1024
	answerBytes  = 1 << 20
	answerWithin = 60 * time.Second
)

// Send asks the model and returns its text.
//
// The client is the caller's, because the engine's has to go through the guard
// for air gapped installations and the proxy is the one way out itself. Whatever
// it is, a redirect is refused. Go leaves out Authorization when the host changes
// and keeps a header it does not know, such as x-api-key, and a 307 sends the
// body again. So the key and the prompt would go wherever an answer points.
func Send(ctx context.Context, via *http.Client, to Provider, prompt Safe) (string, error) {
	client := *via
	client.Timeout = answerWithin
	if to.Within > 0 {
		client.Timeout = to.Within
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("the model provider answered with a redirect, and those are not followed")
	}
	if prompt.text == "" {
		return "", errors.New("a prompt that went through no guard is not sent")
	}
	tokens := answerTokens
	if to.Tokens > 0 {
		tokens = to.Tokens
	}
	messages := []map[string]string{{"role": "user", "content": prompt.text}}
	ask := map[string]any{"model": to.Model, "max_tokens": tokens}
	if prompt.instruction != "" {
		if to.Name == "anthropic" {
			ask["system"] = prompt.instruction
		} else {
			messages = append([]map[string]string{{"role": "system", "content": prompt.instruction}}, messages...)
			// Newer models read this one and refuse the older, and some gateways the
			// other way round. An endpoint that reads either gives a bounded answer.
			ask["max_completion_tokens"] = tokens
		}
	}
	ask["messages"] = messages
	body, err := json.Marshal(ask)
	if err != nil {
		return "", err
	}
	path := "/v1/chat/completions"
	if to.Name == "anthropic" {
		path = "/v1/messages"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("the model provider's address cannot be used")
	}
	req.Header.Set("content-type", "application/json")
	if to.Name == "anthropic" {
		req.Header.Set("x-api-key", to.Key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("authorization", "Bearer "+to.Key)
	}

	resp, err := client.Do(req)
	if err != nil {
		// Without the address, which can hold a name and a password.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, answerBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", &Refused{Status: resp.StatusCode, Body: payload}
	}
	var out struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		return "", ErrNoCompletion
	}
	var text strings.Builder
	for _, c := range out.Content {
		text.WriteString(c.Text)
	}
	if to.Name != "anthropic" {
		if len(out.Choices) == 0 {
			return "", ErrNoCompletion
		}
		text.WriteString(out.Choices[0].Message.Content)
	}
	return text.String(), nil
}
