package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// What was not looked at is never called unchanged.
func TestValues_WithoutADatabaseSayNothingWasCompared(t *testing.T) {
	before := held(9, 9)
	before.snap.tables[0].columns[0].key = true
	v := NewValues(nil)
	v.Keep(t.Context(), before)
	v.Compare(t.Context(), held(9, 9))
	r := CompareStarts([]*Records{before}, held(9, 9), v, nil)
	require.Equal(t, []string{"Not checked: changed values in public.orders, because the database could not be reached."}, r.RecordNotes)
}
