package supabase

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// sinkHost and sinkPort are the values the mail PATCH sends. They are only ever
// sent together with an empty smtp_user, which clears the custom SMTP block, so
// the host and port are not kept by the API.
const (
	sinkHost = "127.0.0.1"
	sinkPort = "1"
)

// AuthConfigResponse is the shape Supabase returns for GET/PATCH /config/auth.
// The SMTP fields are decoded as any so a read-back can be checked for absent,
// JSON null, empty or unexpected values. They are compared in memory only and
// are never retained or printed.
type AuthConfigResponse struct {
	SiteURL            string `json:"site_url"`
	URIAllowList       string `json:"uri_allow_list"`
	SMTPHost           any    `json:"smtp_host"`
	SMTPPort           any    `json:"smtp_port"`
	SMTPUser           any    `json:"smtp_user"`
	SMTPPass           any    `json:"smtp_pass"`
	RateLimitEmailSent any    `json:"rate_limit_email_sent"`
}

// PatchAuthSite configures a branch project's auth site URL and redirect allow list.
// It operates on the BRANCH project's ref, never on the parent.
//
// The mail clear is NOT done here any more. ClearBranchMail does it, and the
// environment orchestrator calls it right after the branch exists and before any
// service starts, so the branch's inherited mail provider is gone before anything
// that could send mail is running. PatchAuthSite calls ClearBranchMail again
// first; a second clear of an already cleared branch is harmless, and it keeps a
// direct caller of PatchAuthSite safe.
//
// Order of guards (fail closed, each refusal sends NO PATCH):
//  1. siteURL must parse as an absolute http/https URL with a non-empty host,
//     no user info, no fragment, no query.
//  2. The mail clear (ClearBranchMail), with its own guards and read back.
//  3. PATCH with site_url and uri_allow_list (strings).
//     Then GET read back and verify site_url (ignoring one trailing slash).
func (c *Client) PatchAuthSite(ctx context.Context, branchID, siteURL string) error {
	// 1. Validate siteURL: absolute http/https, non-empty host, no user info, no fragment, no query.
	u, err := url.Parse(siteURL)
	if err != nil {
		return errors.New("site URL must be a valid absolute URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("site URL must use http or https scheme")
	}
	if u.Host == "" {
		return errors.New("site URL must have a non-empty host")
	}
	if u.User != nil {
		return errors.New("site URL must not contain user info")
	}
	if u.Fragment != "" {
		return errors.New("site URL must not contain a fragment")
	}
	if u.RawQuery != "" {
		return errors.New("site URL must not contain a query string")
	}

	// 2. Clear the mail provider first. The path it returns is the branch's
	// auth config path, so the site PATCH below goes to the same project.
	path, err := c.clearBranchMail(ctx, branchID)
	if err != nil {
		return err
	}

	// 3. PATCH site_url and uri_allow_list.
	var cfg AuthConfigResponse
	allow := strings.TrimRight(siteURL, "/") + "/**"
	siteBody := map[string]any{
		"site_url":       siteURL,
		"uri_allow_list": allow,
	}
	c.say("branch auth: setting the sign in site address (fields %s)", fieldNames(siteBody))
	if err := c.do(ctx, http.MethodPatch, path, siteBody, nil); err != nil {
		return err
	}

	// Read back and verify site_url.
	c.say("branch auth: reading the settings back to check the site address")
	if err := c.do(ctx, http.MethodGet, path, nil, &cfg); err != nil {
		return err
	}
	expected := strings.TrimRight(siteURL, "/")
	actual := strings.TrimRight(cfg.SiteURL, "/")
	if expected != actual {
		return errors.New("the branch's auth did not keep the site URL")
	}

	c.say("branch auth: configured")
	return nil
}

// ClearBranchMail removes the custom SMTP block a branch inherited from its
// parent project, so the branch can no longer send mail through production's
// provider. It is the first half of what PatchAuthSite did, moved out so the
// environment orchestrator can run it before any service starts.
//
// A real Supabase branch inherits the parent project's custom SMTP block (host,
// port, user, password, admin email, sender name). That means the branch CAN send
// real email through production's mail provider, a hosted auth service that
// Antifailure's egress policy does not cover. The clear is a PATCH of the branch's
// /config/auth with ONLY the mail fields, then a GET read back.
//
// Clearing works by sending smtp_user="" (empty string). On the live Supabase
// Management API (tested 2026-12-12) that PATCH answered 200, and afterwards the
// API reported every custom SMTP field absent (smtp_port null) with
// rate_limit_email_sent back at 2. The branch then uses Supabase's built-in
// mailer. Per https://supabase.com/docs/guides/auth/auth-smtp (read 2026-12-11)
// that mailer "will refuse to deliver messages to addresses that are not part of
// the project's team" and is limited to "2 messages per hour". The docs state no
// way to disable auth email entirely, so none is used.
//
// The live API refuses a PATCH that carries rate_limit_email_sent or
// smtp_sender_name while smtp_user is empty (401), so the mail PATCH never sends
// rate_limit_email_sent.
//
// Order of guards (fail closed, each refusal sends NO PATCH):
//  1. branchID must not be the configured project ref or empty.
//  2. GetDetail must return a valid, non-parent ref.
//  3. The branch must exist in the listing, not be the parent, be one this
//     provider created (IsOurs), have the environment prefix (PrefixEnv), and
//     its ProjectRef (when non-empty) must match the detail's ref.
//  4. PATCH the branch project's /config/auth with ONLY the mail fields:
//     smtp_host="127.0.0.1", smtp_port="1" (string), smtp_user="", smtp_pass="".
//     The empty smtp_user clears the custom SMTP block.
//  5. GET read back and verify the cleared state. smtp_host must be absent,
//     JSON null, "" or "127.0.0.1". smtp_port must be absent, JSON null, "" or
//     "1" (string or number), and must be "1" when the host is "127.0.0.1".
//     smtp_user and smtp_pass must be absent, JSON null or "" (any other value,
//     including a non-string, counts as not cleared). Never copy any value into
//     an error or log; messages name the FIELD only.
func (c *Client) ClearBranchMail(ctx context.Context, branchID string) error {
	_, err := c.clearBranchMail(ctx, branchID)
	return err
}

// clearBranchMail is ClearBranchMail, and it also returns the branch's auth
// config path so PatchAuthSite does not have to look the branch up again.
func (c *Client) clearBranchMail(ctx context.Context, branchID string) (string, error) {
	// 1. Refuse if branchID is the configured project ref or empty.
	if branchID == c.ProjectRef || branchID == "" {
		return "", aferrors.Coded(aferrors.AFDB048, "branch", branchID, "project", c.ProjectRef, "action", "change the auth settings of")
	}

	// 2. GetDetail (already refuses a detail whose ref is production's with AFDB048).
	detail, err := c.GetDetail(ctx, branchID)
	if err != nil {
		return "", err
	}
	if !validRef(detail.Ref) || detail.Ref == c.ProjectRef {
		return "", aferrors.Coded(aferrors.AFDB048, "branch", branchID, "project", c.ProjectRef, "action", "change the auth settings of")
	}

	// 3. List branches and find the target row.
	branches, err := c.ListBranches(ctx)
	if err != nil {
		return "", err
	}
	var target Branch
	found := false
	for _, b := range branches {
		if b.ID == branchID {
			target = b
			found = true
			break
		}
	}
	if !found {
		return "", errors.New("branch not found in listing")
	}
	if c.isParent(target) {
		return "", aferrors.Coded(aferrors.AFDB048, "branch", branchID, "project", c.ProjectRef, "action", "change the auth settings of")
	}
	if !target.IsOurs() {
		return "", errors.New("branch is not one this provider made")
	}
	if !strings.HasPrefix(target.Name, PrefixEnv) {
		return "", errors.New("only an environment branch may have its auth configured")
	}
	if target.ProjectRef != "" && target.ProjectRef != detail.Ref {
		return "", errors.New("branch project ref does not match detail ref")
	}

	path := "/projects/" + detail.Ref + "/config/auth"

	// 4. PATCH mail fields only. The empty smtp_user clears the custom SMTP block.
	mailBody := map[string]any{
		"smtp_host": sinkHost,
		"smtp_port": sinkPort,
		"smtp_user": "",
		"smtp_pass": "",
	}
	// The field names in these lines come from the maps the requests send, so
	// the log cannot drift from what is actually sent.
	c.say("branch auth: clearing the mail provider (fields %s)", fieldNames(mailBody))
	if err := c.do(ctx, http.MethodPatch, path, mailBody, nil); err != nil {
		return "", aferrors.Coded(aferrors.AFDB050, "reason", "the mail settings were refused")
	}

	// 5. Read back and verify the cleared state.
	var cfg AuthConfigResponse
	c.say("branch auth: reading the settings back to check the mail provider is cleared")
	if err := c.do(ctx, http.MethodGet, path, nil, &cfg); err != nil {
		return "", aferrors.Coded(aferrors.AFDB050, "reason", "the mail settings could not be read back")
	}
	if err := checkMailCleared(cfg); err != nil {
		return "", err
	}
	return path, nil
}

// fieldNames lists the keys of a request body in sorted order, comma separated.
// Only the names are returned, never the values, so a progress line can say
// which settings a request touches without printing any of them.
func fieldNames(body map[string]any) string {
	names := make([]string, 0, len(body))
	for k := range body {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// checkMailCleared verifies the read-back of the mail PATCH. It returns an
// AFDB050 error naming the field that is not in the cleared state. The values
// themselves never appear in the error.
func checkMailCleared(cfg AuthConfigResponse) error {
	host := cfg.SMTPHost
	hostIsSink := false
	switch h := host.(type) {
	case nil:
		// Absent or JSON null: custom SMTP host cleared.
	case string:
		switch h {
		case "":
		case sinkHost:
			hostIsSink = true
		default:
			return aferrors.Coded(aferrors.AFDB050, "reason", "the host field still held a mail provider")
		}
	default:
		return aferrors.Coded(aferrors.AFDB050, "reason", "the host field still held a mail provider")
	}

	// Port: absent, JSON null or "" is empty; "1" (string or number) is the sink port.
	portIsSink := isSinkPort(cfg.SMTPPort)
	if !portIsSink && !isEmptyScalar(cfg.SMTPPort) {
		return aferrors.Coded(aferrors.AFDB050, "reason", "the port field was not the sink port")
	}
	if hostIsSink && !portIsSink {
		return aferrors.Coded(aferrors.AFDB050, "reason", "the port field was not the sink port")
	}

	if !isEmptyScalar(cfg.SMTPUser) || !isEmptyScalar(cfg.SMTPPass) {
		return aferrors.Coded(aferrors.AFDB050, "reason", "the user or password field was not cleared")
	}
	return nil
}

// isEmptyScalar reports whether a read-back value is absent, JSON null or the
// empty string. Any other value, including a non-string, is not empty.
func isEmptyScalar(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && s == ""
}

// isSinkPort reports whether a read-back port is the sink port "1", sent as a
// string or as a number.
func isSinkPort(v any) bool {
	switch p := v.(type) {
	case string:
		return p == sinkPort
	case float64:
		return p == 1
	}
	return false
}

// ConfigureAuthSite is the optional capability the environment orchestrator
// looks for with a type assertion, as it does for AuthAdmin.
// It calls the client's PatchAuthSite with the branch's ProviderRef.
func (p *Provider) ConfigureAuthSite(ctx context.Context, b provider.Branch, siteURL string) error {
	return p.client.PatchAuthSite(ctx, b.ProviderRef, siteURL)
}

// ClearAuthMail is the optional capability the environment orchestrator calls
// before any service starts. It removes the production mail provider from the
// branch and reads the result back. See ClearBranchMail.
func (p *Provider) ClearAuthMail(ctx context.Context, b provider.Branch) error {
	return p.client.ClearBranchMail(ctx, b.ProviderRef)
}
