package shard

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

func TestWeight(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pkg      string
		expected int
	}{
		{"known package", "github.com/antifailure/antifailure/engine/internal/masking", 514},
		{"unknown package", "github.com/example/unknown", DefaultWeight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Weight(tc.pkg); got != tc.expected {
				t.Fatalf("Weight(%q) = %d, want %d", tc.pkg, got, tc.expected)
			}
		})
	}
}

func TestWeightsEmbeddedFileParses(t *testing.T) {
	// Force the one-time parse of the embedded weights.json.
	if got := Weight("github.com/example/does-not-matter"); got != DefaultWeight {
		t.Fatalf("Weight(unknown) = %d, want %d", got, DefaultWeight)
	}
	if len(weights) <= 90 {
		t.Fatalf("embedded weights.json has %d entries, want more than 90", len(weights))
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    string
		wantSpec Spec
		wantOk   bool
		wantErr  string
	}{
		{"empty", "", Spec{}, false, ""},
		{"valid 1 of 1", "1/1", Spec{1, 1}, true, ""},
		{"valid 3 of 8", "3/8", Spec{3, 8}, true, ""},
		{"valid 8 of 8", "8/8", Spec{8, 8}, true, ""},
		{"index zero", "0/5", Spec{}, false, "index must be at least 1"},
		{"total zero", "3/0", Spec{}, false, "total must be at least 1"},
		{"index exceeds total", "5/4", Spec{}, false, "index 5 exceeds total 4"},
		{"not two parts", "3", Spec{}, false, "must be I/N"},
		{"not two parts slash", "1/2/3", Spec{}, false, "must be I/N"},
		{"non int index", "a/5", Spec{}, false, "invalid index"},
		{"non int total", "3/b", Spec{}, false, "invalid total"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotSpec, gotOk, gotErr := Parse(tc.input)
			if tc.wantErr != "" {
				if gotErr == nil || !strings.Contains(gotErr.Error(), tc.wantErr) {
					t.Fatalf("Parse(%q) error = %v, want error containing %q", tc.input, gotErr, tc.wantErr)
				}
				return
			}
			if gotErr != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", tc.input, gotErr)
			}
			if gotOk != tc.wantOk {
				t.Fatalf("Parse(%q) ok = %v, want %v", tc.input, gotOk, tc.wantOk)
			}
			if !reflect.DeepEqual(gotSpec, tc.wantSpec) {
				t.Fatalf("Parse(%q) spec = %+v, want %+v", tc.input, gotSpec, tc.wantSpec)
			}
		})
	}
}

func TestPartitionBasic(t *testing.T) {
	items := []string{"a", "b", "c", "d"}
	weights := map[string]int{"a": 10, "b": 20, "c": 30, "d": 40}
	parts := Partition(items, func(s string) int { return weights[s] }, 2)
	if len(parts) != 2 {
		t.Fatalf("got %d parts, want 2", len(parts))
	}
	all := append(parts[0], parts[1]...)
	sortStrings(all)
	sortStrings(items)
	if !reflect.DeepEqual(all, items) {
		t.Fatalf("partition dropped/duplicated: got %v, want %v", all, items)
	}
}

func TestPartitionDeterministic(t *testing.T) {
	items := []string{"a", "b", "c", "d", "e", "f"}
	weights := map[string]int{"a": 10, "b": 20, "c": 30, "d": 40, "e": 50, "f": 60}
	var prev [][]string
	for i := 0; i < 10; i++ {
		parts := Partition(items, func(s string) int { return weights[s] }, 3)
		for j := range parts {
			sortStrings(parts[j])
		}
		if i == 0 {
			prev = parts
			continue
		}
		if !reflect.DeepEqual(parts, prev) {
			t.Fatalf("run %d differs from run 0: %v vs %v", i, parts, prev)
		}
	}
}

func TestPartitionNoDropOrDuplicate(t *testing.T) {
	f := func(items []string, bins int) bool {
		if bins < 1 || bins > 10 || len(items) == 0 || len(items) > 50 {
			return true
		}
		weights := make(map[string]int)
		for i, item := range items {
			weights[item] = i + 1
		}
		parts := Partition(items, func(s string) int { return weights[s] }, bins)
		all := make([]string, 0, len(items))
		for _, p := range parts {
			all = append(all, p...)
		}
		sortStrings(all)
		sortStrings(items)
		return reflect.DeepEqual(all, items)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatal(err)
	}
}

func TestPartitionLoadBalance(t *testing.T) {
	f := func(items []string, bins int) bool {
		if bins < 1 || bins > 10 || len(items) == 0 || len(items) > 50 {
			return true
		}
		weights := make(map[string]int)
		for i, item := range items {
			weights[item] = (i % 100) + 1
		}
		parts := Partition(items, func(s string) int { return weights[s] }, bins)
		total := 0
		maxItem := 0
		for _, item := range items {
			w := weights[item]
			total += w
			if w > maxItem {
				maxItem = w
			}
		}
		avg := float64(total) / float64(bins)
		for _, p := range parts {
			load := 0
			for _, item := range p {
				load += weights[item]
			}
			if float64(load) > avg+float64(maxItem)+1e-9 {
				return false
			}
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatal(err)
	}
}

func TestPartitionBinsLessThanOne(t *testing.T) {
	if parts := Partition([]string{"a"}, func(string) int { return 1 }, 0); parts != nil {
		t.Fatal("bins < 1 should return nil")
	}
	if parts := Partition([]string{"a"}, func(string) int { return 1 }, -1); parts != nil {
		t.Fatal("bins < 1 should return nil")
	}
}

func TestPartitionEmptyItems(t *testing.T) {
	parts := Partition([]string{}, func(string) int { return 1 }, 3)
	if len(parts) != 3 {
		t.Fatalf("got %d parts, want 3", len(parts))
	}
	for _, p := range parts {
		if len(p) != 0 {
			t.Fatalf("empty items should produce empty bins: %v", parts)
		}
	}
}

func TestCheck(t *testing.T) {
	universe := []string{"a", "b", "c", "d"}
	pass := [][]string{{"a", "b"}, {"c", "d"}}
	if err := Check(universe, pass); err != nil {
		t.Fatalf("valid partition failed: %v", err)
	}

	missing := [][]string{{"a", "b"}, {"c"}}
	if err := Check(universe, missing); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing item not detected: %v", err)
	}

	duplicate := [][]string{{"a", "b"}, {"b", "c"}, {"d"}}
	if err := Check(universe, duplicate); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate item not detected: %v", err)
	}

	unknown := [][]string{{"a", "b"}, {"c", "d"}, {"x"}}
	if err := Check(universe, unknown); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown item not detected: %v", err)
	}

	emptyUniverse := []string{}
	if err := Check(emptyUniverse, [][]string{{}}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty universe not detected: %v", err)
	}
}

func TestCheckErrorMessages(t *testing.T) {
	universe := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
	parts := [][]string{{"a", "b", "c", "d", "e", "f"}, {"g", "h", "i", "j"}}
	err := Check(universe, parts)
	if err == nil {
		t.Fatal("expected error for missing item")
	}
	if !strings.Contains(err.Error(), "missing 1 package") {
		t.Fatalf("error should mention missing count: %v", err)
	}

	parts2 := [][]string{{"a", "b", "c"}, {"c", "d", "e"}}
	err = Check(universe[:5], parts2)
	if err == nil {
		t.Fatal("expected error for duplicate")
	}
	if !strings.Contains(err.Error(), "duplicate 1 package") {
		t.Fatalf("error should mention duplicate count: %v", err)
	}
}

func TestWriteReport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.txt")
	spec := Spec{Index: 2, Total: 5}
	pkgs := []string{"pkg1", "pkg2"}
	if err := WriteReport(path, spec, pkgs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	expected := "shard 2/5\npkg1\npkg2\n"
	if string(data) != expected {
		t.Fatalf("report content mismatch:\ngot:\n%s\nwant:\n%s", data, expected)
	}
}

func TestWriteReportCreatesParentDirs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "dir", "report.txt")
	spec := Spec{Index: 1, Total: 1}
	pkgs := []string{"pkg"}
	if err := WriteReport(path, spec, pkgs); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "shard 1/1") {
		t.Fatalf("report not written: %s", data)
	}
}

func TestVerifyReportsPass(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	reports := []struct {
		name string
		spec Spec
		pkgs []string
	}{
		{"1.txt", Spec{1, 2}, []string{"a", "b"}},
		{"2.txt", Spec{2, 2}, []string{"c", "d"}},
	}
	for _, r := range reports {
		path := filepath.Join(dir, r.name)
		if err := WriteReport(path, r.spec, r.pkgs); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := VerifyReports(dir, universe); err != nil {
		t.Fatalf("valid reports failed: %v", err)
	}
}

func TestVerifyReportsMissingShard(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	if err := WriteReport(filepath.Join(dir, "1.txt"), Spec{1, 2}, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReports(dir, universe); err == nil || !strings.Contains(err.Error(), "expected 2 shards, found 1") {
		t.Fatalf("missing shard not detected: %v", err)
	}
}

func TestVerifyReportsDuplicateShard(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	if err := WriteReport(filepath.Join(dir, "1.txt"), Spec{1, 2}, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(filepath.Join(dir, "2.txt"), Spec{1, 2}, []string{"c", "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReports(dir, universe); err == nil || !strings.Contains(err.Error(), "duplicate shard 1") {
		t.Fatalf("duplicate shard not detected: %v", err)
	}
}

func TestVerifyReportsDisagreeingTotal(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	if err := WriteReport(filepath.Join(dir, "1.txt"), Spec{1, 2}, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(filepath.Join(dir, "2.txt"), Spec{2, 3}, []string{"c", "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReports(dir, universe); err == nil || !strings.Contains(err.Error(), "disagrees with first report total") {
		t.Fatalf("disagreeing total not detected: %v", err)
	}
}

func TestVerifyReportsPackageInNoReport(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	if err := WriteReport(filepath.Join(dir, "1.txt"), Spec{1, 2}, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(filepath.Join(dir, "2.txt"), Spec{2, 2}, []string{"c"}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReports(dir, universe); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("package in no report not detected: %v", err)
	}
}

func TestVerifyReportsPackageInTwoReports(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	if err := WriteReport(filepath.Join(dir, "1.txt"), Spec{1, 2}, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(filepath.Join(dir, "2.txt"), Spec{2, 2}, []string{"b", "c", "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReports(dir, universe); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("package in two reports not detected: %v", err)
	}
}

func TestVerifyReportsUnknownPackage(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"a", "b", "c", "d"}
	if err := WriteReport(filepath.Join(dir, "1.txt"), Spec{1, 2}, []string{"a", "b", "x"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteReport(filepath.Join(dir, "2.txt"), Spec{2, 2}, []string{"c", "d"}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReports(dir, universe); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("unknown package not detected: %v", err)
	}
}

func TestVerifyReportsEmptyDir(t *testing.T) {
	dir := t.TempDir()
	if _, err := VerifyReports(dir, []string{"a"}); err == nil || !strings.Contains(err.Error(), "no report files") {
		t.Fatalf("empty dir not detected: %v", err)
	}
}

func TestVerifyReportsMissingDir(t *testing.T) {
	if _, err := VerifyReports("/nonexistent/path/12345", []string{"a"}); err == nil || !strings.Contains(err.Error(), "read report dir") {
		t.Fatalf("missing dir not detected: %v", err)
	}
}

// TestCheckOverFiveReportsTrueCount lists at most 5 names but counts every
// problem, so more than 5 problems still reports the true count.
func TestCheckOverFiveReportsTrueCount(t *testing.T) {
	universe := []string{"a", "b", "c", "d", "e", "f", "g"}
	parts := [][]string{
		{"a", "b", "x1", "x2", "x3", "x4", "x5", "x6", "x7"},
		{"c", "d"},
	}
	err := Check(universe, parts)
	if err == nil {
		t.Fatal("expected error for over-5 problems")
	}
	msg := err.Error()
	if !strings.Contains(msg, "missing 3 package(s)") {
		t.Fatalf("expected missing count 3, got: %s", msg)
	}
	if !strings.Contains(msg, "unknown 7 package(s)") {
		t.Fatalf("expected unknown count 7, got: %s", msg)
	}
	// At most 5 unknown names are listed even though 7 are unknown.
	const prefix = "unknown 7 package(s): "
	after := msg[strings.Index(msg, prefix)+len(prefix):]
	if idx := strings.Index(after, ";"); idx >= 0 {
		after = after[:idx]
	}
	names := strings.Split(strings.TrimSpace(after), ", ")
	if len(names) > 5 {
		t.Fatalf("expected at most 5 unknown names listed, got %d: %s", len(names), after)
	}
}

// TestVerifyReportsOverFiveReportsTrueCount exercises the over-5 path through
// VerifyReports, which reuses Check for the coverage question.
func TestVerifyReportsOverFiveReportsTrueCount(t *testing.T) {
	dir := t.TempDir()
	universe := []string{"p1", "p2", "p3", "p4", "p5", "p6"}
	// shard 1: p1, p1 (duplicate), u1 (unknown)
	// shard 2: p2, p3, p4, p5, p6, u2 (unknown) -> covers all of p2..p6
	// p1 missing from being exactly once (it's duplicated), no package wholly missing
	if err := shardWriteReport(t, dir, "1.txt", Spec{1, 2}, []string{"p1", "p1", "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := shardWriteReport(t, dir, "2.txt", Spec{2, 2}, []string{"p2", "p3", "p4", "p5", "p6", "u2"}); err != nil {
		t.Fatal(err)
	}
	_, err := VerifyReports(dir, universe)
	if err == nil {
		t.Fatal("expected error for over-5 problems")
	}
	msg := err.Error()
	if !strings.Contains(msg, "duplicate 1 package(s)") {
		t.Fatalf("expected duplicate count 1, got: %s", msg)
	}
	if !strings.Contains(msg, "unknown 2 package(s)") {
		t.Fatalf("expected unknown count 2, got: %s", msg)
	}
}

func shardWriteReport(t *testing.T, dir, name string, spec Spec, pkgs []string) error {
	t.Helper()
	return WriteReport(filepath.Join(dir, name), spec, pkgs)
}

func sortStrings(s []string) {
	for i := 0; i < len(s); i++ {
		for j := i + 1; j < len(s); j++ {
			if s[i] > s[j] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func TestPartitionSortedWithinBins(t *testing.T) {
	items := []string{"zebra", "apple", "mango", "banana"}
	weights := map[string]int{"zebra": 10, "apple": 20, "mango": 30, "banana": 40}
	parts := Partition(items, func(s string) int { return weights[s] }, 2)
	for _, p := range parts {
		for i := 1; i < len(p); i++ {
			if p[i-1] > p[i] {
				t.Fatalf("bin not sorted: %v", p)
			}
		}
	}
}

func TestPartitionTieBreakByName(t *testing.T) {
	items := []string{"b", "a"}
	weights := map[string]int{"a": 10, "b": 10}
	parts := Partition(items, func(s string) int { return weights[s] }, 2)
	if len(parts[0]) != 1 || len(parts[1]) != 1 {
		t.Fatalf("expected one per bin: %v", parts)
	}
	if parts[0][0] != "a" || parts[1][0] != "b" {
		t.Fatalf("tie break by name failed: %v", parts)
	}
}

func TestPartitionTieBreakByBinIndex(t *testing.T) {
	items := []string{"a", "b"}
	weights := map[string]int{"a": 10, "b": 10}
	parts := Partition(items, func(s string) int { return weights[s] }, 3)
	if len(parts[0]) != 1 || parts[0][0] != "a" {
		t.Fatalf("first item should go to bin 0: %v", parts)
	}
	if len(parts[1]) != 1 || parts[1][0] != "b" {
		t.Fatalf("second item should go to bin 1: %v", parts)
	}
	if len(parts[2]) != 0 {
		t.Fatalf("third bin should be empty: %v", parts)
	}
}

func TestCheckMultipleErrors(t *testing.T) {
	universe := []string{"a", "b", "c"}
	parts := [][]string{{"a", "x"}, {"a", "b"}}
	err := Check(universe, parts)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "unknown") || !strings.Contains(msg, "duplicate") || !strings.Contains(msg, "missing") {
		t.Fatalf("error should mention all three: %s", msg)
	}
}
