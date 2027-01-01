package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security/authz"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// betweenUsers opens what belongs to one user as another one and as nobody, and
// compares the answers with those of the base twin. It also settles what the report
// says about access between users: tested, not compared, or not tested and why.
func betweenUsers(
	ctx context.Context, o copyTarget, m *schema.Manifest, run *report.Run, held *heldBaseline, test *env.TestReport, runner string, policy report.Policy,
) []report.Finding {
	if !slices.ContainsFunc(m.Personas, func(p schema.Persona) bool { return p.Login != schema.LoginNone }) {
		return nil
	}
	say := func(reason string, account bool) {
		a := run.AccessNotTested
		if a == nil {
			// With objects named by hand there is a test already, and this is about the other.
			run.Notes = append(run.Notes, "access between users was not tested without setup: "+reason)
			return
		}
		a.Reason = reason
		if !account {
			a.Persona = ""
		}
	}
	notCompared := func(why string) {
		say("Access between users was not compared with the base branch: "+why, false)
	}
	const notOpened = "This run did not open one user's data as another user. "
	if held.twin == nil || held.twin.Others == nil {
		// With no base asked for, or none that differs, nothing was tried.
		if held.err != nil && !errors.Is(held.err, env.ErrBaselineSameCommit) {
			notCompared("there is no finished copy of the base branch.")
		}
		return nil
	}
	var ran []env.WorkflowResult
	if test != nil {
		ran = test.Results
	}
	base := held.twin.Others
	now := o.OpenAsOthers(ctx, runner, ran, base)
	if now.Missing == report.NoUsersTable {
		run.VisitorsOnly()
		return nil
	}
	shared := cmp.Or(held.twin.Settings, held.twin.SameCode)
	who := func(p schema.Persona) string { return p.Name + withRole(p) }
	differ := ""
	if b, n := base.Second, now.Second; b.Name != "" && n.Name != "" && (b.Name != n.Name || b.Role != n.Role || b.Tenant != n.Tenant) {
		differ = fmt.Sprintf("the second user was %s on the base branch and %s on the change.", who(b), who(n))
		// What nobody signed in can open does not depend on them.
		for _, r := range []*env.OthersReport{base, now} {
			for i := range r.Asked {
				r.Asked[i].Other, r.Asked[i].Why = "unclear", ""
			}
		}
	}
	c := compareOthers(base, now, policy, endedDifferently(m, held.twin.Workflows, ran))
	also := ""
	if len(c.old) > 0 {
		also = " On both versions the other user can open what belongs to the first user, which can be meant: " + strings.Join(c.old, ", ") + "."
	}
	if len(c.new) > 0 {
		also += " The other user, or everybody, can open these too, and the base branch has nothing to compare them with: " + strings.Join(c.new, ", ") + "."
	}
	opened := fmt.Sprintf("%s opened as another user%s and as nobody, on both versions.",
		plural(c.clear, "kind of address was", "kinds of address were"), withRole(now.Second))
	asked, sends := c.unclear()+notAsked(now.Left), " Calls that send something (POST, GraphQL) were not tried."+also
	switch {
	case shared != "":
		notCompared(shared + "." + also)
	case differ != "":
		notCompared(differ)
	case now.Missing != "":
		say(notOpened+now.Missing+also, now.NeedsAccount)
	case base.Missing != "":
		say(notOpened+"On the base branch: "+base.Missing+also, base.NeedsAccount)
	case c.clear > 0 && c.clear >= len(c.why):
		run.AccessNotTested = nil
		run.Notes = append(run.Notes, opened+asked+sends)
	case len(c.why) == 0:
		say(notOpened+"No address shows anything that belongs to a user."+asked+sends, false)
	default:
		if c.clear > 0 {
			asked += " " + opened
		}
		say(strings.TrimSpace(asked+sends), false)
	}
	return c.found
}

// endedDifferently are the accounts whose workflow had another result on the change. It
// can have made or changed records of theirs in one copy only.
func endedDifferently(m *schema.Manifest, base, now []env.WorkflowResult) map[string]bool {
	out := map[string]bool{}
	for _, w := range m.Workflows {
		ends := func(all []env.WorkflowResult) (verdicts []string) {
			for _, r := range all {
				if r.Workflow == w.Name {
					verdicts = append(verdicts, r.Outcome.Verdict)
				}
			}
			slices.Sort(verdicts)
			return verdicts
		}
		if slices.Equal(ends(base), ends(now)) {
			continue
		}
		people := w.Personas
		if len(people) == 0 {
			// The runner signs in as the first account when the workflow names none.
			people = []string{cmp.Or(w.Persona, m.Personas[0].Name)}
		}
		for _, name := range people {
			out[name] = true
		}
	}
	return out
}

func notAsked(left int) string {
	if left == 0 {
		return ""
	}
	return fmt.Sprintf(" %s not asked for, because the time ran out.", plural(left, "more kind was", "more kinds were"))
}

func withRole(p schema.Persona) string {
	if p.Role == "" {
		return ""
	}
	return " with the role " + p.Role
}

// compared is what the two versions show together.
type compared struct {
	found []report.Finding
	// clear is how many kinds of address had a clear answer for the second user on both.
	clear int
	// old are the kinds that were given out on both, and new the ones that the base had
	// nothing to say about.
	old, new []string
	// why is the reason of each kind without a clear answer.
	why map[string]string
}

// whyUnclear are the reasons, after how many kinds have each. Most are words of the runner.
var whyUnclear = map[string]string{
	"nothing": "%d had no text that belongs only to the first user.",
	"wall":    "%d refused the second user in the same way where there is no record, so they may need a workspace or a role first.",
	"error":   "%d gave no usable answer.",
	"mixed":   "%d showed only a part, or changed from one time to the next.",
	"owner":   "%d could not be opened by the first user on both versions.",
	"late":    "%d could not be asked for on both versions, because the time ran out.",
	"named":   "%d gave a clear answer only on this change, and we name them on their own.",
}

// unclear counts the kinds without a clear answer by their reason, the most first.
func (c compared) unclear() string {
	out := ""
	if len(c.why) > 0 {
		all := c.clear + len(c.why)
		out = fmt.Sprintf(" For %d of %s of address we could not tell.", len(c.why), plural(all, "kind", "kinds"))
		count := map[string]int{}
		for _, why := range c.why {
			count[why]++
		}
		for _, why := range slices.SortedFunc(maps.Keys(count), func(a, b string) int { return cmp.Or(count[b]-count[a], cmp.Compare(a, b)) }) {
			out += " " + fmt.Sprintf(whyUnclear[why], count[why])
		}
	}
	return out
}

// compareOthers pairs the two versions by owner and address.
//
// Only an address that was refused on the base and given out on the change is a problem.
// It fails the check when the base refused every address of its kind and both copies
// went the same way. Otherwise the record can be in another state on the two copies.
// uneven are the accounts for whom they did not.
func compareOthers(base, now *env.OthersReport, policy report.Policy, uneven map[string]bool) compared {
	const got, refused, unclear = "got", "refused", "unclear"
	c := compared{why: map[string]string{}}
	// Everything goes by the group. The name of the base is the one that is shown.
	labels := map[string]string{}
	for _, r := range []*env.OthersReport{base, now} {
		for i := range r.Asked {
			a := &r.Asked[i]
			a.Group = cmp.Or(a.Group, a.Kind)
			labels[a.Group] = cmp.Or(labels[a.Group], a.Kind)
		}
	}
	names := func(groups []string) (out []string) {
		for _, g := range groups {
			if !slices.Contains(out, labels[g]) {
				out = append(out, labels[g])
			}
		}
		return out
	}
	before := map[[2]string]env.OthersAnswer{}
	// loose are the kinds with an address that the base did not refuse. Each has an entry.
	loose := map[[3]string]bool{}
	for _, a := range base.Asked {
		key := [2]string{a.Owner, a.Digest}
		if had, twice := before[key]; twice && (had.Other != a.Other || had.Visitor != a.Visitor) {
			// Two services with the same path. Which of them this is cannot be told.
			a.Other, a.Visitor = unclear, unclear
		}
		before[key] = a
		for who, word := range map[string]string{"other": a.Other, "visitor": a.Visitor} {
			kind := [3]string{a.Owner, a.Group, who}
			loose[kind] = loose[kind] || word != refused
		}
	}
	groups := map[string][]string{}
	put := func(group, kind string) {
		if !slices.Contains(groups[group], kind) {
			groups[group] = append(groups[group], kind)
		}
	}
	// opened is one address that the base did not give out, and the change does.
	unsure := map[string][]string{}
	doubt := func(who, group, said string) {
		who += ", unsure"
		if !slices.Contains(unsure[who], said) {
			unsure[who] = append(unsure[who], said)
		}
		put(who, group)
	}
	opened := func(who string, was env.OthersAnswer, why string) {
		said := ""
		if uneven[was.Owner] || uneven[now.Second.Name] {
			said = "A workflow of one of the two users ended differently on the base branch, so the two copies can hold different records."
		} else if loose[[3]string{was.Owner, was.Group, who}] {
			said = "The base branch did not clearly refuse every address of this kind."
		} else if why == "little" {
			said = "Only one text came back that is not on the first user's other pages, and it can be a sentence of the page itself."
		} else if why == "alone" {
			said = "There was no second record to compare with, so this can be text of the page itself."
		}
		if said != "" {
			doubt(who, was.Group, said)
			return
		}
		put(who, was.Group)
	}
	// late is whether an address was asked for on one side only for want of time.
	late := func(there *env.OthersReport) string {
		if there.Left > 0 {
			return "late"
		}
		return "owner"
	}
	// gave is what the base answers for a kind: got when it gave out one, refused when it
	// refused all, unclear between the two, and empty when it was asked for none.
	gave := func(group string, word func(env.OthersAnswer) string) (out string) {
		for _, b := range base.Asked {
			switch w := word(b); {
			case b.Group != group:
			case w == got:
				return got
			case out == "" || out == w:
				out = w
			default:
				out = unclear
			}
		}
		return out
	}
	// many are the kinds with more addresses than were asked for. The two versions can have
	// asked for others of them, so one that only the change gives out says nothing.
	many := map[string]bool{}
	for _, a := range slices.Concat(base.Asked, now.Asked) {
		many[a.Group] = many[a.Group] || a.More
	}
	// surer is whether the base gave out something that could be the page itself, and the
	// change gives out what belongs to the first user. Such a kind has no clear answer.
	weak := func(why string) bool { return why == "little" || why == "alone" }
	surer := func(before, was, after, is string) bool {
		return before == got && after == got && weak(was) && !weak(is)
	}
	vague := map[string]bool{}
	here := map[[2]string]bool{}
	for _, a := range now.Asked {
		here[[2]string{a.Owner, a.Digest}] = true
		was, both := before[[2]string{a.Owner, a.Digest}]
		switch {
		case !both:
			c.why[a.Group] = cmp.Or(c.why[a.Group], late(base))
		case was.Other != unclear && a.Other != unclear:
			put("clear", a.Group)
		default:
			why := a.Why
			if whyUnclear[why] == "" {
				why = was.Why
			}
			if whyUnclear[why] == "" {
				why = "nothing"
			}
			c.why[a.Group] = why
		}
		visitors := gave(a.Group, func(b env.OthersAnswer) string { return b.Visitor })
		others := gave(a.Group, func(b env.OthersAnswer) string { return b.Other })
		switch {
		case surer(was.Visitor, was.VisitorWhy, a.Visitor, a.VisitorWhy):
			vague[a.Group] = true
			opened("visitor", was, a.VisitorWhy)
		case surer(was.Other, was.Why, a.Other, a.Why) && (a.Visitor != got || weak(was.VisitorWhy)):
			vague[a.Group] = true
			opened("other", was, a.Why)
		case a.Visitor == got && was.Visitor == got:
			// Public before and after.
		case a.Visitor == got && !both && visitors == refused && !many[a.Group]:
			doubt("visitor", a.Group, "The base branch was not asked for this address, and it refused every other one of its kind.")
		case a.Visitor == got && (!both || was.VisitorWhy == "nothing"):
			// It can be a public page. The base has shown none of it.
			if visitors != got {
				put("new", a.Group)
			}
		case a.Visitor == got:
			opened("visitor", was, a.VisitorWhy)
		case a.Other != got:
		case !both && others == got:
			// Of a kind that the base gave out as well, another record is nothing new.
		case !both && (many[a.Group] || others == unclear || others == "" && (base.Left > 0 || base.Missing != "")):
			put("new", a.Group)
		case !both:
			doubt("other", a.Group, "The base branch was not asked for this address.")
		case was.Other == got:
			put("old", a.Group)
		default:
			opened("other", was, a.Why)
		}
	}
	for _, a := range base.Asked {
		if !here[[2]string{a.Owner, a.Digest}] {
			c.why[a.Group] = cmp.Or(c.why[a.Group], late(now))
		}
	}
	groups["clear"] = slices.DeleteFunc(groups["clear"], func(kind string) bool { return vague[kind] })
	// Each kind is named in one place. Only what is open to everybody on one address and to
	// the other user on another is named in both.
	told := map[string]bool{}
	for _, name := range []string{"visitor", "other", "visitor, unsure", "other, unsure", "new"} {
		groups[name] = slices.DeleteFunc(groups[name], func(kind string) bool { return told[kind] && name != "other" })
		for _, kind := range groups[name] {
			told[kind], c.why[kind] = true, "named"
		}
	}
	for _, kind := range groups["clear"] {
		delete(c.why, kind)
	}
	add := func(kinds []string, rule, title, detail, fix string, top report.Level) {
		level := policy.Level(report.PolicyKey(rule))
		if len(kinds) == 0 || level == report.LevelIgnore {
			return
		}
		if top == report.LevelWarn {
			level = top
		}
		c.found = append(c.found, report.Finding{Rule: rule, Level: level, Title: title, Detail: detail + " " + strings.Join(names(kinds), ", "), Fix: fix,
			Count: len(kinds), Where: labels[kinds[0]], FromPage: true, NewHere: top == report.LevelFail})
	}
	meant := func(rule string) string {
		return "Put the check back that keeps other people out. If this is meant, set `" + rule + ": warn` under `policy.security` in antifailure.yaml."
	}
	rule := authz.RuleIDOR
	if now.First.Tenant != "" && now.Second.Tenant != "" && now.First.Tenant != now.Second.Tenant {
		rule = authz.RuleCrossTenant
	}
	who, top := "another user"+withRole(now.Second), report.LevelFail
	// Another role can be meant to see more, and nothing here says which one is.
	if now.Second.Role != now.First.Role {
		top = report.LevelWarn
	}
	const look = "Check that other people may see this."
	add(groups["visitor"], authz.RuleUnauthenticatedAccess, "People who are not signed in can now open what belongs to a user",
		"The base branch refused this, and this change shows the user's content to everybody:", meant(authz.RuleUnauthenticatedAccess), report.LevelFail)
	add(groups["other"], rule, "One user can now open what belongs to another user",
		"The base branch refused this, and this change shows the first user's content to "+who+":", meant(rule), top)
	add(groups["visitor, unsure"], authz.RuleUnauthenticatedAccess, "People who are not signed in can open what belongs to a user, and it is not sure that this is new",
		strings.Join(unsure["visitor, unsure"], " ")+" This change shows the user's content to everybody:", look, report.LevelWarn)
	add(groups["other, unsure"], rule, "One user can open what belongs to another user, and it is not sure that this is new",
		strings.Join(unsure["other, unsure"], " ")+" This change shows the first user's content to "+who+":", look, report.LevelWarn)
	c.clear, c.old, c.new = len(groups["clear"]), names(groups["old"]), names(groups["new"])
	return c
}
