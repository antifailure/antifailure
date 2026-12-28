package env

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Two accounts with one name, address or number would be one account.
func TestSecondPersona_SharesNothingThatHasToDiffer(t *testing.T) {
	first := schema.Persona{Name: "ann", Email: "ann@example.test", Role: "member", Phone: "+15550150", SignInPath: "/login", Attributes: map[string]string{"org": "1"}}
	taken := schema.Persona{Name: "x", Email: "second-user@example.test"}
	p := SecondPersona([]schema.Persona{first, taken}, first)
	require.Equal(t, "second-user-2", p.Name)
	require.Equal(t, "second-user-2@example.test", p.Email)
	require.NotEqual(t, first.Phone, p.Phone)
	require.Equal(t, "member", p.Role)
	require.Equal(t, "/login", p.SignInPath)
	require.Empty(t, p.Attributes)
	require.Len(t, first.Attributes, 1)
}

// Accounts at a provider outside are never added, and nothing is opened to find out.
func TestAddAccounts_NeverAtAnOutsideProvider(t *testing.T) {
	for _, a := range []schema.AuthAdapter{schema.AuthClerk, schema.AuthAuth0, schema.AuthWorkOS, schema.AuthSupabaseAPI, schema.AuthSeed} {
		o := &Orchestrator{opts: Options{Manifest: &schema.Manifest{Auth: &schema.Auth{Adapter: a}, Personas: []schema.Persona{{Name: "ann"}}}}}
		owners, second, added, err := o.pickOthers(t.Context(), o.opts.Manifest.Personas[0])
		require.NoError(t, err, a)
		require.Empty(t, second.Name, a)
		require.Empty(t, added, a)
		require.Equal(t, []string{"ann"}, owners)
	}
}

// The second account of the project with the same role comes before one with another.
func TestPickOthers_PrefersTheSameRole(t *testing.T) {
	people := []schema.Persona{{Name: "ann", Role: "member"}, {Name: "boss", Role: "admin"}, {Name: "visitor", Login: schema.LoginNone, Role: "member"}, {Name: "bob", Role: "member"}}
	pick := func(all []schema.Persona) string {
		o := &Orchestrator{opts: Options{Manifest: &schema.Manifest{Auth: &schema.Auth{Adapter: schema.AuthClerk}, Personas: all}}}
		_, second, _, err := o.pickOthers(t.Context(), all[0])
		require.NoError(t, err)
		return second.Name
	}
	require.Equal(t, "bob", pick(people))
	require.Equal(t, "boss", pick(people[:3]))
	require.Empty(t, pick([]schema.Persona{people[0], people[2]}))
}

// What the runner says on its pipe is kept, also when nobody compares the pages. The
// same pipe still takes the pages, and an address is never taken for one.
func TestPagePipe_KeepsTheAddressesAPersonWasShown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipped: a child gets no extra files there")
	}
	said := `{"seen":{"persona":"ann","path":"/api/orders/7","data":true}}
{"seen":{"persona":"ann","path":"/api/orders/7","data":true}}
{"seen":{"persona":"bob","path":"/files/8","data":false}}
{"seen":{"persona":"ann","path":"else.example/9"}}
not json
{"workflow":"pay","path":"/orders"}
`
	tell := func(ctx context.Context, job jobDocument) *seenAddresses {
		seen := &seenAddresses{}
		cmd := exec.Command("sh", "-c", `[ -e /dev/fd/3 ] && printf '%s' "$SAID" >&3 || true`)
		cmd.Env = append(os.Environ(), "SAID="+said)
		job.Gate = &gateDoc{}
		done := pagePipe(ctx, cmd, job, seen)
		require.NoError(t, cmd.Run())
		done()
		require.Equal(t, len(cmd.ExtraFiles) == 1, job.Gate.Seen)
		return seen
	}
	ann := []seenAddress{{Persona: "ann", Path: "/api/orders/7", Data: true}}
	require.Equal(t, ann, tell(t.Context(), jobDocument{UI: &uiDoc{}}).of([]string{"ann"}))
	var visits PageVisits
	require.Equal(t, ann, tell(visits.Record(t.Context()), jobDocument{BaseURL: "http://a", Workflows: []workflowDoc{{Name: "pay"}}}).of([]string{"ann"}))
	require.Len(t, visits.pages, 1)
	require.Equal(t, ann, tell(t.Context(), jobDocument{Others: &othersDoc{}}).of([]string{"ann"}), "the base says what it found, for the change")
	require.Empty(t, tell(t.Context(), jobDocument{}).list, "the control")
	require.Empty(t, (*seenAddresses)(nil).of([]string{"ann"}))
}

// The copies for the comparison and for the page checks tell the same list.
func TestCopiesShareWhatWasSeen(t *testing.T) {
	o := pullRequest(t).orchestrator()
	base, err := o.baselineOrchestrator(t.TempDir(), "gv_1", securityBaselineSuffix)
	require.NoError(t, err)
	side, err := o.interfaceOrchestrator("gv_1")
	require.NoError(t, err)
	require.NotNil(t, o.seen)
	require.Same(t, o.seen, base.seen)
	require.Same(t, o.seen, side.seen)
}

func TestOthersAnswer_ReadsWhatTheRunnerSays(t *testing.T) {
	var a OthersAnswer
	require.NoError(t, json.Unmarshal([]byte(`{"other":"got","why":"little","visitorWhy":"nothing","more":true}`), &a))
	require.Equal(t, OthersAnswer{Other: "got", Why: "little", VisitorWhy: "nothing", More: true}, a)
}
