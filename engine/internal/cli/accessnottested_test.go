package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const accessManifestHead = `version: 1
name: shop
services:
  - name: web
    kind: web
    port: 3000
    command: ./serve
`

func parseAccess(t *testing.T, text string) *schema.Manifest {
	t.Helper()
	m, err := manifest.Parse([]byte(text), "antifailure.yaml", t.TempDir())
	require.NoError(t, err, text)
	return m
}

const (
	ownerPersona   = "  - name: owner\n    email: owner@example.test\n    role: admin\n    sign_in_path: /login\n"
	memberPersona  = "  - name: member\n    email: member@example.test\n"
	visitorPersona = "  - name: visitor\n    email: visitor@example.test\n    login: none\n"
)

// Nobody signs in, so there are no users to keep apart and nothing to say.
func TestAProjectWithNoSignInIsNotToldAboutAccessBetweenUsers(t *testing.T) {
	t.Parallel()
	require.Nil(t, accessNotTested(nil))
	require.Nil(t, accessNotTested(parseAccess(t, accessManifestHead)))
	require.Nil(t, accessNotTested(parseAccess(t, accessManifestHead+"personas:\n"+visitorPersona)))
}

// The lines the report prints are pasted into the manifest they were made from.
// It has to be read without an error, and the probe has to be on afterwards.
func TestTheLinesTheReportGivesTurnTheAccessCheckOn(t *testing.T) {
	t.Parallel()
	for name, personas := range map[string]string{
		"two accounts":              ownerPersona + memberPersona,
		"one account":               ownerPersona,
		"one account and a visitor": visitorPersona + ownerPersona,
		"the suggested name is taken": ownerPersona +
			"  - name: second-user\n    email: a@example.test\n    login: none\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			head := accessManifestHead + "personas:\n" + personas
			told := accessNotTested(parseAccess(t, head))
			require.NotNil(t, told)
			require.Equal(t, !strings.HasPrefix(name, "two"), told.Persona != "")

			after := head
			for _, l := range strings.SplitAfter(told.Persona, "\n") {
				if l != "" {
					after += "  " + l
				}
			}
			m := parseAccess(t, after+told.Block)
			require.True(t, env.HasAccessProbes(m))
			require.Equal(t, "owner", m.Security.Access.Objects[0].Owner.Persona)
			require.Nil(t, accessNotTested(m), "the lines were added and the report still asks for them")
		})
	}
}

// An object is named and only one account signs in, so no second user opened it.
func TestOneAccountWithAnObjectIsAskedOnlyForASecondAccount(t *testing.T) {
	t.Parallel()
	first := accessNotTested(parseAccess(t, accessManifestHead+"personas:\n"+ownerPersona))
	told := accessNotTested(parseAccess(t, accessManifestHead+"personas:\n"+ownerPersona+first.Block))
	require.NotNil(t, told)
	require.Empty(t, told.Block)
	require.Contains(t, told.Persona, "second-user")
	require.Contains(t, told.Persona, `sign_in_path: "/login"`)
}

// An owner need not be a persona. One account that opens an object of somebody
// else is one user opening another user's data.
func TestOneAccountThatOpensAnothersObjectIsTested(t *testing.T) {
	t.Parallel()
	head := accessManifestHead + "personas:\n" + ownerPersona
	block := accessNotTested(parseAccess(t, head)).Block
	const mine = `          persona: "owner"`
	require.Contains(t, block, mine)
	for _, other := range []string{`          user: "42"`, `          tenant: "org_b"`, `          role: "admin"`} {
		m := parseAccess(t, head+strings.Replace(block, mine, other, 1))
		require.Nil(t, accessNotTested(m), other)
	}
	// One of two objects is enough.
	_, first, _ := strings.Cut(block, "objects:\n")
	second := strings.NewReplacer("1001", "1002", mine, `          user: "42"`).Replace(first)
	require.Nil(t, accessNotTested(parseAccess(t, head+block+second)))
}

// The second account needs whatever the first one signs in with, and its own
// number, because the inbox routes a text by its number.
func TestTheSecondAccountCanSignInAsTheFirstOneDoes(t *testing.T) {
	t.Parallel()
	head := accessManifestHead + "personas:\n" +
		"  - name: owner\n    email: owner@example.test\n    login: session\n    session_storage: cookie\n" +
		"    phone: \"+15550150\"\n    mfa: true\n    tenant: org_a\n    attributes:\n      plan: secret-plan\n"
	told := accessNotTested(parseAccess(t, head))
	require.Contains(t, told.Persona, `values of its own for "plan".`)
	require.NotContains(t, told.Persona, "secret-plan")
	for _, l := range strings.SplitAfter(told.Persona, "\n") {
		if l != "" {
			head += "  " + l
		}
	}
	m := parseAccess(t, head+told.Block)
	first, second := m.Personas[0], m.Personas[1]
	require.Equal(t, schema.SessionStorageCookie, schema.SessionStorage(second.SessionStorage))
	require.Equal(t, "+15550151", second.Phone)
	require.Equal(t, first.Login, second.Login)
	require.Equal(t, first.MFA, second.MFA)
	require.Equal(t, first.Tenant, second.Tenant)
}

// The page shows the lines the report gives.
func TestTheSecurityPageShowsTheSameLines(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile(filepath.FromSlash("../../../docs/src/content/docs/concepts/security.md"))
	require.NoError(t, err)
	told := accessNotTested(parseAccess(t, accessManifestHead+"personas:\n"+ownerPersona+memberPersona))
	require.Contains(t, string(page), "```yaml\n"+told.Block+"```")
}

func TestTheReportCarriesTheLinesAndStillSaysReady(t *testing.T) {
	t.Parallel()
	run := report.Run{
		Workflows:       []report.Workflow{{Name: "a", Verdict: report.VerdictPass}},
		AccessNotTested: accessNotTested(parseAccess(t, accessManifestHead+"personas:\n"+ownerPersona)),
	}
	above, under, _ := strings.Cut(run.Markdown(), "<details>")
	require.Contains(t, above, "Ready to merge")
	require.Contains(t, above, "access between users was not tested")
	require.Contains(t, under, "- This run did not open one user's data as another user.")
	require.Contains(t, under, "  ```yaml\n  - name: second-user\n    email: second-user@example.test\n")
	require.Contains(t, under, "  ```yaml\n  security:\n    access:\n      objects:\n        - route: /api/orders/{id}\n")

	run.Drafted = true
	require.NotContains(t, run.Markdown(), "canary:", "there is no file to add the lines to")
	require.Contains(t, run.Markdown(), "`af init` writes one")

	run.Stopped = "boom"
	require.NotContains(t, run.Markdown(), "access between users", "the environment never started")
}

// The function that af ci and af test share is the only thing that fills the
// field, so a run without this line says nothing at all.
func TestCIAsksWhetherAccessWasTested(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("checkchange.go")
	require.NoError(t, err)
	require.Regexp(t, `AccessNotTested: +accessNotTested\(m\),`, string(src))
}
