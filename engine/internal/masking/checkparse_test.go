package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestEnumeratedColumn(t *testing.T) {
	tests := []struct {
		name     string
		def      string
		wantCol  string
		wantOK   bool
		wantEnum bool // for Enumerates method
	}{
		{
			name:     "simple ANY ARRAY",
			def:      "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])))",
			wantCol:  "status",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "Postgres printed form with casts",
			def:      "CHECK (((status)::text = ANY ((ARRAY['a'::character varying, 'b'::character varying])::text[])))",
			wantCol:  "status",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "numbers true",
			def:      "CHECK ((n = ANY (ARRAY[1, 2, 3])))",
			wantCol:  "n",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "negative number true",
			def:      "CHECK ((n = ANY (ARRAY[-1, -2, -3])))",
			wantCol:  "n",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "NOT VALID suffix true",
			def:      "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text]))) NOT VALID",
			wantCol:  "status",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "quoted identifier column true",
			def:      `CHECK (("status" = ANY (ARRAY['a'::text, 'b'::text])))`,
			wantCol:  "status",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "position IN email false",
			def:      "CHECK ((position('@'::text IN (email)) > 0))",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "OR with IS NULL false",
			def:      "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])) OR (status IS NULL))",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "AND with length false",
			def:      "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])) AND (length(status) > 1))",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "literal contains ANY ARRAY text true",
			def:      "CHECK ((note = ANY (ARRAY['= ANY (ARRAY[x'::text])))",
			wantCol:  "note",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "LIKE ANY false",
			def:      "CHECK ((note ~~ ANY (ARRAY['a%'::text])))",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "nested parentheses with casts true",
			def:      "CHECK (((status)::text = ANY ((ARRAY['a'::character varying])::text[])))",
			wantCol:  "status",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "extra nested parentheses true",
			def:      "CHECK ((((status = ANY (ARRAY['a'::text])))))",
			wantCol:  "status",
			wantOK:   true,
			wantEnum: true,
		},
		{
			name:     "unbalanced parentheses false",
			def:      "CHECK ((status = ANY (ARRAY['a'::text]))",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "second column as word not literal false",
			def:      "CHECK ((a = ANY (ARRAY[b])))",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "unterminated quote false",
			def:      "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text]",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
		{
			name:     "trailing tokens after a balanced shape",
			def:      "CHECK ((status = ANY (ARRAY['a'::text]))) OR true",
			wantCol:  "",
			wantOK:   false,
			wantEnum: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotCol, gotOK := masking.EnumeratedColumn(tc.def)
			require.Equal(t, tc.wantOK, gotOK, "EnumeratedColumn ok")
			if tc.wantOK {
				require.Equal(t, tc.wantCol, gotCol, "EnumeratedColumn column")
			}

			// Also test the Enumerates method
			check := masking.Check{
				Name:       "test_check",
				Definition: tc.def,
				Columns:    []string{tc.wantCol},
			}
			gotEnum := check.Enumerates(tc.wantCol)
			require.Equal(t, tc.wantEnum, gotEnum, "Enumerates(%q)", tc.wantCol)
		})
	}
}

func TestCheckMentionsNull(t *testing.T) {
	tests := []struct {
		name     string
		def      string
		wantNull bool
	}{
		{
			name:     "IS NOT NULL true",
			def:      "CHECK ((status IS NOT NULL))",
			wantNull: true,
		},
		{
			name:     "COALESCE true",
			def:      "CHECK ((COALESCE(status, 'x') = 'y'))",
			wantNull: true,
		},
		{
			name:     "NULLIF true",
			def:      "CHECK ((NULLIF(status, 'x') IS NOT NULL))",
			wantNull: true,
		},
		{
			name:     "DISTINCT true",
			def:      "CHECK ((status IS DISTINCT FROM NULL))",
			wantNull: true,
		},
		{
			name:     "literal NULL string false",
			def:      "CHECK ((status <> 'NULL'))",
			wantNull: false,
		},
		{
			name:     "quoted identifier null false",
			def:      `CHECK (("null" = 'x'))`,
			wantNull: false,
		},
		{
			name:     "unterminated quote true (fail closed)",
			def:      "CHECK ((status = 'x",
			wantNull: true,
		},
		{
			name:     "E string not supported true (fail closed)",
			def:      "CHECK ((status = E'NULL'))",
			wantNull: true,
		},
		{
			name:     "NULL as word true",
			def:      "CHECK ((status IS NULL))",
			wantNull: true,
		},
		{
			name:     "IS TRUE true",
			def:      "CHECK ((flag IS TRUE))",
			wantNull: true,
		},
		{
			name:     "IS NOT TRUE true",
			def:      "CHECK ((flag IS NOT TRUE))",
			wantNull: true,
		},
		{
			name:     "IS DISTINCT FROM true",
			def:      "CHECK ((x IS DISTINCT FROM 'a'::text))",
			wantNull: true,
		},
		{
			name:     "word contains IS but not as whole word false",
			def:      "CHECK ((this_col > 1))",
			wantNull: false,
		},
		{
			name:     "word contains NULL but not as whole word false",
			def:      "CHECK ((nullable_flag > 1))",
			wantNull: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := masking.CheckMentionsNull(tc.def)
			require.Equal(t, tc.wantNull, got, "CheckMentionsNull(%q)", tc.def)
		})
	}
}
