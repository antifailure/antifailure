package masking

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// The agreement test. For each shape of key, the planner calls a plan runnable if
// and only if the executor accepts it. The executor's answer comes from
// prepareForeignKeys on a live schema, for the plan with every refused column
// forced to be written: that is the plan the executor would have to take if the
// planner had cleared the refusal. A plan the planner refuses for a referenced key
// must therefore be one the executor refuses, and a plan it accepts must be one
// the executor accepts. Both options are run, so the executor's own option is
// tested too.

// dpLiveCase is one schema and the rules that rewrite it.
type dpLiveCase struct {
	name  string
	ddl   string
	rules []Rule
	// runsWithOption is what the planner says with deferred keys on. It pins each
	// case to the outcome the brief asks for, so the agreement cannot pass by
	// both sides refusing everything.
	runsWithOption bool
}

const dpLiveParents = `CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);`

var dpLiveRules = []Rule{
	dpRule("parents", "ref", "uuid_remap", "customer"),
	dpRule("kids", "parent_ref", "uuid_remap", "customer"),
}

func dpLiveCases() []dpLiveCase {
	kids := func(fk string) string {
		return `CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref) ` + fk + `);`
	}
	return []dpLiveCase{
		{"an eligible pair", dpLiveParents + kids(""), dpLiveRules, true},
		{"ON UPDATE CASCADE", dpLiveParents + kids("ON UPDATE CASCADE"), dpLiveRules, true},
		{"ON UPDATE RESTRICT", dpLiveParents + kids("ON UPDATE RESTRICT"), dpLiveRules, false},
		{"ON UPDATE SET NULL", dpLiveParents + kids("ON UPDATE SET NULL"), dpLiveRules, false},
		{"a composite key", `CREATE TABLE parents (id integer PRIMARY KEY, a uuid NOT NULL, b uuid NOT NULL, UNIQUE (a, b));
CREATE TABLE kids (id integer PRIMARY KEY, pa uuid, pb uuid,
  CONSTRAINT kids_parent_fk FOREIGN KEY (pa, pb) REFERENCES parents(a, b));`,
			[]Rule{
				dpRule("parents", "a", "uuid_remap", "customer"), dpRule("parents", "b", "uuid_remap", "customer"),
				dpRule("kids", "pa", "uuid_remap", "customer"), dpRule("kids", "pb", "uuid_remap", "customer"),
			}, false},
		{"a child with another transform", dpLiveParents + kids(""),
			[]Rule{dpRule("parents", "ref", "uuid_remap", "customer"), dpRule("kids", "parent_ref", "nullify", "customer")}, false},
		{"a child with another link", dpLiveParents + kids(""),
			[]Rule{dpRule("parents", "ref", "uuid_remap", "customer"), dpRule("kids", "parent_ref", "uuid_remap", "elsewhere")}, false},
		{"a default child adopts the parent's transform", dpLiveParents + kids(""),
			[]Rule{dpRule("parents", "ref", "uuid_remap", "customer")}, true},
		{"a default child takes the parent's link", `CREATE TABLE parents (id integer PRIMARY KEY, ref text UNIQUE);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref text,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref));`,
			[]Rule{dpRule("parents", "ref", "nullify", "customer")}, true},
		{"a chain", `CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid UNIQUE,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref));
CREATE TABLE grandkids (id integer PRIMARY KEY, kid_ref uuid,
  CONSTRAINT grandkids_kid_fk FOREIGN KEY (kid_ref) REFERENCES kids(parent_ref));`,
			[]Rule{dpRule("parents", "ref", "uuid_remap", "customer"), dpRule("kids", "parent_ref", "uuid_remap", "customer"),
				dpRule("grandkids", "kid_ref", "preserve", "")}, false},
		{"a stray child key", `CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE others (id integer PRIMARY KEY, ref uuid UNIQUE);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid, other_ref uuid,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref),
  CONSTRAINT kids_other_fk FOREIGN KEY (other_ref) REFERENCES others(ref));`,
			[]Rule{dpRule("parents", "ref", "uuid_remap", "customer"), dpRule("kids", "parent_ref", "uuid_remap", "customer"),
				dpRule("kids", "other_ref", "uuid_remap", "customer"), dpRule("others", "ref", "preserve", "")}, false},
	}
}

// dpForceRefused writes every column the planner refused for its referencing keys,
// as if the planner had cleared it. The result is the plan the executor would take.
func dpForceRefused(as []Assignment) []Assignment {
	out := make([]Assignment, len(as))
	copy(out, as)
	for i := range out {
		if out[i].refusal != nil && out[i].Problem == out[i].refusal.problem {
			out[i].Problem = ""
			out[i].refusal = nil
		}
	}
	return out
}

func TestPlannerAndExecutorAgreeOnEveryKeyShape(t *testing.T) {
	ctx := context.Background()
	for _, option := range []bool{false, true} {
		for _, c := range dpLiveCases() {
			conn := fkMismatchDB(t, c.ddl)
			tables, err := ReadCatalog(ctx, conn)
			require.NoError(t, err)
			rs, err := NewRuleSet(c.rules)
			require.NoError(t, err)
			if option {
				rs = rs.WithDeferredKeys()
			}
			as := rs.Assign(tables)
			plannerRuns := BuildPlan(tables, as, "agreement").Runnable()
			if option {
				require.Equal(t, c.runsWithOption, plannerRuns, "%s: the planner's answer with deferred keys on", c.name)
			}

			exec := &Executor{allowDeferred: option}
			forced := BuildPlan(tables, dpForceRefused(as), "agreement")
			execErr := exec.prepareForeignKeys(ctx, conn, forced)
			require.Equal(t, plannerRuns, execErr == nil,
				"%s (option %v): the planner runs the plan=%v, the executor accepts it=%v (%v)",
				c.name, option, plannerRuns, execErr == nil, execErr)
		}
	}
}
