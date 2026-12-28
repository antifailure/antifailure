package masking

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The rule for the keys wins as the first rule, also against one that names a type.
func TestKeepLine_WinsAsTheFirstRule(t *testing.T) {
	table := Table{Schema: "public", Name: "people", Columns: []ColumnInfo{{Name: "phone", Type: "text"}}}
	broad := Rule{Table: "peop*", Column: "phone", Type: "text", Transform: "phone", Why: "a shortcut"}
	assign := func(rules ...Rule) Assignment {
		set, err := NewRuleSet(rules)
		require.NoError(t, err)
		return set.Assign([]Table{table})[0]
	}
	a := assign(broad)
	a.FromDefault = true // The whole rule is printed only for a column that a built in rule decides.
	var added []Rule
	require.NoError(t, yaml.Unmarshal([]byte(a.keepLine()), &added), a.keepLine())
	require.False(t, assign(broad).KeepKeys)
	require.True(t, assign(append(added, broad)...).KeepKeys)
}
