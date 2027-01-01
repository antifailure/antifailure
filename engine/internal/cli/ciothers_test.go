package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/authz"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

var member = schema.Persona{Name: "ann", Email: "ann@example.test", Role: "member"}

// opened is one kind of address with what the second user and a visitor got.
func opened(other, visitor string) *env.OthersReport {
	second := member
	second.Name = "second-user"
	return &env.OthersReport{First: member, Second: second, Owners: []string{"ann"},
		Asked: []env.OthersAnswer{{Owner: "ann", Kind: "/orders/:id", Digest: "1", Other: other, Visitor: visitor}}}
}

func authzPolicy() report.Policy {
	reg := security.NewRegistry()
	reg.Register(authz.New())
	return resolveSecurityPolicy(report.Configure(nil), reg)
}

// record is one more address of the kind that opened has, with its own answers.
func record(r *env.OthersReport, digest, other, visitor string) *env.OthersReport {
	r.Asked = append(r.Asked, env.OthersAnswer{Owner: "ann", Kind: "/orders/:id", Digest: digest, Other: other, Visitor: visitor})
	return r
}

// why gives every answer a reason.
func why(r *env.OthersReport, word string) *env.OthersReport {
	for i := range r.Asked {
		r.Asked[i].Why = word
	}
	return r
}

// crowded says that each kind had more addresses than were asked for.
func crowded(r *env.OthersReport) *env.OthersReport {
	for i := range r.Asked {
		r.Asked[i].More = true
	}
	return r
}

// left says that there was no time for this many kinds.
func left(r *env.OthersReport, n int) *env.OthersReport {
	r.Left = n
	return r
}

// Each kind is counted once, with the reason it has no clear answer.
func TestCompareOthers_SaysWhyThereWasNoClearAnswer(t *testing.T) {
	kinds := func(whys ...string) *env.OthersReport {
		out := opened("refused", "refused")
		for i, w := range whys {
			kind := fmt.Sprintf("/k%d/:id", i)
			out.Asked = append(out.Asked, env.OthersAnswer{Owner: "ann", Kind: kind, Digest: kind, Other: "unclear", Why: w})
		}
		return out
	}
	said := func(base, now *env.OthersReport) string {
		return compareOthers(base, now, authzPolicy(), nil).unclear()
	}
	base := kinds("nothing", "nothing", "error", "mixed")
	base.Asked = append(base.Asked, env.OthersAnswer{Owner: "ann", Kind: "/gone/:id", Digest: "x", Other: "refused"})
	require.Equal(t, " For 5 of 6 kinds of address we could not tell. 2 had no text that belongs only to the first user. 1 gave no usable answer. "+
		"1 showed only a part, or changed from one time to the next. 1 could not be opened by the first user on both versions.",
		said(base, kinds("nothing", "nothing", "", "mixed")))
	require.Equal(t, " For 1 of 2 kinds of address we could not tell. 1 refused the second user in the same way where there is no record, so they may need a workspace or a role first.",
		said(kinds("wall"), kinds("wall")))
	// One side ran out of time, so nobody knows whether the first user could open it there.
	const late = " For 1 of 2 kinds of address we could not tell. 1 could not be asked for on both versions, because the time ran out."
	require.Equal(t, late, said(left(kinds(), 1), kinds("nothing")))
	require.Equal(t, late, said(kinds("nothing"), left(kinds(), 1)))
	require.Empty(t, said(kinds(), kinds()))
}

func TestCompareOthers(t *testing.T) {
	const got, refused, unclear = "got", "refused", "unclear"
	none := func() *env.OthersReport { return &env.OthersReport{Owners: []string{"ann"}} }
	const idor, everyone = authz.RuleIDOR, authz.RuleUnauthenticatedAccess
	// visitorWhy gives every answer for the visitor a reason.
	visitorWhy := func(r *env.OthersReport, word string) *env.OthersReport {
		for i := range r.Asked {
			r.Asked[i].VisitorWhy = word
		}
		return r
	}
	for name, c := range map[string]struct {
		base, now   *env.OthersReport
		uneven      string
		rule, level string
		says        string
		clear       int
		old, new    bool
	}{
		"nothing opened":                           {base: opened(refused, refused), now: opened(refused, refused), clear: 1},
		"opened for another user":                  {base: opened(refused, refused), now: opened(got, refused), rule: idor, level: "fail", says: "refused this", clear: 1},
		"opened for everybody":                     {base: opened(refused, refused), now: opened(got, got), rule: everyone, level: "fail", says: "everybody", clear: 1},
		"users had it before":                      {base: opened(got, refused), now: opened(got, got), rule: everyone, level: "fail", says: "everybody", clear: 1},
		"shown on both":                            {base: opened(got, refused), now: opened(got, refused), clear: 1, old: true},
		"public before and after":                  {base: opened(got, got), now: opened(got, got), clear: 1},
		"unclear on the base":                      {base: visitorWhy(why(opened(unclear, unclear), "mixed"), "mixed"), now: opened(got, got), rule: everyone, level: "warn", says: "did not clearly refuse"},
		"no own text on the base":                  {base: why(opened(unclear, refused), "nothing"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"unclear on the change":                    {base: opened(refused, refused), now: opened(unclear, unclear)},
		"a new address":                            {base: none(), now: opened(got, refused), rule: idor, level: "warn", says: "was not asked for this address"},
		"a new address for all":                    {base: none(), now: opened(got, got), new: true},
		"the base could ask nothing":               {base: &env.OthersReport{Missing: "It could not be done."}, now: opened(got, refused), new: true},
		"no time for it on the base":               {base: left(none(), 1), now: opened(got, refused), new: true},
		"an empty page before":                     {base: why(opened(unclear, refused), "nothing"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"an empty page for all before":             {base: visitorWhy(why(opened(unclear, unclear), "nothing"), "nothing"), now: opened(got, got), new: true},
		"an empty page, now for all":               {base: why(opened(unclear, refused), "nothing"), now: opened(got, got), rule: everyone, level: "fail", says: "everybody"},
		"two services, one path":                   {base: record(opened(got, refused), "1", refused, refused), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"another record, private before":           {base: opened(refused, refused), now: record(none(), "2", got, refused), rule: idor, level: "warn", says: "was not asked for this address"},
		"another record, unclear before":           {base: opened(unclear, refused), now: record(none(), "2", got, refused), new: true},
		"another record for all, private before":   {base: record(opened(refused, refused), "3", refused, refused), now: record(none(), "2", got, got), rule: everyone, level: "warn", says: "refused every other one of its kind"},
		"another record for all, unclear before":   {base: record(opened(refused, refused), "3", refused, unclear), now: record(none(), "2", got, got), new: true},
		"another record for all, unclear, refused": {base: record(opened(refused, unclear), "3", refused, refused), now: record(none(), "2", got, got), new: true},
		"another record for all, one was public":   {base: record(opened(refused, refused), "3", got, got), now: record(none(), "2", got, got)},
		"another record for all, shared by users":  {base: opened(got, refused), now: record(none(), "2", got, got), rule: everyone, level: "warn", says: "refused every other one of its kind"},
		"private before, and no time for this one": {base: left(opened(refused, refused), 1), now: record(none(), "2", got, refused), rule: idor, level: "warn", says: "was not asked for this address"},
		"one opened for all, one only here":        {base: opened(refused, refused), now: record(opened(got, got), "2", got, got), rule: everyone, level: "fail", says: "refused this", clear: 1},
		"another record of many":                   {base: crowded(opened(refused, refused)), now: record(none(), "2", got, refused), new: true},
		"another record of many on the change":     {base: opened(refused, refused), now: crowded(record(none(), "2", got, refused)), new: true},
		"another record of many for all":           {base: crowded(opened(refused, refused)), now: record(none(), "2", got, got), new: true},
		"the same record of many":                  {base: crowded(opened(refused, refused)), now: crowded(opened(got, refused)), rule: idor, level: "fail", says: "refused this", clear: 1},
		"another record of many, one was shared":   {base: crowded(opened(got, refused)), now: record(none(), "2", got, refused)},
		"only one text":                            {base: opened(refused, refused), now: why(opened(got, refused), "little"), rule: idor, level: "warn", says: "Only one text came back", clear: 1},
		"only one text for all":                    {base: opened(refused, refused), now: visitorWhy(opened(got, got), "little"), rule: everyone, level: "warn", says: "Only one text came back", clear: 1},
		"one text for users, all of it for others": {base: opened(refused, refused), now: why(opened(got, got), "little"), rule: everyone, level: "fail", says: "refused this", clear: 1},
		"a refusal that says nothing before":       {base: why(opened(unclear, refused), "wall"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"no second record":                         {base: opened(refused, refused), now: why(opened(got, refused), "alone"), rule: idor, level: "warn", says: "There was no second record to compare with", clear: 1},
		"a sentence before, all of it now":         {base: why(opened(got, refused), "little"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"no second record before, all of it now":   {base: why(opened(got, refused), "alone"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"a sentence before, all of it for all":     {base: visitorWhy(why(opened(got, got), "alone"), "alone"), now: opened(got, got), rule: everyone, level: "warn", says: "did not clearly refuse"},
		"a sentence for all, all of it for users":  {base: visitorWhy(why(opened(got, got), "alone"), "alone"), now: visitorWhy(opened(got, got), "alone"), rule: idor, level: "warn", says: "did not clearly refuse"},
		"a sentence for users, now for all":        {base: why(opened(got, refused), "alone"), now: opened(got, got), rule: everyone, level: "fail", says: "refused this", clear: 1},
		"a sentence for users, public before":      {base: why(opened(got, got), "alone"), now: opened(got, got), clear: 1},
		"a sentence on both":                       {base: why(opened(got, refused), "alone"), now: why(opened(got, refused), "alone"), clear: 1, old: true},
		"all of it before, a sentence now":         {base: opened(got, refused), now: why(opened(got, refused), "alone"), clear: 1, old: true},
		"a sentence before, another is clear":      {base: record(why(opened(got, refused), "alone"), "2", refused, refused), now: record(opened(got, refused), "2", refused, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"another record, public before":            {base: opened(got, got), now: record(none(), "2", got, got)},
		"another record, shared before":            {base: opened(got, refused), now: record(none(), "2", got, refused)},
		"a shared and a private record":            {base: record(opened(got, refused), "2", refused, refused), now: record(none(), "3", got, refused)},
		// A record can be in another state on the two copies, as a published draft is.
		"the second record opened, the first was shared": {base: record(opened(got, refused), "2", refused, refused), now: record(opened(got, refused), "2", got, refused),
			rule: idor, level: "warn", says: "did not clearly refuse every address of this kind", clear: 1, old: true},
		"opened for all, another was public": {base: record(opened(refused, refused), "2", got, got), now: record(opened(got, got), "2", got, got),
			rule: everyone, level: "warn", says: "did not clearly refuse every address of this kind", clear: 1},
		"opened, another was unclear": {base: record(opened(refused, refused), "2", unclear, refused), now: record(opened(got, refused), "2", got, refused),
			rule: idor, level: "warn", says: "did not clearly refuse every address of this kind", clear: 1},
		"all of them opened": {base: record(opened(refused, refused), "2", refused, refused), now: record(opened(got, refused), "2", got, refused),
			rule: idor, level: "fail", says: "refused this", clear: 1},
		"one opened, one only here": {base: opened(refused, refused), now: record(opened(got, refused), "2", got, refused),
			rule: idor, level: "fail", says: "refused this", clear: 1},
		"the owner's workflow differs":    {uneven: "ann", base: opened(refused, refused), now: opened(got, refused), rule: idor, level: "warn", says: "A workflow of one of the two users", clear: 1},
		"the second user's differs":       {uneven: "second-user", base: opened(refused, refused), now: opened(got, refused), rule: idor, level: "warn", says: "A workflow of one of the two users", clear: 1},
		"the same, opened for all":        {uneven: "ann", base: opened(refused, refused), now: opened(got, got), rule: everyone, level: "warn", says: "A workflow of one of the two users", clear: 1},
		"somebody else's differs":         {uneven: "carl", base: opened(refused, refused), now: opened(got, refused), rule: idor, level: "fail", says: "refused this", clear: 1},
		"the base answered with an error": {base: why(opened(unclear, refused), "error"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
		"an error for the visitor":        {base: visitorWhy(opened(refused, unclear), "error"), now: opened(got, got), rule: everyone, level: "warn", says: "did not clearly refuse", clear: 1},
		"not let in before":               {base: why(opened(unclear, refused), "out"), now: opened(got, refused), rule: idor, level: "warn", says: "did not clearly refuse"},
	} {
		t.Run(name, func(t *testing.T) {
			both := compareOthers(c.base, c.now, authzPolicy(), map[string]bool{c.uneven: true})
			found := both.found
			require.Equal(t, c.clear, both.clear)
			require.Len(t, both.why, 1-c.clear, "a kind has a clear answer or a reason")
			require.Equal(t, c.old, len(both.old) == 1)
			require.Equal(t, c.new, len(both.new) == 1)
			if c.rule == "" {
				require.Empty(t, found)
				return
			}
			require.Len(t, found, 1)
			require.Equal(t, c.rule, found[0].Rule)
			require.Equal(t, report.Level(c.level), found[0].Level)
			require.Contains(t, found[0].Detail, c.says)
			require.Contains(t, found[0].Detail, "/orders/:id")
			if c.clear == 0 && c.level == "warn" {
				require.Contains(t, both.unclear(), "only on this change", "the count does not swallow it")
			}
			if c.level == "fail" {
				require.Contains(t, found[0].Fix, c.rule+": warn", "how to accept it is said")
			}
		})
	}
}

// One order is open to everybody and another one to other users. Both are said.
func TestCompareOthers_BothPeopleAreNamed(t *testing.T) {
	c := compareOthers(record(opened("refused", "refused"), "2", "refused", "refused"), record(opened("got", "got"), "2", "got", "refused"), authzPolicy(), nil)
	require.Len(t, c.found, 2)
	require.Equal(t, authz.RuleUnauthenticatedAccess, c.found[0].Rule)
	require.Equal(t, authz.RuleIDOR, c.found[1].Rule)
	require.Equal(t, report.LevelFail, c.found[1].Level)
	require.Equal(t, 1, c.clear)
	require.Empty(t, c.why)
}

// Another role can be meant to see more. Somebody with the same role is not, and
// somebody who is not signed in has no role.
func TestCompareOthers_AnotherRoleIsOnlyAWarning(t *testing.T) {
	for role, level := range map[string]report.Level{"admin": report.LevelWarn, "guest": report.LevelWarn, "member": report.LevelFail} {
		now := opened("got", "refused")
		now.Second.Role = role
		found := compareOthers(opened("refused", "refused"), now, authzPolicy(), nil).found
		require.Equal(t, level, found[0].Level, role)
		require.Contains(t, found[0].Detail, role, "the role is named")
	}
	now := opened("got", "got")
	now.Second.Role = "admin"
	found := compareOthers(opened("refused", "refused"), now, authzPolicy(), nil).found
	require.Equal(t, report.LevelFail, found[0].Level)
}

func TestCompareOthers_AnotherTenantHasItsOwnRule(t *testing.T) {
	now := opened("got", "refused")
	now.First.Tenant, now.Second.Tenant = "a", "b"
	found := compareOthers(opened("refused", "refused"), now, authzPolicy(), nil).found
	require.Equal(t, authz.RuleCrossTenant, found[0].Rule)
}

// Names in an address can be cut short on one side only. The addresses are still of one kind.
func TestCompareOthers_GoesByTheGroup(t *testing.T) {
	base := record(opened("refused", "refused"), "2", "got", "refused")
	now := opened("got", "refused")
	base.Asked[0].Kind, base.Asked[1].Kind = "/o.../:id", "/o.../:id"
	base.Asked[0].Group, base.Asked[1].Group, now.Asked[0].Group = "x", "x", "x"
	c := compareOthers(base, now, authzPolicy(), nil)
	require.Equal(t, report.LevelWarn, c.found[0].Level)
	require.Equal(t, "/o.../:id", c.found[0].Where)
	require.Equal(t, 1, c.clear)
	require.Empty(t, c.why)

	// Two kinds that look alike when they are cut short stay two.
	base.Asked[1].Group = "y"
	c = compareOthers(base, now, authzPolicy(), nil)
	require.Equal(t, report.LevelFail, c.found[0].Level)
	require.Len(t, c.why, 1)
}

func TestCompareOthers_NamesEachNewKind(t *testing.T) {
	now := record(opened("got", "refused"), "2", "got", "refused")
	now.Asked = append(now.Asked, env.OthersAnswer{Owner: "ann", Kind: "/files/:id", Digest: "3", Other: "got", Visitor: "refused"})
	found := compareOthers(&env.OthersReport{}, now, authzPolicy(), nil).found
	require.Len(t, found, 1)
	require.Equal(t, 2, found[0].Count)
	require.Contains(t, found[0].Detail, "The base branch was not asked for this address. This change shows")
	require.Contains(t, found[0].Detail, "/orders/:id, /files/:id")
}

func TestCompareOthers_AnotherKindSaysNothingAboutThisOne(t *testing.T) {
	now := &env.OthersReport{Asked: []env.OthersAnswer{{Owner: "ann", Kind: "/files/:id", Digest: "3", Other: "got", Visitor: "got"}}}
	c := compareOthers(opened("refused", "refused"), now, authzPolicy(), nil)
	require.Empty(t, c.found, "it can be a new public page")
	require.Equal(t, []string{"/files/:id"}, c.new)
}

func TestEndedDifferently(t *testing.T) {
	flow := func(name, verdict string) env.WorkflowResult {
		w := env.WorkflowResult{Workflow: name}
		w.Outcome.Verdict = verdict
		return w
	}
	list := func(all ...env.WorkflowResult) []env.WorkflowResult { return all }
	pay, broken := flow("pay", report.VerdictPass), flow("pay", report.VerdictFail)
	m := &schema.Manifest{Personas: []schema.Persona{{Name: "ann"}, {Name: "bob"}, {Name: "carl"}}, Workflows: []schema.Workflow{{Name: "pay", Persona: "bob"}}}
	bob := map[string]bool{"bob": true}
	require.Empty(t, endedDifferently(m, list(pay), list(pay)))
	require.Empty(t, endedDifferently(m, list(broken), list(broken)))
	require.Equal(t, bob, endedDifferently(m, list(broken), list(pay)))
	require.Equal(t, bob, endedDifferently(m, list(pay), list(broken)), "in either direction")
	require.Equal(t, bob, endedDifferently(m, nil, list(pay)), "the base did not run it")
	require.Empty(t, endedDifferently(m, list(broken, pay), list(pay, broken)), "two people did it, in another order")
	require.Empty(t, endedDifferently(m, list(pay), list(pay, flow("in a terminal", report.VerdictPass))), "nobody signs in there")
	m.Workflows[0].Persona = ""
	require.Equal(t, map[string]bool{"ann": true}, endedDifferently(m, nil, list(pay)), "the runner takes the first account")
	m.Workflows[0].Personas = []string{"bob", "carl"}
	require.Equal(t, map[string]bool{"bob": true, "carl": true}, endedDifferently(m, nil, list(pay)))
}

// The whole run: it is asked, and the report says which of the three it is.
func TestAfCI_SaysWhatBecameOfAccessBetweenUsers(t *testing.T) {
	const image = "both versions ran the same code"
	stuck := opened("unclear", "refused")
	stuck.Missing = "The second user was not let in."
	// unsure has clear kinds and unclear ones.
	unsure := func(clear, not int) *env.OthersReport {
		out := opened("refused", "refused")
		for i := 1; i < clear+not; i++ {
			a := env.OthersAnswer{Owner: "ann", Kind: fmt.Sprintf("/k%d/:id", i), Digest: fmt.Sprint(i + 1), Other: "refused", Visitor: "refused"}
			if i >= clear {
				a.Other, a.Why = "unclear", "nothing"
			}
			out.Asked = append(out.Asked, a)
		}
		return out
	}
	everybody := opened("got", "got")
	everybody.Second.Name = "bob"
	// withSecond is a leak on the change, seen by this user.
	withSecond := func(name, role string) *env.OthersReport {
		out := opened(map[bool]string{true: "got", false: "refused"}[name == "bob"], "refused")
		out.Second.Name, out.Second.Role = name, role
		return out
	}
	for name, c := range map[string]struct {
		base, now      *env.OthersReport
		settings, code string
		named          bool
		late           int
		says           string
		baseErr        error
		findings       int
		tested         bool
		reason         string
		persona        bool
		differ, warned bool
	}{
		"tested":                             {base: opened("refused", "refused"), now: opened("refused", "refused"), tested: true},
		"opened":                             {base: opened("refused", "refused"), now: opened("got", "refused"), findings: 1, tested: true},
		"no second account":                  {base: &env.OthersReport{}, now: &env.OthersReport{Missing: "It needs a second account.", NeedsAccount: true}, reason: "This run did not open one user's data as another user. It needs a second account.", persona: true},
		"only the base could":                {base: &env.OthersReport{Missing: "No page leads there."}, now: opened("refused", "refused"), reason: "as another user. On the base branch: No page leads there."},
		"new, and nothing asked before":      {base: &env.OthersReport{Missing: "It could not be done."}, now: opened("got", "refused"), reason: "It could not be done. The other user, or everybody, can open these too, and the base branch has nothing to compare them with: /orders/:id."},
		"no clear answer":                    {base: opened("unclear", "unclear"), now: opened("refused", "refused"), reason: "For 1 of 1 kind of address we could not tell."},
		"the same image":                     {base: opened("refused", "refused"), now: opened("refused", "refused"), code: image, reason: image},
		"the same image, open":               {base: opened("got", "refused"), now: opened("got", "refused"), code: image, reason: image + ". On both versions the other user can open what belongs to the first user, which can be meant: /orders/:id."},
		"other settings":                     {base: opened("got", "refused"), now: opened("got", "refused"), settings: "x is different", reason: "x is different"},
		"shown on both":                      {base: opened("got", "refused"), now: opened("got", "refused"), says: "On both versions the other user can open what belongs to the first user, which can be meant: /orders/:id.", tested: true},
		"some were not asked":                {base: opened("refused", "refused"), now: left(opened("refused", "refused"), 3), tested: true, late: 3},
		"named by hand, no base":             {baseErr: errors.New("it did not start"), now: opened("got", "got"), named: true, says: "without setup: Access between users was not compared with the base branch: there is no finished copy"},
		"named by hand, missing":             {base: &env.OthersReport{}, now: &env.OthersReport{Missing: "It needs a second account."}, named: true, says: "without setup: This run did not open one user's data as another user. It needs a second account."},
		"another second user, opened to all": {base: withSecond("second-user", "member"), now: everybody, findings: 1, reason: "the second user was"},
		"not let in":                         {base: opened("refused", "refused"), now: stuck, reason: "was not let in"},
		"as many unclear as clear":           {base: unsure(2, 2), now: unsure(2, 2), tested: true, says: "For 2 of 4 kinds of address we could not tell."},
		"more unclear than clear":            {base: unsure(2, 3), now: unsure(2, 3), reason: "For 3 of 5 kinds of address we could not tell. 3 had no text that belongs only to the first user. 2 kinds of address were opened as another user with the role member and as nobody, on both versions. Calls that send something (POST, GraphQL) were not tried."},
		"more unclear, objects by hand":      {base: unsure(1, 2), now: unsure(1, 2), named: true, says: "without setup: For 2 of 3 kinds of address we could not tell."},
		"only empty pages":                   {base: why(opened("unclear", "refused"), "nothing"), now: why(opened("unclear", "refused"), "nothing"), reason: "1 had no text that belongs only to the first user."},
		"a new address":                      {base: &env.OthersReport{Owners: []string{"ann"}}, now: opened("got", "refused"), reason: "For 1 of 1 kind of address we could not tell. 1 gave a clear answer only on this change", findings: 1, warned: true},
		"a workflow ended differently":       {base: opened("refused", "refused"), now: opened("got", "refused"), differ: true, warned: true, findings: 1, tested: true},
		"another second user":                {base: withSecond("second-user", "member"), now: withSecond("bob", "member"), reason: "the second user was second-user with the role member on the base branch and bob with the role member on the change"},
		"another second role":                {base: withSecond("bob", "member"), now: withSecond("bob", "admin"), reason: "bob with the role admin on the change"},
		"no base":                            {baseErr: errors.New("it did not start"), now: opened("got", "got"), reason: "no finished copy"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("src/app.ts")
			f.m.Personas = []schema.Persona{member}
			f.baseOthers, f.others, f.baseSettings, f.baseErr = c.base, c.now, c.settings, c.baseErr
			f.baseSameCode = c.code
			if c.differ {
				f.baseResults = slices.Clone(f.results)
				for i := range f.baseResults {
					f.baseResults[i].Outcome.Verdict = report.VerdictFail
				}
			}
			if c.named {
				f.m.Security = &schema.Security{Access: fixtureManifest().Security.Access}
				f.m.Personas = append(f.m.Personas, schema.Persona{Name: "alice", Role: "member"}, schema.Persona{Name: "bob", Role: "member"})
			}
			run := onMachine(t, f, false, nil).Run
			if c.named {
				require.Nil(t, run.AccessNotTested)
				require.Contains(t, strings.Join(run.Notes, "\n"), c.says)
				require.NotContains(t, run.Markdown(), "check that did not run")
				return
			}
			found := 0
			for _, one := range run.Findings {
				if strings.HasPrefix(one.Rule, "security.authz.") {
					found++
					require.Equal(t, c.warned, one.Level == report.LevelWarn)
				}
			}
			require.Equal(t, c.findings, found)
			said := ""
			for _, n := range run.Notes {
				if strings.Contains(n, " opened as another user") {
					said = n
				}
			}
			if c.tested {
				require.Nil(t, run.AccessNotTested)
				require.Contains(t, said, "Calls that send something (POST, GraphQL) were not tried.")
				require.Contains(t, said, c.says)
				require.Equal(t, c.base.Asked[0].Other == "got", strings.Contains(said, "On both versions the other user"))
				require.Equal(t, c.late > 0, strings.Contains(said, fmt.Sprintf(" %d more kinds were not asked for, because the time ran out.", c.late)))
				require.NotContains(t, run.Markdown(), "check that did not run")
				return
			}
			require.Empty(t, said)
			require.NotNil(t, run.AccessNotTested)
			require.Contains(t, run.AccessNotTested.Reason, c.reason)
			require.Equal(t, c.persona, run.AccessNotTested.Persona != "")
			require.Contains(t, run.Markdown(), c.reason)
			require.NotContains(t, run.Markdown(), "needs one object that belongs", "a reason takes the place of the lines")
		})
	}
}

// The pass signs in, and a sign in can call out. The base made the same calls then.
func TestAfCI_KnowsWhatThePassTriedOnTheBase(t *testing.T) {
	level := func(tried []local.Decision) report.Level {
		f := newFakeCopy("src/app.ts")
		f.decisions, f.baseOthersTried = refusedAt("sign-in.corp"), tried
		got := surprises(onMachine(t, f, false, nil).Run)
		require.Len(t, got, 1)
		return got[0].Level
	}
	require.Equal(t, report.LevelWarn, level(refusedAt("sign-in.corp")))
	require.Equal(t, report.LevelFail, level(nil))
}
