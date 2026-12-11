package personas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// Minted is a sign in code and link GoTrue made for one user without sending
// them anywhere.
type Minted struct {
	// Code is the one time code, the thing a user types into a "enter the code
	// we emailed you" form. Empty when the project's GoTrue returned none.
	Code string
	// Link is the magic link, which signs the user in when followed. Empty when
	// the link's redirect_to parameter does not match the environment's own
	// address, because following it would leave the environment.
	Link string
	// LinkRefused is true when the branch's auth built a link whose redirect_to
	// points outside the environment (different scheme+host). The link is
	// withheld and the code is still returned when present.
	LinkRefused bool
}

// RateLimited is returned when the branch's auth is limiting sign in codes for
// this address. The RetryAfter field tells the caller how long to wait before
// trying again.
type RateLimited struct {
	RetryAfter time.Duration
}

func (r *RateLimited) Error() string {
	return fmt.Sprintf("the branch's auth is limiting sign in codes for this address, retry in %d seconds", int(r.RetryAfter.Seconds()))
}

// isRateLimitError checks if the response indicates a rate limit condition.
func isRateLimitError(status int, body []byte) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	if status >= 400 && status < 600 {
		var errResp struct {
			ErrorCode string `json:"error_code"`
		}
		if json.Unmarshal(body, &errResp) == nil {
			if errResp.ErrorCode == "over_email_send_rate_limit" || errResp.ErrorCode == "over_request_rate_limit" {
				return true
			}
		}
	}
	return false
}

// parseRetryAfter extracts the retry-after duration from headers and body.
func parseRetryAfter(header string, body []byte) time.Duration {
	// Try Retry-After header first
	if header != "" {
		if secs, err := strconv.Atoi(strings.TrimSpace(header)); err == nil {
			if secs > 0 {
				return clampDuration(time.Duration(secs)*time.Second, 1, 300)
			}
		}
		// Could be HTTP date, but we only care about integer seconds per spec
	}

	// Try to extract from body message
	var errResp struct {
		Msg string `json:"msg"`
	}
	if json.Unmarshal(body, &errResp) == nil {
		re := regexp.MustCompile(`(\d+)\s*seconds?`)
		matches := re.FindStringSubmatch(errResp.Msg)
		if len(matches) >= 2 {
			if secs, err := strconv.Atoi(matches[1]); err == nil {
				if secs > 0 {
					return clampDuration(time.Duration(secs)*time.Second, 1, 300)
				}
			}
		}
	}

	// Default
	return 60 * time.Second
}

func clampDuration(d time.Duration, minSec, maxSec int) time.Duration {
	minD := time.Duration(minSec) * time.Second
	maxD := time.Duration(maxSec) * time.Second
	if d < minD {
		return minD
	}
	if d > maxD {
		return maxD
	}
	return d
}

// validateRedirectTo checks that redirectTo is a non-empty absolute HTTP/HTTPS URL with a host.
func validateRedirectTo(redirectTo string) error {
	if redirectTo == "" {
		return errors.New("a sign in code needs the environment's own address to send the link to")
	}
	u, err := url.Parse(redirectTo)
	if err != nil {
		return errors.New("a sign in code needs the environment's own address to send the link to")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("a sign in code needs the environment's own address to send the link to")
	}
	if u.Host == "" {
		return errors.New("a sign in code needs the environment's own address to send the link to")
	}
	return nil
}

// linkMatchesRedirectTo checks if the action_link's redirect_to query parameter
// matches the expected redirectTo (scheme+host, case-insensitive on host).
func linkMatchesRedirectTo(actionLink, redirectTo string) bool {
	if actionLink == "" {
		return false
	}
	linkURL, err := url.Parse(actionLink)
	if err != nil {
		return false
	}
	redirectToParam := linkURL.Query().Get("redirect_to")
	if redirectToParam == "" {
		return false
	}
	redirectURL, err := url.Parse(redirectToParam)
	if err != nil {
		return false
	}
	expectedURL, err := url.Parse(redirectTo)
	if err != nil {
		return false
	}
	// Compare scheme and host (case-insensitive on host)
	if strings.ToLower(redirectURL.Scheme) != strings.ToLower(expectedURL.Scheme) {
		return false
	}
	if strings.ToLower(redirectURL.Host) != strings.ToLower(expectedURL.Host) {
		return false
	}
	return true
}

// MintSignIn asks a project's GoTrue for a sign in code and link for an
// existing user, through the admin generate_link endpoint, and sends nothing.
//
// A Supabase branch cannot send mail: its mailer is the platform's shared one,
// rate limited and limited to a project team's own addresses, so the "Error
// sending magic link email" the application got in the fifth Posthouse proof is
// what every emailed code sign in meets on a branch, and a persona's code never
// reaches an inbox. generate_link makes the same token the mail would have
// carried and hands it back, authorised by the branch's own service role key.
// Nothing here ever receives production's: the key comes from the branch
// project and the provider refuses production's reference.
//
// The email must belong to a user that exists (a persona does), because
// generate_link of type magiclink creates one otherwise.
//
// The redirectTo parameter must be a non-empty absolute HTTP or HTTPS URL with
// a host. It is sent as the redirect_to field in the request body so the
// branch's auth builds a link that returns to the environment. If the branch's
// auth returns a link whose redirect_to parameter points to a different
// scheme+host, the link is withheld (Link is empty, LinkRefused is true) and
// only the code is returned. If the link is refused and no code is present, an
// error is returned.
func MintSignIn(
	ctx context.Context, client *http.Client, base string, serviceKey secrets.Value, email, redirectTo string,
) (Minted, error) {
	if err := validateRedirectTo(redirectTo); err != nil {
		return Minted{}, err
	}

	if client == nil {
		client = airgap.Client(airgap.SitePersonas, 20*time.Second)
	}
	req, err := jsonRequest(http.MethodPost, strings.TrimRight(base, "/")+"/auth/v1/admin/generate_link",
		map[string]any{"type": "magiclink", "email": email, "redirect_to": redirectTo})
	if err != nil {
		return Minted{}, err
	}
	req = req.WithContext(ctx)
	SupabaseHosted{URL: base}.Authorize(req, serviceKey)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return Minted{}, fmt.Errorf("asking the branch's auth for a sign in code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Minted{}, fmt.Errorf("reading the branch's answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		if isRateLimitError(resp.StatusCode, body) {
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), body)
			return Minted{}, &RateLimited{RetryAfter: retryAfter}
		}
		// The status and nothing of the body: an error body can echo the
		// address or the key's role, and neither belongs in a log.
		return Minted{}, fmt.Errorf("the branch's auth refused to make a sign in code for the persona (HTTP %d)", resp.StatusCode)
	}
	var out struct {
		ActionLink string `json:"action_link"`
		EmailOTP   string `json:"email_otp"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return Minted{}, fmt.Errorf("the branch's auth answered with something that is not JSON: %w", err)
	}
	if out.EmailOTP == "" && out.ActionLink == "" {
		return Minted{}, fmt.Errorf("the branch's auth made neither a code nor a link for the persona")
	}

	linkMatches := linkMatchesRedirectTo(out.ActionLink, redirectTo)
	minted := Minted{
		Code:        out.EmailOTP,
		Link:        out.ActionLink,
		LinkRefused: out.ActionLink != "" && !linkMatches,
	}
	if out.ActionLink != "" && !linkMatches {
		minted.Link = ""
		if minted.Code == "" {
			return Minted{}, fmt.Errorf("the branch's auth made a link that leaves the environment and no code")
		}
	}
	return minted, nil
}
