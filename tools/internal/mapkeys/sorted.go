// Package mapkeys gives repository checks a stable order for diagnostics and generated output.
package mapkeys

import "slices"

// Sorted returns a non-nil slice of keys in lexical order.
func Sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
