package env

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/envcert"
	"github.com/antifailure/antifailure/engine/internal/testutil/workflowmodel"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The whole path at once: a real environment with its sidecar, the engine, the real
// runner and a real browser. Both outside hosts are names nobody owns. One is
// answered by a pack, and the other is refused, so nothing here needs the internet.
func TestARealBrowserFollowsTheRulesOfARealEnvironment(t *testing.T) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	runner := requireRunner(t)
	workflowmodel.Use(t)
	if out, err := exec.Command("docker", "pull", "-q", "busybox:1.36").CombinedOutput(); err != nil {
		t.Skipf("skipped: no Docker daemon could give busybox: %s", out)
	}
	m := steeringManifest()
	m.Name = "browsergate"
	m.Egress = &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{{Host: "pay.example.test", Mode: schema.ModeMock}}}
	o := orchestratorFor(t, t.TempDir(), m)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	rt, err := o.newRuntime(ctx)
	require.NoError(t, err)
	defer func() { _ = rt.Close() }()
	defer func() {
		_, err := rt.Down(context.WithoutCancel(ctx), o.envID)
		require.NoError(t, err)
	}()
	page := func(path, to string) string {
		return `mkdir -p /www/` + path + ` && echo '<h1>Shop</h1><a href="` + to + `">Continue</a>' > /www/` + path + `/index.html && `
	}
	// A mocked host is answered from inside its TLS, so the sidecar needs to be able
	// to answer for it, as it can in every environment af brings up.
	ca, err := envcert.Generate(o.envID, time.Now())
	require.NoError(t, err)
	up, err := rt.Up(ctx, provider.EnvSpec{
		EnvID: o.envID, Egress: m.Egress, CACertPEM: ca.CertPEM, CAKeyPEM: ca.KeyPEM,
		MockPacks: []string{`{"name":"pay","hosts":["pay.example.test"],"routes":[
			{"name":"page","method":"GET","path":"/checkout","status":200,"body":{"receipt":"thank you"}}]}`},
		Services: []provider.ServiceSpec{{Name: "web", Image: "busybox:1.36", Kind: "web", Port: 8080,
			Command: page("pay", "https://pay.example.test/checkout") + page("login", "https://login.shop.corp/authorize") +
				`echo ready > /www/index.html && exec httpd -f -p 8080 -h /www`}},
	})
	require.NoError(t, err)
	base := ""
	for _, s := range up.Services {
		base = s.URL
	}
	require.NotEmpty(t, base)

	job := runnerJob{
		Runner: runner, BaseURL: base, Artifacts: filepath.Join(t.TempDir(), "artifacts"), WorkDir: t.TempDir(), Attempts: 1, Headless: true,
		Workflows: []workflowDoc{
			{Name: "pay", Description: "Continue to the payment page.", Expect: []string{"thank you"}, StartPath: "/pay/", MaxSteps: 3},
			{Name: "sign in", Description: "Continue to the sign in page.", Expect: []string{"Welcome back"}, StartPath: "/login/", MaxSteps: 3},
		},
	}
	report, err := o.driveRunner(ctx, job)
	require.NoError(t, err)
	// Chromium drops what it is doing when any network of the machine changes, and a
	// container starting beside this test is one. That says nothing about the gate.
	for try := 0; try < 5 && strings.Contains(fmt.Sprint(report.Results), "ERR_NETWORK_CHANGED"); try++ {
		report, err = o.driveRunner(ctx, job)
		require.NoError(t, err)
	}
	decisions, err := o.Decisions(ctx, -1)
	require.NoError(t, err)
	for _, d := range decisions {
		t.Logf("%s %s %s%s %s %d %s", d.Mode, d.Method, d.Host, d.Path, d.Via, d.Status, d.Error)
	}
	require.Len(t, report.Results, 2)
	require.Empty(t, o.BrowserUnwatched(), "this runner says that it used the gate")
	require.Empty(t, o.BrowserNotes())
	t.Log(report.Results[0].Steps, report.Results[0].Evidence.Failed)
	require.Equal(t, "pass", report.Results[0].Outcome.Verdict, report.Results[0].Outcome.Detail)
	require.Equal(t, "blocked", report.Results[1].Outcome.Verdict)
	require.Regexp(t, `^The setup has a gap: no egress rule mentions login\.shop\.corp`, report.Results[1].Outcome.Detail)
	require.Contains(t, report.Results[1].Outcome.Detail, "{ host: login.shop.corp, mode: allow }")

	summary := egress.Summarise(decisions)
	require.Positive(t, summary.Mocked)
	require.Positive(t, summary.Refused)
	require.Zero(t, summary.Allowed)
	require.Equal(t, []string{"login.shop.corp"}, summary.BrowserSurprises)
	require.Empty(t, summary.Surprises)
}
