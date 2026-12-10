package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestCheck_EnumeratesRequiresTheDefinitionToNameThatColumn(t *testing.T) {
	tests := []struct {
		name     string
		check    masking.Check
		column   string
		wantEnum bool
	}{
		{
			name: "catalog says status but definition enumerates other column",
			check: masking.Check{
				Name:       "c",
				Definition: "CHECK ((other = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"status"},
			},
			column:   "status",
			wantEnum: false,
		},
		{
			name: "catalog and definition both name status",
			check: masking.Check{
				Name:       "c",
				Definition: "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"status"},
			},
			column:   "status",
			wantEnum: true,
		},
		{
			name: "quoted identifier Mixed Case",
			check: masking.Check{
				Name:       "c",
				Definition: `CHECK (("Mixed Case" = ANY (ARRAY['a'::text])))`,
				Columns:    []string{"Mixed Case"},
			},
			column:   "Mixed Case",
			wantEnum: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotEnum := tc.check.Enumerates(tc.column)
			require.Equal(t, tc.wantEnum, gotEnum, "Enumerates(%q)", tc.column)
		})
	}
}
