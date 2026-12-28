// The terminal half of the device authorization grant.
//
// Three calls: ask for a pair of codes, show the short one, poll with the long
// one. The server's half is web/apps/api/src/auth/device.ts, and the error
// codes below are RFC 8628's because that is what it answers with.
//
// The polling loop is the only part with any subtlety, and it is all in one
// place: the server can tell a client to slow down, and a client that ignores
// that is a client that gets rate limited and then reports a confusing failure.
package auth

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

	"github.com/antifailure/antifailure/engine/pkg/airgap"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// The RFC 8628 error codes this client acts on. The first two mean keep going;
// everything else means stop, and the distinction is the whole reason the
// server answers with a code rather than a message.
const (
	errAuthorizationPending = "authorization_pending"
	errSlowDown             = "slow_down"
	errAccessDenied         = "access_denied"
	errExpiredToken         = "expired_token"
)

// ErrDeclined is returned when a person said no.
var ErrDeclined = errors.New("the login was declined")

// ErrLoginExpired is returned when nobody approved it in time.
var ErrLoginExpired = errors.New("the login request expired")

// Start is what the terminal shows the person.
type Start struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// Token is what it receives.
type Token struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

// Identity is the answer to `af whoami`.
type Identity struct {
	Login        string   `json:"login"`
	Name         string   `json:"name"`
	Organization string   `json:"organization"`
	Role         string   `json:"role"`
	Scopes       []string `json:"scopes"`
	TokenPrefix  string   `json:"tokenPrefix"`
	ExpiresAt    string   `json:"expiresAt"`
}

// Client talks to one control plane.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// NewClient returns a client with a timeout that is short enough to fail
// rather than hang. A login that appears to do nothing is worse than one that
// says the server did not answer.
func NewClient(baseURL string) *Client {
	client := airgap.Client(airgap.SiteDeviceAuth, 20*time.Second)
	client.CheckRedirect = refuseCleartextRedirect
	return &Client{
		BaseURL: strings.TrimSuffix(baseURL, "/"),
		HTTP:    client,
	}
}

// cleartext reports whether a request to u is treated as crossing a network
// unencrypted.
//
// The same rule the engine's own client applies in controlplane.New: https, or
// plain HTTP to localhost or 127.0.0.1, which is a control plane under
// development whose traffic never leaves this machine. Any other spelling of
// this machine is refused along with every other host, so that the two clients
// cannot disagree about one address.
func cleartext(u *url.URL) bool {
	return u.Scheme != "https" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1"
}

// endpoint is the address of one route on this control plane, and the one
// place a request address is built.
//
// It is refused when it is plain HTTP to anywhere but this machine. Every
// request this client makes carries a credential or is answered with one: the
// device code, the token it is traded for, a provider key on its way up, an
// engine token on its way down. The engine's own client refuses to put a token
// on the wire in the clear, and this one sent whatever address it was given,
// so af login against an http address received its token where anybody on the
// path could read it and then presented it the same way.
//
// Neither message quotes BaseURL as it was given. The address comes from a
// flag or from the environment, and one carrying a user and password would
// print them in the error saying it could not be used.
func (c *Client) endpoint(path string) (string, error) {
	base, err := secret.ParseURL(c.BaseURL)
	if err != nil {
		return "", fmt.Errorf("the control plane address is not a URL: %w", err)
	}
	if cleartext(base) {
		return "", fmt.Errorf(
			"%s is not https, and a credential must not be sent in the clear. "+
				"Use the https address of your control plane, or localhost when it runs on this machine",
			secret.RedactURL(c.BaseURL))
	}
	return c.BaseURL + path, nil
}

// refuseCleartextRedirect is the redirect policy of the client NewClient
// builds.
//
// net/http decides whether the Authorization header follows a redirect by the
// host name alone, whatever the scheme. So a control plane that answered over
// TLS with a Location naming itself over plain HTTP, which is the address a
// server believes it has when the proxy in front of it has dropped the
// forwarded scheme, was presented the same bearer token a second time in the
// clear. A 307 or a 308 repeats the body as well, which is where the device
// code and a provider key travel.
//
// What is refused is the step down: a request that began encrypted, or on this
// machine, is not continued anywhere that is neither. A request that left this
// machine over plain HTTP has already put its credential on the wire, so
// refusing its redirects would protect nothing and they are followed as they
// always were. Whether such a request may be sent at all is not this policy's
// decision. Replacing the policy also drops net/http's own ten hop limit, so
// this states it rather than losing it.
func refuseCleartextRedirect(req *http.Request, via []*http.Request) error {
	if cleartext(req.URL) && !cleartext(via[0].URL) {
		return errors.New("the control plane answered with a redirect to an address that is not https, " +
			"and a credential must not follow it in the clear. Make it redirect to https. If it is " +
			"behind a proxy, check that the proxy passes the original scheme on")
	}
	if len(via) >= 10 {
		return errors.New("stopped after ten redirects. Check the control plane, or the proxy in " +
			"front of it, for a redirect loop")
	}
	return nil
}

// Begin asks for a pair of codes.
func (c *Client) Begin(ctx context.Context, clientLabel string, scopes []string) (Start, error) {
	body := map[string]any{"clientLabel": clientLabel}
	if len(scopes) > 0 {
		body["scopes"] = scopes
	}
	var out Start
	if err := c.post(ctx, "/auth/device/code", "", body, &out); err != nil {
		return Start{}, err
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return Start{}, errors.New("the control plane did not return a login code")
	}
	if out.Interval <= 0 {
		out.Interval = 5
	}
	return out, nil
}

// Poll waits for somebody to approve, and returns the token when they do.
//
// onWait is called before each sleep so a caller can show progress. It is
// allowed to be nil.
func (c *Client) Poll(ctx context.Context, start Start, sleep func(time.Duration), onWait func()) (Token, error) {
	if sleep == nil {
		sleep = func(d time.Duration) { time.Sleep(d) }
	}
	interval := time.Duration(start.Interval) * time.Second
	deadline := time.Now().Add(time.Duration(max(start.ExpiresIn, 60)) * time.Second)

	for {
		if ctx.Err() != nil {
			return Token{}, ctx.Err()
		}
		if time.Now().After(deadline) {
			return Token{}, ErrLoginExpired
		}

		var tok Token
		err := c.post(ctx, "/auth/device/token", "", map[string]any{"device_code": start.DeviceCode}, &tok)
		if err == nil {
			if tok.AccessToken == "" {
				return Token{}, errors.New("the control plane approved the login and returned no token")
			}
			return tok, nil
		}

		var oa *oauthError
		if !errors.As(err, &oa) {
			return Token{}, err
		}
		switch oa.Code {
		case errAuthorizationPending:
			// Keep waiting at the interval we were given.
		case errSlowDown:
			// RFC 8628: add five seconds and keep going. Ignoring this is what
			// turns a working login into a rate limited one, and the failure
			// then reads as the server being broken.
			interval += 5 * time.Second
		case errAccessDenied:
			return Token{}, ErrDeclined
		case errExpiredToken:
			return Token{}, ErrLoginExpired
		default:
			return Token{}, err
		}

		if onWait != nil {
			onWait()
		}
		sleep(interval)
	}
}

// Whoami asks who a token belongs to.
func (c *Client) Whoami(ctx context.Context, token string) (Identity, error) {
	target, err := c.endpoint("/v1/whoami")
	if err != nil {
		return Identity{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("authorization", "Bearer "+token)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("ask %s who this token belongs to: %w", c.shown(""), transportCause(err))
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return Identity{}, ErrNotSignedIn
	}
	if res.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("%s answered %d", c.shown("/v1/whoami"), res.StatusCode)
	}
	var id Identity
	if err := decodeAnswer(res.Body, &id, maxAnswer); err != nil {
		return Identity{}, fmt.Errorf("read the answer from %s: %w", c.shown(""), err)
	}
	return id, nil
}

// Revoke tells the control plane the token is finished with.
//
// Deliberately tolerant: a logout whose network call fails must still remove
// the local copy, so the caller treats an error here as something to report
// rather than something to stop for. A credential left on a laptop because the
// server was unreachable is the worse outcome.
func (c *Client) Revoke(ctx context.Context, token string) error {
	return c.post(ctx, "/v1/logout", token, map[string]any{}, nil)
}

// oauthError carries the RFC 8628 code so Poll can switch on it.
type oauthError struct {
	Code        string
	Description string
	Status      int
}

func (e *oauthError) Error() string {
	if e.Description != "" {
		return e.Description
	}
	return e.Code
}

func (c *Client) post(ctx context.Context, path, bearer string, body any, out any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	target, err := c.endpoint(path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	if bearer != "" {
		req.Header.Set("authorization", "Bearer "+bearer)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("reach %s: %w", c.shown(path), transportCause(err))
	}
	defer res.Body.Close()

	if res.StatusCode >= 400 {
		var payload struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = decodeAnswer(res.Body, &payload, maxAnswer)
		if payload.Error != "" {
			return &oauthError{Code: payload.Error, Description: payload.Description, Status: res.StatusCode}
		}
		return fmt.Errorf("%s answered %d", c.shown(path), res.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := decodeAnswer(res.Body, out, maxAnswer); err != nil {
		return fmt.Errorf("read the answer from %s: %w", c.shown(path), err)
	}
	return nil
}

// shown is the address of one route on this control plane in the form a
// message may print: the address this client was given with the user, the
// password and the query removed, followed by the route.
//
// The address comes from a flag or from the environment, and one carrying a
// password was printed whole by the error saying the control plane did not
// answer. The route is added after the redaction and not before it, because
// the redaction cuts at the last @ it finds, and a token id typed with one in
// it would take the host out of the message.
func (c *Client) shown(path string) string {
	return secret.RedactURL(c.BaseURL) + path
}

// transportCause is why a request failed, without the address net/http quotes
// in front of the reason. That address has a password masked and nothing else,
// so with it left in, the user name and the query that shown removes were
// printed again later in the same sentence.
func transportCause(err error) error {
	var quoted *url.Error
	if errors.As(err, &quoted) {
		return quoted.Err
	}
	return err
}

// maxAnswer bounds an answer that is decoded.
//
// Whatever answers at the address this client was given chooses how long its
// answer is, and nothing bounded what was read of one: an answer that never
// ended was held in memory, all of it, until the request timed out.
//
// The list of engine tokens is the one answer read without it, for the reason
// ListEngineTokens gives. Every other answer is one record, or one per
// provider: an identity, a login code, a token, a stored key, a budget. That
// is a few kilobytes at most, and this is many times it and the same bound the
// engine's own client puts on its answers.
const maxAnswer = 8 << 20

// decodeAnswer decodes one JSON answer, reading at most limit bytes of it.
//
// An answer the limit cuts off is reported as not ending within it, where the
// decoder would say "unexpected EOF" and send a reader looking for a
// connection that dropped. Any other failure is the decoder's own, even when
// the whole allowance was read: an answer that fits and is the wrong shape is
// the wrong shape.
func decodeAnswer(body io.Reader, out any, limit int64) error {
	bounded := &io.LimitedReader{R: body, N: limit}
	err := json.NewDecoder(bounded).Decode(out)
	if bounded.N <= 0 && errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("it does not end within the %d MiB an answer may be. "+
			"Check that the control plane address is the right one", limit>>20)
	}
	return err
}
