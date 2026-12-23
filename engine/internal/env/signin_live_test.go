package env

import (
	"context"
	"encoding/json"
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
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const signInManifest = `version: 1
name: signin
services:
  - name: openid
    path: .
    port: 3000
personas:
  - name: owner
    login: google
    role: administrator
  - name: member
    login: google
    role: member
  - name: staff
    login: oidc
auth:
  url: https://login.acme.test/people
`

// Two applications, one on openid-client and one on Auth.js, in a real environment
// with a real browser. The first runs a second time against a company's issuer. Neither knows that Google is not there: they find it, ask it,
// and check what it signs, with their own code and no setting for a test.
func TestTwoLoginLibrariesSignInWithGoogleAndNoneOfItReachesGoogle(t *testing.T) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	runner := requireRunner(t)
	const image = "antifailure-signin-fixture:test"
	if out, err := exec.Command("docker", "build", "-q", "-t", image, filepath.Join("testdata", "signin")).CombinedOutput(); err != nil {
		if exec.Command("docker", "info").Run() != nil {
			t.Skip("skipped: no Docker daemon")
		}
		t.Fatalf("the two applications could not be built: %s", out)
	}
	m, err := manifest.Parse([]byte(signInManifest), "antifailure.yaml", "")
	require.NoError(t, err)
	o := orchestratorFor(t, t.TempDir(), m)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	rt, err := o.newRuntime(ctx)
	require.NoError(t, err)
	defer func() { _ = rt.Close() }()
	defer func() {
		_, err := rt.Down(context.WithoutCancel(ctx), o.envID)
		require.NoError(t, err)
	}()
	ca, err := envcert.Generate(o.envID, time.Now())
	require.NoError(t, err)
	packs, err := o.mockPacks()
	require.NoError(t, err)
	service := func(name, command string) provider.ServiceSpec {
		return provider.ServiceSpec{Name: name, Image: image, Kind: "web", Port: 3000, Command: command}
	}
	up, err := rt.Up(ctx, provider.EnvSpec{
		EnvID: o.envID, Egress: m.Egress, CACertPEM: ca.CertPEM, CAKeyPEM: ca.KeyPEM, MockPacks: packs,
		Services: []provider.ServiceSpec{
			service("openid", "node openid.mjs"), service("authjs", "node authjs.mjs"),
			service("company", "ISSUER=https://login.acme.test/people PROVIDER=Acme node openid.mjs"),
		},
	})
	require.NoError(t, err)

	for _, s := range up.Services {
		t.Run(s.Name, func(t *testing.T) {
			require.NotEmpty(t, s.URL)
			logs := func() string {
				out, err := exec.CommandContext(ctx, "docker", "logs", "af-svc-"+o.envID+"-"+s.Name).CombinedOutput()
				require.NoError(t, err)
				return string(out)
			}
			defer func() {
				if t.Failed() {
					t.Log(logs())
				}
			}()
			workflows := []workflowDoc{
				{Name: "owner", Persona: "owner", Description: "See the role.", Expect: []string{"Your role is administrator"}, StartPath: "/", MaxSteps: 2},
				{Name: "member", Persona: "member", Description: "See the role.", Expect: []string{"Your role is member"}, StartPath: "/", MaxSteps: 2},
			}
			if s.Name == "company" {
				workflows = []workflowDoc{{Name: "staff", Persona: "staff", Description: "See the role.", Expect: []string{"Your role is colleague"}, StartPath: "/", MaxSteps: 2}}
			}
			job := runnerJob{
				Runner: runner, BaseURL: s.URL, Artifacts: filepath.Join(t.TempDir(), "artifacts"), WorkDir: t.TempDir(), Attempts: 1, Headless: true,
				Personas: o.personaDocs(nil), Workflows: workflows,
			}
			report, err := o.driveRunner(ctx, job)
			require.NoError(t, err)
			for try := 0; try < 5 && strings.Contains(fmt.Sprint(report.Results), "ERR_NETWORK_CHANGED"); try++ {
				report, err = o.driveRunner(ctx, job)
				require.NoError(t, err)
			}
			require.Len(t, report.Results, len(workflows))
			for _, r := range report.Results {
				t.Log(r.Steps)
				require.Equal(t, "pass", r.Outcome.Verdict, "%s: %s", r.Outcome.Detail, r.Steps)
			}
			if s.Name == "company" {
				return
			}

			attacks := attack(ctx, t, "af-svc-"+o.envID+"-"+s.Name)
			require.Equal(t, came{As: "owner@example.test", Role: "administrator"}, attacks["owner"].who())
			require.Equal(t, came{As: "member@example.test", Role: "member"}, attacks["member"].who())
			require.Equal(t, "owner@example.test", attacks["right audience"].As)
			refused := []string{"wrong state", "used code", "wrong audience"}
			if s.Name == "openid" {
				// Auth.js trusts the connection the token came over and does not read its
				// signature, for the real Google as for this one.
				refused = append(refused, "broken signature")
			}
			for _, name := range refused {
				require.Empty(t, attacks[name].Error, name)
				require.Empty(t, attacks[name].As, "%s has to be refused by the application", name)
			}
			t.Logf("%+v", attacks)
			why := attacks["wrong audience"].Said + logs()
			require.Contains(t, why, `"aud"`, "it has to be refused for its audience and for nothing else")
		})
	}

	decisions, err := o.Decisions(ctx, -1)
	require.NoError(t, err)
	said := map[string]int{}
	for _, d := range decisions {
		if d.Host == "" || d.Via == "internal" {
			continue
		}
		said[fmt.Sprintf("%s %s %s%s | %s | browser=%v", d.Mode, d.Method, d.Host, d.Path, d.Fixture, d.Browser)]++
		require.False(t, d.Allowed, "%s%s was let out", d.Host, d.Path)
		require.NotEqual(t, "allow", d.Mode)
	}
	for line, n := range said {
		t.Log(n, line)
	}
	summary := egress.Summarise(decisions)
	require.Zero(t, summary.Allowed)
	require.Positive(t, summary.Mocked)
	var fixtures []string
	for line := range said {
		fixtures = append(fixtures, line)
	}
	all := strings.Join(fixtures, "\n")
	require.Contains(t, all, "refused: The code was used before.")
	require.Contains(t, all, "accounts.google.com/o/oauth2/v2/auth | google authorize | browser=true")
	require.Contains(t, all, "oauth2.googleapis.com/token | google token | browser=false")
	require.Contains(t, all, "login.acme.test/people/oauth/token | oidc token | browser=false")
}

type came struct{ As, Role string }

// tried is what one way of signing in led to.
type tried struct{ As, Role, Said, Error string }

func (a tried) who() came { return came{a.As, a.Role} }

func attack(ctx context.Context, t *testing.T, container string) map[string]tried {
	t.Helper()
	out, err := exec.CommandContext(ctx, "docker", "exec", container, "node", "attack.mjs").Output()
	require.NoError(t, err, "%s", out)
	var got map[string]tried
	require.NoError(t, json.Unmarshal(out, &got), "%s", out)
	return got
}
