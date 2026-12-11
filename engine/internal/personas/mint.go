package personas

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	// Link is the magic link, which signs the user in when followed.
	Link string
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
func MintSignIn(
	ctx context.Context, client *http.Client, base string, serviceKey secrets.Value, email string,
) (Minted, error) {
	if client == nil {
		client = airgap.Client(airgap.SitePersonas, 20*time.Second)
	}
	req, err := jsonRequest(http.MethodPost, strings.TrimRight(base, "/")+"/auth/v1/admin/generate_link",
		map[string]any{"type": "magiclink", "email": email})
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
	return Minted{Code: out.EmailOTP, Link: out.ActionLink}, nil
}
