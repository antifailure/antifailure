package supabase

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// AuthConfigResponse is the shape Supabase returns for GET/PATCH /config/auth.
type AuthConfigResponse struct {
	SiteURL      string `json:"site_url"`
	URIAllowList string `json:"uri_allow_list"`
}

// PatchAuthSite configures a branch project's auth site URL and redirect allow list.
// It operates on the BRANCH project's ref, never on the parent.
//
// Order of guards (fail closed, each refusal sends NO PATCH):
//  1. siteURL must parse as an absolute http/https URL with a non-empty host,
//     no user info, no fragment, no query.
//  2. branchID must not be the configured project ref or empty.
//  3. GetDetail must return a valid, non-parent ref.
//  4. The branch must exist in the listing, not be the parent, be one this
//     provider created (IsOurs), have the environment prefix (PrefixEnv), and
//     its ProjectRef (when non-empty) must match the detail's ref.
//  5. PATCH the branch project's /config/auth with site_url and uri_allow_list.
//  6. Read back and verify the site_url was kept (ignoring one trailing slash).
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

	// 2. Refuse if branchID is the configured project ref or empty.
	if branchID == c.ProjectRef || branchID == "" {
		return aferrors.Coded(aferrors.AFDB048, "branch", branchID, "project", c.ProjectRef, "action", "change the auth settings of")
	}

	// 3. GetDetail (already refuses a detail whose ref is production's with AFDB048).
	detail, err := c.GetDetail(ctx, branchID)
	if err != nil {
		return err
	}
	if !validRef(detail.Ref) || detail.Ref == c.ProjectRef {
		return aferrors.Coded(aferrors.AFDB048, "branch", branchID, "project", c.ProjectRef, "action", "change the auth settings of")
	}

	// 4. List branches and find the target row.
	branches, err := c.ListBranches(ctx)
	if err != nil {
		return err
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
		return errors.New("branch not found in listing")
	}
	if c.isParent(target) {
		return aferrors.Coded(aferrors.AFDB048, "branch", branchID, "project", c.ProjectRef, "action", "change the auth settings of")
	}
	if !target.IsOurs() {
		return errors.New("branch is not one this provider made")
	}
	if !strings.HasPrefix(target.Name, PrefixEnv) {
		return errors.New("only an environment branch may have its auth configured")
	}
	if target.ProjectRef != "" && target.ProjectRef != detail.Ref {
		return errors.New("branch project ref does not match detail ref")
	}

	// 5. PATCH the branch project's auth config.
	// uri_allow_list is siteURL without trailing slash plus "/**"
	allow := strings.TrimRight(siteURL, "/") + "/**"
	body := map[string]string{
		"site_url":       siteURL,
		"uri_allow_list": allow,
	}
	path := "/projects/" + detail.Ref + "/config/auth"
	if err := c.do(ctx, http.MethodPatch, path, body, nil); err != nil {
		return err
	}

	// 6. Read back and verify.
	var cfg AuthConfigResponse
	if err := c.do(ctx, http.MethodGet, path, nil, &cfg); err != nil {
		return err
	}
	// Compare site_url ignoring one trailing slash.
	expected := strings.TrimRight(siteURL, "/")
	actual := strings.TrimRight(cfg.SiteURL, "/")
	if expected != actual {
		return errors.New("the branch's auth did not keep the site URL")
	}

	return nil
}

// ConfigureAuthSite is the optional capability the environment orchestrator
// looks for with a type assertion, as it does for AuthAdmin.
// It calls the client's PatchAuthSite with the branch's ProviderRef.
func (p *Provider) ConfigureAuthSite(ctx context.Context, b provider.Branch, siteURL string) error {
	return p.client.PatchAuthSite(ctx, b.ProviderRef, siteURL)
}
