package masking

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func shapeTable(name, col string) Table {
	return Table{Schema: "public", Name: name, Columns: []ColumnInfo{{Name: col, Type: "text", Nullable: true}}}
}

func TestSavedShapeFinalDecision(t *testing.T) {
	for _, path := range []string{"leaveAlone", "migrationLedger", "vocabularyEvidence", "enumerated", "unrecognisedDefault", "keepKey", "numeric", "unknown", "generated", "safe"} {
		t.Run(path, func(t *testing.T) {
			tb := shapeTable("items", "value")
			c := &tb.Columns[0]
			var extra []Table
			var rules []Rule
			switch path {
			case "leaveAlone":
				tb.Schema, tb.Name = "storage", "objects"
				extra = []Table{{Schema: "auth", Name: "users"}, {Schema: "auth", Name: "identities"}}
			case "migrationLedger":
				tb.Name, c.Name = "schema_migrations", "version"
			case "vocabularyEvidence":
				c.Name = "currency"
			case "enumerated":
				c.Name = "sparse"
				tb.Checks = []Check{{Name: "fixed", Columns: []string{"sparse"}, Definition: "CHECK ((sparse = ANY (ARRAY['a'::text, 'b'::text])))"}}
			case "unrecognisedDefault":
				c.Type, c.Enum = "USER-DEFINED", true
			case "keepKey":
				tables := dpKeyTablesOf("text", "a", []string{"code"}, []string{"parent_ref"})
				tb = tables[1]
				c = &tb.Columns[1]
				c.ForeignKey = "public.parents.code"
				extra = tables[:1]
				rules = append(rules, dpRule("parents", "code", "preserve", ""))
			case "numeric":
				c.Type = "bigint"
			case "unknown":
				c.Type = "USER-DEFINED"
			case "generated":
				c.Generated = true
			}
			rules = append(rules, dpRule(tb.String(), c.Name, shapeRemap, ""))
			rs, err := NewRuleSet(rules)
			require.NoError(t, err)
			rs = rs.WithDeferredKeys().Probing(keyProbe{})
			if path == "leaveAlone" {
				rs = rs.WithCarriedTables([]string{"auth.users"})
			}
			tables := append(extra, tb)
			as := rs.Assign(tables)
			full := tb.String() + "." + c.Name
			got := dpFind(t, as, full)
			plan := BuildPlan(tables, as, "test")
			if path == "vocabularyEvidence" {
				// A sample alone no longer establishes a vocabulary.
				require.True(t, plan.Runnable())
				require.Equal(t, "nullify", got.Transform)
				return
			}
			if path == "safe" {
				require.True(t, plan.Runnable())
				require.Equal(t, shapeRemap, got.Transform)
				return
			}
			require.False(t, plan.Runnable())
			require.Contains(t, got.Problem, full)
		})
	}
}

type keyProbe struct{ shapeTestProbe }

func (p keyProbe) Sample(ctx context.Context, t Table, c ColumnInfo, n int) ([]*string, error) {
	switch c.Name {
	case "currency":
		return []*string{str("USD")}, nil
	case "one_repeat":
		values, err := p.shapeTestProbe.Sample(ctx, t, c, n)
		values[1] = values[0]
		return values, err
	case "repeats":
		return []*string{str("x"), str("x"), str("x"), str("x"), str("x"), str("x"), str("x"), str("y")}, nil
	case "sparse":
		return nil, nil
	}
	return p.shapeTestProbe.Sample(ctx, t, c, n)
}

func joinShapeKey(parent, child *Table, action string) {
	pc, cc := &parent.Columns[0], &child.Columns[0]
	pc.Unique = true
	cc.ForeignKey = parent.String() + "." + pc.Name
	ref := Reference{Constraint: child.Name + "_fk", Parent: parent.String(), ParentColumns: []string{pc.Name}, Child: child.String(), ChildColumns: []string{cc.Name}, OnUpdate: action}
	parent.ReferencedBy = append(parent.ReferencedBy, ref)
	child.References = append(child.References, ref)
}

func TestShapeCascadePrivacy(t *testing.T) {
	for _, tc := range []struct {
		name, leaf          string
		chain, cycle, tight bool
	}{
		{"safe", "ref", false, false, false}, {"sensitive", "medication", false, false, false},
		{"frequency", "repeats", false, false, false}, {"one repeat", "one_repeat", false, false, false}, {"missing", "sparse", false, false, false},
		{"chain", "repeats", true, false, false}, {"cycle", "race", true, true, false},
		{"no room", "medication", false, false, true}, {"child too narrow", "race", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, mid, child := shapeTable("codes", "serial"), shapeTable("middle", "ref_id"), shapeTable("leaf", tc.leaf)
			if tc.name == "child too narrow" {
				child.Columns[0].SQLType = "varchar(2)"
			}
			if tc.tight {
				parent.Columns[0].SQLType = "varchar(2)"
			}
			if tc.chain {
				joinShapeKey(&parent, &mid, "c")
				joinShapeKey(&mid, &child, "c")
			} else {
				joinShapeKey(&parent, &child, "c")
			}
			if tc.cycle {
				joinShapeKey(&child, &parent, "c")
			}
			for _, tables := range [][]Table{{parent, mid, child}, {child, mid, parent}} {
				rs, err := NewRuleSet(nil)
				require.NoError(t, err)
				as := rs.Probing(keyProbe{}).Assign(tables)
				a := dpFind(t, as, "public.codes.serial")
				plan := BuildPlan(tables, as, "test")
				switch {
				case tc.tight, tc.cycle, tc.name == "child too narrow":
					require.False(t, plan.Runnable())
					require.False(t, a.Transform == shapeRemap && a.Problem == "")
				case tc.name == "safe":
					require.True(t, plan.Runnable())
					require.Equal(t, shapeRemap, a.Transform)
				default:
					require.True(t, plan.Runnable(), DescribeProblems(plan.Problems))
					require.Equal(t, "string_remap", a.Transform)
					require.False(t, dpFind(t, as, "public.leaf."+tc.leaf).KeptFacts().CharacterKinds)
				}
			}
		})
	}
}

func TestShapeLinkGroups(t *testing.T) {
	k, err := NewKeyFromBytes([]byte("shape test project key"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name, first, last string
		match             bool
	}{
		{"independent", "sku", "item_ref", false}, {"declared", "code", "p_ref", true},
		{"chain", "code", "upstream", true}, {"same", "status", "status", false},
		{"convention", "code", "customer_code", false}, {"near", "code", "customer_codes", false},
		{"explicit", "serial", "item_ref", true}, {"sensitive", "medication", "profile_text", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, c, m := shapeTable("customers", tc.first), shapeTable("orders", tc.last), shapeTable("middle", "foreign_ref")
			var rules []Rule
			switch tc.name {
			case "declared":
				joinShapeKey(&p, &c, "a")
			case "chain":
				joinShapeKey(&p, &m, "a")
				joinShapeKey(&m, &c, "a")
			case "explicit", "sensitive":
				rules = []Rule{dpRule(p.Name, tc.first, shapeRemap, "common"), dpRule(c.Name, tc.last, shapeRemap, "common")}
			}
			as := dpAssign(t, []Table{c, m, p}, rules, true)
			a, b := dpFind(t, as, p.String()+"."+tc.first), dpFind(t, as, c.String()+"."+tc.last)
			if tc.name == "sensitive" {
				require.Equal(t, "nullify", a.Transform)
			} else {
				require.Equal(t, shapeRemap, a.Transform)
			}
			require.Equal(t, shapeRemap, b.Transform)
			require.NotEmpty(t, b.Link)
			require.Equal(t, tc.match, a.Link == b.Link)
			if tc.name == "chain" {
				require.Equal(t, a.Link, dpFind(t, as, "public.middle.foreign_ref").Link)
			}
			if tc.name == "explicit" {
				require.Equal(t, "common", b.Link)
			}
			if tc.name == "sensitive" {
				return
			}
			tr, _ := Lookup(shapeRemap)
			value := "SAMPLE-4428"
			x, err := tr.Apply(k, Column{Link: a.Link}, &value)
			require.NoError(t, err)
			y, err := tr.Apply(k, Column{Link: b.Link}, &value)
			require.NoError(t, err)
			require.Equal(t, tc.match, *x == *y)
		})
	}
}

func TestShapeNamesStaySeparateAfterDraft(t *testing.T) {
	p, m, c := shapeTable("customers", "code"), shapeTable("orders", "customer_code"), shapeTable("archive", "customer_code")
	for _, tables := range [][]Table{{p, m, c}, {c, m, p}} {
		as := dpAssign(t, tables, nil, true)
		require.NotEmpty(t, as[0].Link)
		require.NotEqual(t, as[0].Link, as[1].Link)
		require.NotEqual(t, as[0].Link, as[2].Link)
		require.NotEqual(t, as[1].Link, as[2].Link)
		rules := DraftRules(tables, as)
		for _, r := range rules {
			require.Empty(t, r.Link, "do not write an implicit mapping as a shared link")
		}
		again := dpAssign(t, tables, rules, true)
		for i := range as {
			require.Equal(t, as[i].Link, again[i].Link)
		}
	}
}
