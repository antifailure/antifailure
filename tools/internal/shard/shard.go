// Package shard partitions Go packages into balanced shards for parallel CI execution.
package shard

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed weights.json
var weightsJSON embed.FS

const DefaultWeight = 30

var (
	weights     map[string]int
	weightsOnce sync.Once
	weightsErr  error
)

// initWeights parses the embedded weights.json once. If it does not parse,
// that is a programming error: weightsErr is set and Weight panics at first
// use rather than silently returning DefaultWeight for every package.
func initWeights() {
	data, err := weightsJSON.ReadFile("weights.json")
	if err != nil {
		weightsErr = err
		return
	}
	var w map[string]int
	if err := json.Unmarshal(data, &w); err != nil {
		weightsErr = err
		return
	}
	weights = w
}

// Weight returns the measured test time in seconds for a package.
func Weight(pkg string) int {
	weightsOnce.Do(initWeights)
	if weightsErr != nil {
		panic(fmt.Sprintf("shard: embedded weights.json is invalid: %v", weightsErr))
	}
	if w, ok := weights[pkg]; ok {
		return w
	}
	return DefaultWeight
}

// Spec describes one shard of N total shards. Index is 1 based.
type Spec struct {
	Index int
	Total int
}

// ShardSpec holds the parsed shard specification for a run, shared by the
// enginetest and editioncheck commands.
type ShardSpec struct {
	Spec      Spec
	Ok        bool
	ReportDir string
	VerifyDir string
}

// Parse reads a shard spec from the string form "I/N".
func Parse(s string) (Spec, bool, error) {
	if s == "" {
		return Spec{}, false, nil
	}
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return Spec{}, false, fmt.Errorf("shard spec %q must be I/N", s)
	}
	index, err := strconv.Atoi(parts[0])
	if err != nil {
		return Spec{}, false, fmt.Errorf("shard spec %q has invalid index: %v", s, err)
	}
	total, err := strconv.Atoi(parts[1])
	if err != nil {
		return Spec{}, false, fmt.Errorf("shard spec %q has invalid total: %v", s, err)
	}
	if index < 1 {
		return Spec{}, false, fmt.Errorf("shard spec %q: index must be at least 1", s)
	}
	if total < 1 {
		return Spec{}, false, fmt.Errorf("shard spec %q: total must be at least 1", s)
	}
	if index > total {
		return Spec{}, false, fmt.Errorf("shard spec %q: index %d exceeds total %d", s, index, total)
	}
	return Spec{Index: index, Total: total}, true, nil
}

// Partition divides items into bins using longest processing time greedy.
func Partition(items []string, weight func(string) int, bins int) [][]string {
	if bins < 1 {
		return nil
	}
	if len(items) == 0 {
		result := make([][]string, bins)
		for i := range result {
			result[i] = []string{}
		}
		return result
	}

	type weightedItem struct {
		name   string
		weight int
	}

	weighted := make([]weightedItem, len(items))
	for i, item := range items {
		weighted[i] = weightedItem{name: item, weight: weight(item)}
	}

	sort.Slice(weighted, func(i, j int) bool {
		if weighted[i].weight != weighted[j].weight {
			return weighted[i].weight > weighted[j].weight
		}
		return weighted[i].name < weighted[j].name
	})

	type bin struct {
		load  int
		items []string
	}
	result := make([]bin, bins)
	for i := range result {
		result[i] = bin{load: 0, items: []string{}}
	}

	for _, wi := range weighted {
		minIdx := 0
		minLoad := result[0].load
		for i := 1; i < bins; i++ {
			if result[i].load < minLoad {
				minLoad = result[i].load
				minIdx = i
			}
		}
		result[minIdx].items = append(result[minIdx].items, wi.name)
		result[minIdx].load += wi.weight
	}

	output := make([][]string, bins)
	for i := range result {
		sort.Strings(result[i].items)
		output[i] = result[i].items
	}
	return output
}

// Check verifies that every item in universe appears in exactly one part. It
// counts every problem but lists at most 5 names per category, so a run with
// more than 5 problems still reports the true count.
func Check(universe []string, parts [][]string) error {
	if len(universe) == 0 {
		return errors.New("universe is empty")
	}
	seen := make(map[string]int)
	for _, item := range universe {
		seen[item] = 0
	}

	var missingCount, duplicateCount, unknownCount int
	var missing, duplicate, unknown []string
	for _, part := range parts {
		for _, item := range part {
			if _, ok := seen[item]; !ok {
				unknownCount++
				if len(unknown) < 5 {
					unknown = append(unknown, item)
				}
				continue
			}
			seen[item]++
			if seen[item] > 1 {
				duplicateCount++
				if len(duplicate) < 5 {
					duplicate = append(duplicate, item)
				}
			}
		}
	}

	for item, count := range seen {
		if count == 0 {
			missingCount++
			if len(missing) < 5 {
				missing = append(missing, item)
			}
		}
	}

	var errs []string
	if missingCount > 0 {
		msg := fmt.Sprintf("missing %d package(s)", missingCount)
		if len(missing) <= 5 {
			msg += ": " + strings.Join(missing, ", ")
		}
		errs = append(errs, msg)
	}
	if duplicateCount > 0 {
		msg := fmt.Sprintf("duplicate %d package(s)", duplicateCount)
		if len(duplicate) <= 5 {
			msg += ": " + strings.Join(duplicate, ", ")
		}
		errs = append(errs, msg)
	}
	if unknownCount > 0 {
		msg := fmt.Sprintf("unknown %d package(s)", unknownCount)
		if len(unknown) <= 5 {
			msg += ": " + strings.Join(unknown, ", ")
		}
		errs = append(errs, msg)
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// WriteReport writes a shard report file. AF_SHARD_REPORT is a directory; the
// file written is <dir>/shard-<index>.txt.
func WriteReport(path string, spec Spec, pkgs []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("shard %d/%d", spec.Index, spec.Total))
	for _, pkg := range pkgs {
		lines = append(lines, pkg)
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// VerifyReports reads all *.txt files in dir and verifies they form a complete
// partition of universe. AF_SHARD_REPORT is a directory; each report file is
// <dir>/shard-<index>.txt whose first line is the shard spec "I/N".
//
// It performs its own checks for report headers, agreeing totals, and duplicate
// or missing shard indexes, then delegates the coverage question (every
// universe package in exactly one report) to Check. It returns the number of
// shards read from the reports.
func VerifyReports(dir string, universe []string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("read report dir: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".txt") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	if len(files) == 0 {
		return 0, errors.New("no report files found")
	}

	type reportInfo struct {
		spec Spec
		pkgs []string
	}
	reports := make([]reportInfo, 0, len(files))
	var firstTotal int
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return 0, fmt.Errorf("read %s: %w", f, err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if len(lines) == 0 {
			return 0, fmt.Errorf("%s: empty file", f)
		}
		header := strings.TrimSpace(lines[0])
		if !strings.HasPrefix(header, "shard ") {
			return 0, fmt.Errorf("%s: first line must start with 'shard '", f)
		}
		specStr := strings.TrimPrefix(header, "shard ")
		spec, ok, err := Parse(specStr)
		if err != nil {
			return 0, fmt.Errorf("%s: invalid shard spec: %w", f, err)
		}
		if !ok {
			return 0, fmt.Errorf("%s: empty shard spec", f)
		}
		if firstTotal == 0 {
			firstTotal = spec.Total
		} else if spec.Total != firstTotal {
			return 0, fmt.Errorf("%s: total %d disagrees with first report total %d", f, spec.Total, firstTotal)
		}
		pkgs := lines[1:]
		reports = append(reports, reportInfo{spec: spec, pkgs: pkgs})
	}

	if len(reports) != firstTotal {
		return 0, fmt.Errorf("expected %d shards, found %d", firstTotal, len(reports))
	}

	seenShard := make(map[int]bool)
	for _, r := range reports {
		if r.spec.Index < 1 || r.spec.Index > firstTotal {
			return 0, fmt.Errorf("shard index %d out of range 1..%d", r.spec.Index, firstTotal)
		}
		if seenShard[r.spec.Index] {
			return 0, fmt.Errorf("duplicate shard %d", r.spec.Index)
		}
		seenShard[r.spec.Index] = true
	}

	for i := 1; i <= firstTotal; i++ {
		if !seenShard[i] {
			return 0, fmt.Errorf("missing shard %d", i)
		}
	}

	// The coverage question: every universe package in exactly one report.
	parts := make([][]string, len(reports))
	for i, r := range reports {
		parts[i] = r.pkgs
	}
	if err := Check(universe, parts); err != nil {
		return 0, err
	}
	return firstTotal, nil
}
