package masking

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func referenced(col ColumnInfo) Table {
	return Table{Schema: "public", Name: "people", Columns: []ColumnInfo{col}, ReferencedBy: []Reference{{
		Constraint: "kids_fk", Child: "public.kids", ChildColumns: []string{"person"},
		ParentColumns: []string{col.Name}, OnUpdate: "a", OnDelete: "a",
	}}}
}

// Only a column nothing recognised, of a surrogate key's type, is quietly left
// out of a rewrite the database cannot carry out; it stays on the copied
// unchanged list, so the verifier and the attestation still see it.
func TestAReferencedSurrogateKeyIsKeptAndListed(t *testing.T) {
	col := ColumnInfo{Name: "ref", Type: "uuid", SQLType: "uuid"}
	a := Assignment{Table: referenced(col), Column: col, Transform: "hash_hex", FromDefault: true, Unmatched: true}
	got := adaptToReferences(a)
	require.Empty(t, got.Transform)
	require.Empty(t, got.Problem)
	require.True(t, got.Unmatched, "still in the copied unchanged list")
	require.False(t, got.Matched, "never marked as decided")
	require.Contains(t, got.Why, "kids_fk")
}

// A column a built in rule recognised as personal data is never kept for you.
func TestAReferencedSensitiveColumnIsAProblemNotAKeep(t *testing.T) {
	col := ColumnInfo{Name: "email", Type: "text", SQLType: "text"}
	a := Assignment{Table: referenced(col), Column: col, Transform: "email", FromDefault: true, Matched: true}
	got := adaptToReferences(a)
	require.Equal(t, "email", got.Transform, "not turned into preserve")
	require.NotEmpty(t, got.Problem)
	require.Contains(t, got.Problem, "kids_fk")

	// Unrecognised text, emptied by the fail closed default, is refused too.
	text := ColumnInfo{Name: "handle", Type: "text", SQLType: "text", Nullable: true}
	b := Assignment{Table: referenced(text), Column: text, Transform: "nullify", FromDefault: true, Unmatched: true}
	require.NotEmpty(t, adaptToReferences(b).Problem)
}

func TestATokenOnATriggerGuardedTableIsAProblemNotAKeep(t *testing.T) {
	col := ColumnInfo{Name: "token", Type: "text", SQLType: "text"}
	tbl := Table{Schema: "public", Name: "sessions", Columns: []ColumnInfo{col},
		UpdateTriggers: []string{"guard"}, Owner: "platform_admin"}
	a := Assignment{Table: tbl, Column: col, Transform: "hash_hex", FromDefault: true, Matched: true}
	got := adaptToTriggers(a)
	require.Equal(t, "hash_hex", got.Transform)
	require.False(t, got.Matched && got.Transform == PreserveTransform)
	require.Contains(t, got.Problem, "platform_admin")
	require.Contains(t, got.Problem, "guard")

	id := ColumnInfo{Name: "ref", Type: "uuid", SQLType: "uuid"}
	tbl.Columns = []ColumnInfo{id}
	k := adaptToTriggers(Assignment{Table: tbl, Column: id, Transform: "hash_hex", FromDefault: true, Unmatched: true})
	require.Empty(t, k.Problem)
	require.Empty(t, k.Transform)
	require.True(t, k.Unmatched)
}

// A uuid a rule recognised (a token, an identifier of a person) is not a
// surrogate key: the type alone does not make it safe to keep.
func TestARecognisedUUIDIsNotKeptForYou(t *testing.T) {
	col := ColumnInfo{Name: "lease_token", Type: "uuid", SQLType: "uuid"}
	a := Assignment{Table: referenced(col), Column: col, Transform: "uuid_remap", FromDefault: true, Matched: true}
	got := adaptToReferences(a)
	require.NotEmpty(t, got.Problem)
	require.Equal(t, "uuid_remap", got.Transform)
}
