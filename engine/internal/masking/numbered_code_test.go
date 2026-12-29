package masking

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNumberedCodeGrammar(t *testing.T) {
	for _, code := range []string{"0", "100234", "INV-0042", "2024/0017", "ord_991-2", "ABCDEF#123456789012/123456", "abcdef1", "A/1-2", "#1", "-1"} {
		require.True(t, numberedCode.MatchString(code), code)
	}
	for _, other := range []string{"", "PO", "Ab1", "aB1", "abcdefg1", "1234567890123", "1/1234567", "A--1", "A1_", "A1_2", "A1#2", "A1/2/3", "1A", "1a2", "PO-17-draft", "a.1", "1:2", "+1", " 1", "1 ", "1\n", "Ａ1", "A١", "1４"} {
		require.False(t, numberedCode.MatchString(other), other)
	}
}

func TestNumberedCodeSampleReplacementFits(t *testing.T) {
	rs, err := NewRuleSet(nil)
	require.NoError(t, err)
	for _, tc := range []struct {
		typ, want        string
		nullable, unique bool
	}{
		{"varchar(15)", "nullify", true, false},
		{"character(3)", "free_text", false, false},
		{"character varying(15)", "", true, true},
		{"varchar(16)", shapeRemap, true, true},
		{"char(16)", shapeRemap, false, false},
	} {
		col := ColumnInfo{Name: "serial", Type: "text", SQLType: tc.typ, Nullable: tc.nullable, Unique: tc.unique}
		table := Table{Schema: "public", Name: "items", Columns: []ColumnInfo{col}}
		a := rs.Probing(shapeTestProbe{}).Assign([]Table{table})[0]
		require.Equal(t, tc.want, a.Transform, tc.typ)
		require.Equal(t, tc.want == "", a.Problem != "", tc.typ)
	}
	// A stale width or inconsistent probe must fail before the writer.
	table := shapeTable("items", "serial")
	table.Columns[0].SQLType = "varchar(16)"
	probe := overWidthProbe{}
	a := rs.Probing(probe).Assign([]Table{table})[0]
	require.Equal(t, "nullify", a.Transform)
}

type overWidthProbe struct{ shapeTestProbe }

func (overWidthProbe) Sample(ctx context.Context, table Table, col ColumnInfo, n int) ([]*string, error) {
	values, err := (shapeTestProbe{}).Sample(ctx, table, col, n)
	values[len(values)-1] = str("ABCDEF/1234567890")
	return values, err
}

func TestOrdinaryWordsDefaultsVersion(t *testing.T) {
	require.Equal(t, 6, DefaultsVersion)
}
