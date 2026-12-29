package review

// The provider client: the one place this package opens a connection, and it
// opens it exactly the way `af model test` does.
//
// It carries the user's own diff to the user's own model provider, with the
// user's own key, and nothing hosted by Antifailure is involved. That is the
// same BYOK trust model the model package already documents: the key stays on
// this machine and the call goes straight to the provider. The diff is the
// user's source, so sending it to the model the user chose is the review they asked
// for. The secrets in it are not, and hide.go takes them out.
//
// The call goes through the air gap guard, like every other outbound client in
// the engine. A guard test walks the source for a raw http.Client and fails the
// build if it finds one, so this builds its client with airgap.Client under a
// named site, and an air gapped installation refuses the call at the dial rather
// than reaching a provider it was sealed away from.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// reviewTimeout is how long one review call may take. A review reads a whole
// diff and writes structured findings, so it is a real completion rather than
// the one token probe, and it is given the room a real completion needs. It is
// still bounded, because a hung provider must not hold the run open.
const reviewTimeout = 120 * time.Second

// reviewMaxTokens bounds the model's answer. A review is a short list of
// concrete defects, not an essay, and a ceiling keeps a runaway response from
// spending the budget on prose the parser would discard anyway.
const reviewMaxTokens = 2048

// ProviderClient posts a review to a model provider through the air gap guard.
//
// It speaks both providers the model package declares. The config decides which, so a user who set one key gets
// that provider with no further choice to make.
type ProviderClient struct {
	cfg  model.Config
	http *http.Client
}

// NewProviderClient builds the client for a resolved model configuration.
//
// The HTTP client is the guarded one, under the code reviewer's own air gap
// site, so a refusal in an air gapped run names the reviewer rather than some
// other outbound path, and the ledger attributes the call correctly.
func NewProviderClient(cfg model.Config) *ProviderClient {
	return &ProviderClient{cfg: cfg, http: airgap.Client(airgap.SiteReviewer, reviewTimeout)}
}

// Complete sends a prompt and returns the model's text, over the one way out that
// the engine has to a model. That takes only text that went through the guard, and
// it follows no redirect.
//
// It returns an error for anything that is not a readable completion: a transport
// failure, a status that is no success, or a body that is not the provider's own
// shape. The collector turns that error into a run note, never a finding, because a
// call that could not complete says nothing about the change. The key is taken out
// of any error text, since a gateway can echo request headers into an error body.
func (c *ProviderClient) Complete(ctx context.Context, prompt modelcall.Safe) (string, error) {
	text, err := modelcall.Send(ctx, c.http, modelcall.Provider{
		Name: c.cfg.Provider.Name, Key: c.cfg.Key.Reveal(), Model: c.cfg.Model,
		BaseURL: strings.TrimRight(c.cfg.BaseURL, "/"), Tokens: reviewMaxTokens, Within: reviewTimeout,
	}, prompt)
	var refused *modelcall.Refused
	switch {
	case errors.As(err, &refused):
		return "", &StatusError{Status: refused.Status, msg: fmt.Sprintf(
			"the model answered %d to the code reviewer: %s",
			refused.Status, c.redact(providerError(refused.Body)))}
	case errors.Is(err, modelcall.ErrNoCompletion) || (err == nil && text == ""):
		return "", fmt.Errorf(
			"the model answered the code reviewer with a body that is not the %s completion shape",
			c.cfg.Provider.Display)
	case err != nil:
		// Send leaves the address out of its errors, because a gateway's can hold a
		// token in front of the host. The address without that is what a reader needs.
		return "", fmt.Errorf("the code reviewer could not reach the model: %s",
			c.redact(fmt.Sprintf("%q: %v", secret.RedactURL(c.cfg.Endpoint()), err)))
	}
	return text, nil
}

// redact removes the key from text on its way into an error, the same guard the
// model probe applies: a message that quotes the key is the one thing an error
// path must never carry.
func (c *ProviderClient) redact(text string) string {
	key := c.cfg.Key.Reveal()
	if key == "" || text == "" {
		return text
	}
	text = strings.ReplaceAll(text, key, "[redacted]")
	if len(key) > 8 {
		text = strings.ReplaceAll(text, key[len(key)-8:], "[redacted]")
	}
	return text
}

// providerError digs the human sentence out of an error body, so a status alone
// is not all a note carries. Both providers nest it under "error"; a bare
// message and a plain string are read too, for the gateways that vary.
func providerError(payload []byte) string {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return "the endpoint returned no body"
	}
	var nested struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(trimmed, &nested); err == nil {
		for _, candidate := range []string{nested.Error.Message, nested.Message} {
			if s := strings.TrimSpace(candidate); s != "" {
				return clip(s, 240)
			}
		}
	}
	if trimmed[0] == '<' {
		return "the endpoint answered with a non-JSON body"
	}
	return clip(string(trimmed), 240)
}
