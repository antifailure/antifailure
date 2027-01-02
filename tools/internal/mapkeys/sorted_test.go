package mapkeys

import (
	"slices"
	"testing"
)

func TestSorted(t *testing.T) {
	if got := Sorted(map[string]any(nil)); got == nil || len(got) != 0 {
		t.Fatalf("nil input: got %#v, want an empty slice", got)
	}
	got := Sorted(map[string]bool{"b": true, "A": false, "a": true, "": false})
	if !slices.Equal(got, []string{"", "A", "a", "b"}) {
		t.Fatalf("keys out of order or missing: %q", got)
	}
}
