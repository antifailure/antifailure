package masking

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBusinessPrefix(t *testing.T) {
	for _, tc := range []struct {
		want  bool
		words string
	}{
		{true, "PO inv ORD so TKT job SKU ref TX"},
		{false, "HIV dui CA dx DEBT PIN ann XYZ Po POX"},
	} {
		for _, word := range strings.Fields(tc.words) {
			require.Equal(t, tc.want, businessPrefix(word), word)
		}
	}
}

func TestCodePrefixCycle(t *testing.T) {
	key, err := NewKeyFromBytes([]byte("test-code-prefix-key"))
	require.NoError(t, err)
	tr, _ := Lookup(shapeRemap)
	for _, tc := range []struct {
		prefix, start string
		size          int
	}{
		{"PO", "PO-0", 10}, {"inv", "inv00", 100}, {"SKU", "SKU#0/0", 100},
	} {
		c := Column{Link: "orders", codePrefix: tc.prefix}
		seen := map[string]bool{}
		v := tc.start
		for range tc.size {
			require.False(t, seen[v], v)
			seen[v] = true
			out, err := tr.Apply(key, c, &v)
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(*out, tc.prefix))
			require.Equal(t, codePattern(tc.start), codePattern(*out))
			require.NotEqual(t, v, *out)
			v = *out
		}
		require.Equal(t, tc.start, v)
	}
}

func TestCodePrefixFallback(t *testing.T) {
	key, err := NewKeyFromBytes([]byte("test-code-prefix-key"))
	require.NoError(t, err)
	tr, _ := Lookup(shapeRemap)
	c := Column{Link: "orders", codePrefix: "po"}
	for _, in := range []string{"po-17-draft", "po-411111111111-1111", "poy1", "PO-1", "INV-1", "0"} {
		out, err := tr.Apply(key, c, &in)
		require.NoError(t, err)
		require.Regexp(t, "^[a-z]{16}$", *out)
		require.NotEqual(t, "po", (*out)[:2])
	}
	// Force a clash with the first draw, independent of the test key.
	in := "draft"
	old, err := tr.Apply(key, Column{Link: c.Link}, &in)
	require.NoError(t, err)
	c.codePrefix = (*old)[:2]
	out, err := tr.Apply(key, c, &in)
	require.NoError(t, err)
	require.NotEqual(t, c.codePrefix, (*out)[:2])
}
