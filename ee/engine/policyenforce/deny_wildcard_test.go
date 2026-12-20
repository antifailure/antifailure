// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package policyenforce_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/ee/engine/policyenforce"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// ruleFor is a manifest whose egress section is one rule.
func ruleFor(host, mode string) extension.EnvironmentRequest {
	req := request()
	req.EgressHosts = []string{host}
	req.EgressModes = map[string]string{host: mode}
	return req
}

// A rule's host is a pattern as often as it is a name, and the deny list
// compared it as a name. *.evil.example in allow mode is not the string
// api.evil.example, so a list naming api.evil.example found nothing to refuse,
// and the sidecar then forwarded api.evil.example through the wildcard. Each
// row is one pattern shape the egress engine compiles, over one shape of deny
// entry, so each pairing is held by a subtest of its own.
func TestADeniedHostIsNotReachedThroughAWildcardRule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, rule, denied string }{
		{"a leading star over a named host", "*.evil.example", "api.evil.example"},
		{"a leading star over a deeper named host", "*.evil.example", "a.b.evil.example"},
		{"a leading star with a port", "*.evil.example:443", "api.evil.example"},
		{"a leading star over a one label entry", "*.amazonaws.com", "s3.*.amazonaws.com"},
		{"a leading star over a narrower leading star", "*.acme.example", "*.internal.acme.example"},
		{"a one label star over a named host", "email.*.amazonaws.com", "email.us-east-1.amazonaws.com"},
		{"a one label star over another", "s3.*.amazonaws.com", "*.eu-west-1.amazonaws.com"},
		{"both stars over a named host", "*.s3.*.amazonaws.com", "bucket.s3.eu-west-1.amazonaws.com"},
		{"the rule for every host", "*", "api.evil.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: []string{tc.denied}}, nil)

			err := hook.Check(licensed(t), ruleFor(tc.rule, "allow"))
			var refusal *policyenforce.Refusal
			require.ErrorAs(t, err, &refusal,
				"the rule %s reaches a host %s names, and the deny list permitted it", tc.rule, tc.denied)
			require.Equal(t, "egress deny list", refusal.Policy)
			require.Contains(t, refusal.Detail, tc.rule,
				"the refusal does not name the rule that has to change")
			require.Contains(t, refusal.Detail, tc.denied,
				"the refusal does not name the entry the rule runs into")
		})
	}
}

// The control against over refusing. A pattern that shares a suffix with a deny
// entry and can never name one of its hosts is not a breach, and neither is a
// wildcard that blocks.
func TestAWildcardRuleThatCannotReachADeniedHostIsPermitted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, rule, mode, denied string }{
		{"another domain", "*.good.example", "allow", "api.evil.example"},
		{"the same domain under another top level name", "*.evil.example", "allow", "api.evil.test"},
		{"a leading star does not cover the apex", "*.evil.example", "allow", "evil.example"},
		{"a one label star is exactly one label", "api.*.evil.example", "allow", "api.evil.example"},
		{"a one label star in another position", "s3.*.amazonaws.com", "allow", "sqs.*.amazonaws.com"},
		{"a wildcard that blocks", "*.evil.example", "block", "api.evil.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: []string{tc.denied}}, nil)

			require.NoError(t, hook.Check(licensed(t), ruleFor(tc.rule, tc.mode)),
				"the rule %s in %s mode reaches nothing %s names", tc.rule, tc.mode, tc.denied)
		})
	}
}

// The list holds a rule in every mode but block, and a pattern is held to it
// the way a name is. capture, mock and emulate answer without contacting the
// host, and a rule naming a denied host in one of them is refused all the
// same, so a wildcard over that host cannot be the way to write one.
func TestAWildcardRuleIsHeldToTheListInEveryModeButBlock(t *testing.T) {
	t.Parallel()
	hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: []string{"api.evil.example"}}, nil)
	for _, mode := range []string{"allow", "sandbox", "synth", "capture", "mock", "emulate"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			require.Error(t, hook.Check(licensed(t), ruleFor("api.evil.example", mode)),
				"the control: a rule naming the denied host in %s mode is refused", mode)
			require.Error(t, hook.Check(licensed(t), ruleFor("*.evil.example", mode)),
				"a wildcard over the denied host in %s mode was permitted where its name is refused", mode)
		})
	}
}

// A block rule for the denied host, written beside the wildcard, does not
// rescue the wildcard. The policy engine would let the more specific rule win,
// so this manifest may well block the host, and the hook cannot tell: it is
// told each rule's host and mode and not its paths or methods, and a block rule
// confined to one path leaves the rest of the host to the wildcard. So it
// refuses, the way it refuses a reaching default whatever the rules beside it
// say.
func TestABlockRuleBesideAWildcardDoesNotRescueIt(t *testing.T) {
	t.Parallel()
	req := request()
	req.EgressHosts = []string{"*.evil.example", "api.evil.example"}
	req.EgressModes = map[string]string{"*.evil.example": "allow", "api.evil.example": "block"}
	hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: []string{"api.evil.example"}}, nil)

	var refusal *policyenforce.Refusal
	require.ErrorAs(t, hook.Check(licensed(t), req), &refusal,
		"a wildcard over a denied host was permitted on the strength of a rule the hook cannot read in full")
	require.Equal(t, "egress deny list", refusal.Policy)
	require.Contains(t, refusal.Detail, "the rule for *.evil.example",
		"the refusal does not name the wildcard, which is the rule that has to change")
}

// The deny list reads every pattern the egress engine compiles, in both
// directions. An entry with a star in two places was compared as a suffix with
// a literal star in it, which no host carries, so it covered nothing while
// reading as though it covered every bucket in every region.
func TestADenyEntryWithTwoStarsCoversTheHostsItNames(t *testing.T) {
	t.Parallel()
	hook := policyenforce.NewHook(policyenforce.Policy{
		DeniedHosts: []string{"*.s3.*.amazonaws.com"},
	}, nil)

	var refusal *policyenforce.Refusal
	require.ErrorAs(t,
		hook.Check(licensed(t), ruleFor("backups.s3.eu-west-1.amazonaws.com", "allow")), &refusal)
	require.Equal(t, "egress deny list", refusal.Policy)

	// The regional endpoint itself has nothing in front of s3, and the leading
	// star stands for at least one label.
	require.NoError(t, hook.Check(licensed(t), ruleFor("s3.eu-west-1.amazonaws.com", "allow")))
}

// A lone star is every host when a rule carries it, and the deny list compared
// it as a name, which no host has. A list written to deny everything refused,
// among rules, only one that was itself a lone star.
func TestALoneStarOnTheDenyListNamesEveryHost(t *testing.T) {
	t.Parallel()
	hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: []string{"*"}}, nil)

	var refusal *policyenforce.Refusal
	require.ErrorAs(t, hook.Check(licensed(t), ruleFor("api.stripe.com", "sandbox")), &refusal,
		"a list denying every host permitted a rule that reaches one")
	require.Equal(t, "egress deny list", refusal.Policy)

	require.NoError(t, hook.Check(licensed(t), ruleFor("api.stripe.com", "block")),
		"a block rule is permitted for any host on the list, and here that is all of them")
}

// The two refusals read differently on purpose. A rule that is on the list, as
// a name or as the very pattern an administrator wrote, is told so. A pattern
// that only runs into an entry is told which one, because nobody wrote that
// wildcard on the list and its author would go looking for it there.
func TestTheRefusalSaysWhetherTheRuleIsOnTheListOrRunsIntoAnEntry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		denied []string
		rule   string
		says   string
		omits  string
	}{
		{
			"a name on the list",
			[]string{"api.evil.example"}, "api.evil.example",
			"api.evil.example is on the organization's deny list and this manifest names it in allow mode",
			"overlaps",
		},
		{
			"a name under a pattern on the list",
			[]string{"*.evil.example"}, "api.evil.example",
			"api.evil.example is on the organization's deny list and this manifest names it in allow mode",
			"overlaps",
		},
		{
			// The narrower entry sorts first and shares hosts with the rule as
			// well, so this row also holds that the rule's own entry is the one
			// it is told about.
			"the pattern an entry is",
			[]string{"*.a.evil.example", "*.evil.example"}, "*.evil.example",
			"*.evil.example is on the organization's deny list and this manifest names it in allow mode",
			"*.a.evil.example",
		},
		{
			"a pattern that runs into an entry",
			[]string{"api.evil.example"}, "*.evil.example",
			"the rule for *.evil.example is in allow mode and overlaps api.evil.example, which is on the " +
				"organization's deny list. Name the hosts the repository needs in place of the wildcard, " +
				"change the rule to block, or ask an administrator to remove api.evil.example from the list.",
			"names it in",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: tc.denied}, nil)

			var refusal *policyenforce.Refusal
			require.ErrorAs(t, hook.Check(licensed(t), ruleFor(tc.rule, "allow")), &refusal)
			require.Contains(t, refusal.Detail, tc.says)
			require.NotContains(t, refusal.Detail, tc.omits)
		})
	}
}

// Which entry a rule is told about must not depend on the order an
// administrator happened to write the list in, or the same manifest is refused
// in different words after an edit to the policy that changed nothing.
func TestTheEntryARuleRunsIntoIsTheSameHoweverTheListIsOrdered(t *testing.T) {
	t.Parallel()
	req := ruleFor("*.evil.example", "allow")
	forwards := policyenforce.NewHook(policyenforce.Policy{
		DeniedHosts: []string{"api.evil.example", "db.evil.example"},
	}, nil).Check(licensed(t), req)
	backwards := policyenforce.NewHook(policyenforce.Policy{
		DeniedHosts: []string{"db.evil.example", "api.evil.example"},
	}, nil).Check(licensed(t), req)

	require.Error(t, forwards)
	require.Error(t, backwards)
	require.Equal(t, forwards.Error(), backwards.Error())
	require.Contains(t, forwards.Error(), "api.evil.example", "entries should report in sorted order")
}

// satisfies reports whether a pattern names one host, read the way the egress
// engine matches a request: a leading star is one or more labels, any other
// star is exactly one, and the lone star is every host.
func satisfies(pattern, host string) bool {
	if pattern == "*" {
		return true
	}
	want, got := strings.Split(pattern, "."), strings.Split(host, ".")
	if want[0] == "*" {
		want = want[1:]
		if len(got) <= len(want) {
			return false
		}
		got = got[len(got)-len(want):]
	} else if len(got) != len(want) {
		return false
	}
	for i, label := range want {
		if label != "*" && label != got[i] {
			return false
		}
	}
	return true
}

// dotted returns every sequence of one to depth labels drawn from an alphabet.
func dotted(alphabet []string, depth int) []string {
	var out []string
	longest := []string{""}
	for range depth {
		var longer []string
		for _, prefix := range longest {
			for _, label := range alphabet {
				longer = append(longer, strings.TrimPrefix(prefix+"."+label, "."))
			}
		}
		out = append(out, longer...)
		longest = longer
	}
	return out
}

// The rows above are the shapes somebody thought of. This is every shape: each
// pattern of up to three labels over two names and the star, taken as the rule
// against each of them, itself included, taken as the deny entry, and the hook
// has to refuse exactly the pairs some host satisfies both halves of. The hosts
// are tried one at a time by a matcher that knows nothing about pairs, so an
// overlap rule that is wrong for one arrangement of stars and lengths disagrees
// with it here.
//
// Two names are enough, because a star can always stand for one of them, and a
// host never needs more labels than the longer pattern has, so four is room to
// spare.
func TestARuleIsRefusedExactlyWhenSomeHostSatisfiesItAndADenyEntry(t *testing.T) {
	t.Parallel()
	ctx := licensed(t)
	patterns := dotted([]string{"a", "b", "*"}, 3)
	hosts := dotted([]string{"a", "b"}, 4)

	for _, entry := range patterns {
		hook := policyenforce.NewHook(policyenforce.Policy{DeniedHosts: []string{entry}}, nil)
		for _, rule := range patterns {
			shared := ""
			for _, host := range hosts {
				if satisfies(rule, host) && satisfies(entry, host) {
					shared = host
					break
				}
			}
			err := hook.Check(ctx, ruleFor(rule, "allow"))
			if shared != "" {
				require.Errorf(t, err,
					"the rule %s and the deny entry %s both name %s, and the rule was permitted",
					rule, entry, shared)
				continue
			}
			require.NoErrorf(t, err,
				"no host satisfies both the rule %s and the deny entry %s, and the rule was refused",
				rule, entry)
		}
	}
}
