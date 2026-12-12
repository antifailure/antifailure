package supabase

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// authProgressLines collects what the client reports while it configures a
// branch. It is safe for concurrent use, though the auth path is sequential.
type authProgressLines struct {
	mu    sync.Mutex
	lines []string
}

func (a *authProgressLines) add(line string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines = append(a.lines, line)
}

func (a *authProgressLines) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.lines...)
}

// The four lines a normal branch auth run reports, in the order the requests
// are sent. The field names are sorted because they come from the request maps.
var authProgressHappy = []string{
	"branch auth: clearing the mail provider (fields smtp_host, smtp_pass, smtp_port, smtp_user)",
	"branch auth: reading the settings back to check the mail provider is cleared",
	"branch auth: setting the sign in site address (fields site_url, uri_allow_list)",
	"branch auth: reading the settings back to check the site address",
	"branch auth: configured",
}

func TestPatchAuthSite_ProgressLinesInOrderOnNormalRun(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction("main"), authCfgEnvBranch(PrefixEnv+"x"))
	var got authProgressLines
	p.ReportProgressTo(got.add)

	require.NoError(t, p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000"))

	require.Equal(t, authProgressHappy, got.all())
}

func TestPatchAuthSite_ProgressNeverCarriesValues(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction("main"), authCfgEnvBranch(PrefixEnv+"x"))
	var got authProgressLines
	p.ReportProgressTo(got.add)
	p.client.Key = secrets.New("sbp-sentinel-token-4242")

	const sentinelHost = "sentinel-site.example"
	siteURL := "https://" + sentinelHost + "/callback"
	require.NoError(t, p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, siteURL))

	lines := got.all()
	require.NotEmpty(t, lines)
	forbidden := []string{
		sentinelHost,
		siteURL,
		authCfgEnvBranchID,
		authCfgEnvBranchRef,
		"sbp-sentinel-token-4242",
		"CANARY-SMTP-USER",
		"CANARY-SMTP-PASS",
		"smtp.prod-mail.example.test",
		"https://",
	}
	for _, line := range lines {
		for _, s := range forbidden {
			require.NotContains(t, line, s, "a progress line must never carry a value, URL, id or key")
		}
	}
}

func TestPatchAuthSite_NilProgressIsSilentAndWorks(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction("main"), authCfgEnvBranch(PrefixEnv+"x"))
	p.client.progress = nil

	require.NotPanics(t, func() {
		require.NoError(t, p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000"))
	})
}

func TestPatchAuthSite_MailPatchRefusedLogsOnlyTheFirstLine(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction("main"), authCfgEnvBranch(PrefixEnv+"x"))
	f.failPatchWithKey = "smtp_host"
	var got authProgressLines
	p.ReportProgressTo(got.add)

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	require.Equal(t, authProgressHappy[:1], got.all())
}
