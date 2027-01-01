package masking_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func BenchmarkTextReplacements(b *testing.B) {
	key := testKey(b)
	for _, name := range []string{shapeMode, "string_remap", "string_fpe"} {
		tr, ok := masking.Lookup(name)
		if !ok {
			b.Fatal("missing transform", name)
		}
		column := masking.Column{Link: name}
		for _, width := range []int{12, 40, 200} {
			b.Run(fmt.Sprintf("%s/%d", name, width), func(b *testing.B) {
				input := strings.Repeat("Ab7-", width/4)
				b.ReportAllocs()
				b.SetBytes(int64(len(input)))
				for b.Loop() {
					if _, err := tr.Apply(key, column, &input); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
