package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// slowSource is a store whose time is up after some rows.
type slowSource struct{ before, rows int }

func (slowSource) Engine() string { return "postgres" }
func (slowSource) Columns(context.Context) ([]Column, error) {
	return []Column{{Schema: "public", Table: "late", Name: "who", Type: "text"}, {Schema: "public", Table: "late", Name: "c1", Type: "text"}}, nil
}

func (s slowSource) Sample(_ context.Context, c Column, limit int, yield func(Row) error) error {
	for i := range min(s.rows, limit) {
		value := "k7" // The first rows hold nobody.
		if c.Name == "who" && i >= 100 {
			value = fmt.Sprintf("Maria Quennel%c", 'a'+i%26)
		}
		if err := yield(Row{[]byte(value)}); err != nil {
			return err
		}
	}
	return nil
}

func (s slowSource) readWithin(ctx context.Context, c Column, _ time.Duration, yield func(Row) error) error {
	if err := s.Sample(ctx, c, s.before, yield); err != nil {
		return err
	}
	return errTimeUp
}

// A slow table must not be judged from fewer rows than any other column gets.
func TestScan_ReadsAtLeastTheOrdinarySampleOfAKeptColumn(t *testing.T) {
	for _, tc := range []struct {
		before, rows, read int
		all                bool
	}{
		{before: 1, rows: 9000, read: DefaultSampleSize},
		{before: 100, rows: 9000, read: DefaultSampleSize},
		{before: 1900, rows: 9000, read: DefaultSampleSize},
		{before: 5000, rows: 9000, read: 5000},
		{before: 1, rows: 1500, read: 1500, all: true},
	} {
		report, err := ScanSource(context.Background(), slowSource{tc.before, tc.rows}, Options{Masked: &Masked{Kept: map[string]Original{"public.late.who": {}, "public.late.c1": {}}}})
		require.NoError(t, err)
		require.Len(t, report.Findings, 1, "%+v", tc)
		require.Equal(t, LooksPerson, report.Findings[0].Detector)
		require.Equal(t, tc.read, report.Findings[0].Read)
		require.Equal(t, tc.read-100, report.Findings[0].Rows, "the counters start anew")
		if tc.all {
			require.Empty(t, report.Kept)
			continue
		}
		require.Equal(t, []KeptColumn{{Schema: "public", Table: "late", Column: "c1", Read: tc.read}}, report.Kept, "read in part, so it is named")
	}
}

// oneColumn is a store with one column.
type oneColumn struct{ kind, value string }

func (oneColumn) Engine() string { return "postgres" }
func (o oneColumn) Columns(context.Context) ([]Column, error) {
	return []Column{{Schema: "public", Table: "t1", Name: "c1", Type: o.kind}}, nil
}

func (o oneColumn) Sample(_ context.Context, _ Column, _ int, yield func(Row) error) error {
	return yield(Row{[]byte(o.value)})
}

// What was not taken apart is said, and never passed as looked at.
func TestScan_NamesAKeptColumnItCouldNotLookInto(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 12) + `1` + strings.Repeat("}", 12)
	inText := "7"
	for range 6 {
		b, _ := json.Marshal([]string{inText})
		inText = string(b)
	}
	for _, tc := range []struct {
		kind, value string
		named       bool
	}{
		{"jsonb", deep, true},
		{"text", inText, true},
		{"jsonb", `["k7"` + strings.Repeat(" ", maxInside) + `]`, true},
		{"USER-DEFINED", `("Maria Quennel",3)`, true},
		{"ARRAY", `{NULL,"(\"Maria Quennel\",3)"}`, true},
		{"ARRAY", `{"{\"a\": oh"}`, true},
		{"ARRAY", `{"[k7"}`, true},
		{"ARRAY", `{"{\"a\": \"k7\"}","[7]"}`, false},
		{"Array(String)", `['Maria Quennel']`, true},
		{"Tuple(String, UInt8)", `('Maria Quennel',3)`, true},
		{"bytea", "Maria Quennel", true},
		{"jsonb", `{"a":{"b":["k7"]}}`, false},
		{"USER-DEFINED", "k7", false},
		{"ARRAY", `{k7,k8}`, false},
		{"text", "(k7)", false},
	} {
		report, err := ScanSource(context.Background(), oneColumn{tc.kind, tc.value}, Options{Masked: &Masked{Kept: map[string]Original{"public.t1.c1": {}}}})
		require.NoError(t, err)
		require.Empty(t, report.Findings, "%s %.40s", tc.kind, tc.value)
		require.Equal(t, tc.named, len(report.Kept) == 1, "%s %.40s", tc.kind, tc.value)
		if tc.named {
			require.True(t, report.Kept[0].Cut)
			require.Contains(t, report.Kept[0].String(), "Names were not looked for in all of it")
		}
	}
}

// barcodes is a store where some codes look like something else.
type barcodes struct{ at, rows int }

func (barcodes) Engine() string { return "postgres" }
func (barcodes) Columns(context.Context) ([]Column, error) {
	return []Column{{Schema: "public", Table: "products", Name: "barcode", Type: "text"}}, nil
}

func (b barcodes) Sample(_ context.Context, _ Column, limit int, yield func(Row) error) error {
	for i := range min(b.rows, limit) {
		value := fmt.Sprintf("k%d", i)
		if i >= b.at && i < b.at+3 {
			value = "4111111111111111"
		}
		if err := yield(Row{[]byte(value)}); err != nil {
			return err
		}
	}
	return nil
}

func (b barcodes) readWithin(ctx context.Context, c Column, _ time.Duration, yield func(Row) error) error {
	return b.Sample(ctx, c, b.rows, yield)
}

// How far the time reaches must not decide whether a copy is refused.
func TestScan_RefusesOnlyForTheFirstRowsWhatAnyColumnIsRefusedFor(t *testing.T) {
	for _, decided := range []bool{false, true} {
		masked := &Masked{Kept: map[string]Original{"public.products.barcode": {Decided: decided}}}
		scan := func(at int) Report {
			report, err := ScanSource(context.Background(), barcodes{at, 5000}, Options{Masked: masked})
			require.NoError(t, err)
			return report
		}
		late := scan(DefaultSampleSize)
		require.Empty(t, late.Findings)
		require.Len(t, late.Kept, 1)
		require.Equal(t, map[string]int{"payment-card": 3}, late.Kept[0].Later)
		require.Contains(t, late.Kept[0].String(), "Further on, a value looks like a payment card number (3 in all)")
		early := scan(DefaultSampleSize - 1)
		require.Len(t, early.Findings, 1)
		require.Equal(t, "payment-card", early.Findings[0].Detector)
		require.Equal(t, 1, early.Findings[0].Rows)
		require.Equal(t, map[string]int{"payment-card": 2}, early.Kept[0].Later)
	}
}

// A column that is refused for names says what else is in it.
func TestJudgeKept_ARefusedColumnStillListsWhatElseIsInIt(t *testing.T) {
	s := &Shape{later: map[string]int{"email": 1}}
	s.Add("Maria Quennel")
	s.Add("Peter Marrable")
	var r Report
	require.Len(t, r.judgeKept(Column{Schema: "public", Table: "people", Name: "name"}, s, 2, true, Original{}), 1)
	require.Len(t, r.Kept, 1)
}
