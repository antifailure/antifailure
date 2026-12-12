package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/tools/internal/shard"
)

func TestEveryPackageRunsExactlyOnceAndStorageRunsAlone(t *testing.T) {
	var commands [][]string
	err := run("repo", func(dir string, args ...string) (string, error) {
		if dir != filepath.Join("repo", "engine") {
			t.Fatalf("wrong directory: %s", dir)
		}
		commands = append(commands, args)
		if args[0] == "list" && args[1] == "./..." {
			return "one\n" + storage + "\ntwo\n", nil
		}
		return "", nil
	}, shard.ShardSpec{})
	if err != nil {
		t.Fatal(err)
	}
	// The fake lists no test binaries, so both packages are cached, and the
	// storage package keeps its own uncached invocation.
	want := [][]string{
		{"list", "./..."},
		{"list", "-deps", "-test", "-f", listFormat, "./..."},
		{"test", "one", "two", "-race", "-timeout=30m"},
		{"test", storage, "-race", "-count=1", "-timeout=30m"},
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands = %#v, want %#v", commands, want)
	}
}

func TestIncompleteOrDuplicateInventoriesAreRefused(t *testing.T) {
	for _, listing := range []string{"", "one", storage, storage + "\none\none"} {
		calls := 0
		err := run("repo", func(_ string, _ ...string) (string, error) { calls++; return listing, nil }, shard.ShardSpec{})
		if err == nil || calls != 1 {
			t.Fatalf("inventory %q was accepted or tested: err=%v calls=%d", listing, err, calls)
		}
	}
}

func TestACommandFailureCannotBecomeAPass(t *testing.T) {
	// Calls in order: the inventory, the test-binary listing, the cached batch
	// (the fake lists no test binaries, so "one" is cached), then storage.
	for failure := 1; failure <= 4; failure++ {
		calls := 0
		want := errors.New("command failed")
		err := run("repo", func(_ string, args ...string) (string, error) {
			calls++
			if calls == failure {
				return "", want
			}
			if args[0] == "list" && args[1] == "./..." {
				return "one\n" + storage, nil
			}
			return "", nil
		}, shard.ShardSpec{})
		if !errors.Is(err, want) || calls != failure {
			t.Fatalf("failure %d was lost: err=%v calls=%d", failure, err, calls)
		}
	}
}

// Shard tests

func TestShardEveryShardRunsDisjointUnion(t *testing.T) {
	for _, N := range []int{2, 3, 4, 5} {
		t.Run(fmt.Sprintf("N=%d", N), func(t *testing.T) {
			var allPackages []string
			for i := 1; i <= N; i++ {
				spec := shard.ShardSpec{Spec: shard.Spec{Index: i, Total: N}, Ok: true}
				commands := [][]string{}
				err := run("repo", func(dir string, args ...string) (string, error) {
					commands = append(commands, args)
					if args[0] == "list" && args[1] == "./..." {
						return "pkg1\npkg2\npkg3\n" + storage + "\npkg4\n", nil
					}
					return "", nil
				}, spec)
				if err != nil {
					t.Fatalf("shard %d/%d: %v", i, N, err)
				}
				// Extract packages from test commands (skip list command)
				for _, cmd := range commands {
					if cmd[0] == "test" {
						for _, pkg := range cmd[1:] {
							if pkg != "-race" && pkg != "-count=1" && pkg != "-timeout=30m" {
								allPackages = append(allPackages, pkg)
							}
						}
					}
				}
			}
			// Check union equals all packages
			expected := []string{"pkg1", "pkg2", "pkg3", "pkg4", storage}
			sortStrings(allPackages)
			sortStrings(expected)
			if !reflect.DeepEqual(allPackages, expected) {
				t.Fatalf("union mismatch: got %v, want %v", allPackages, expected)
			}
		})
	}
}

func TestShardStorageNeverWithOthers(t *testing.T) {
	for _, N := range []int{2, 3} {
		spec := shard.ShardSpec{Spec: shard.Spec{Index: N, Total: N}, Ok: true}
		commands := [][]string{}
		err := run("repo", func(dir string, args ...string) (string, error) {
			commands = append(commands, args)
			if args[0] == "list" && args[1] == "./..." {
				return "pkg1\npkg2\n" + storage, nil
			}
			return "", nil
		}, spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, cmd := range commands {
			if cmd[0] == "test" {
				pkgs := []string{}
				for _, p := range cmd[1:] {
					if p != "-race" && p != "-count=1" && p != "-timeout=30m" {
						pkgs = append(pkgs, p)
					}
				}
				if len(pkgs) != 1 || pkgs[0] != storage {
					t.Fatalf("storage shard should only run storage: %v", pkgs)
				}
			}
		}
	}
}

func TestShardEmptySliceErrors(t *testing.T) {
	// N=3 with only storage and one other package -> N-1=2 bins for 1 package -> one empty bin (shard 2)
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 2, Total: 3}, Ok: true}
	err := run("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\n" + storage, nil
		}
		return "", nil
	}, spec)
	if err == nil || !strings.Contains(err.Error(), "zero packages") {
		t.Fatalf("expected error for empty slice: %v", err)
	}
}

func TestShardBadSpecErrors(t *testing.T) {
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 5, Total: 4}, Ok: true}
	err := run("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\n" + storage, nil
		}
		return "", nil
	}, spec)
	if err == nil || !strings.Contains(err.Error(), "index 5 out of range") {
		t.Fatalf("expected error for bad spec: %v", err)
	}
}

func TestShardVerifyModePasses(t *testing.T) {
	dir := t.TempDir()
	N := 3
	// Create report files for all shards
	parts := shard.Partition([]string{"pkg1", "pkg2", "pkg3"}, shard.Weight, N-1)
	allParts := make([][]string, N)
	copy(allParts, parts)
	allParts[N-1] = []string{storage}
	for i := 1; i <= N; i++ {
		reportPath := filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i))
		if err := shard.WriteReport(reportPath, shard.Spec{Index: i, Total: N}, allParts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: N}, Ok: true, VerifyDir: dir}
	err := run("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage, nil
		}
		return "", nil
	}, spec)
	if err != nil {
		t.Fatalf("verify mode should pass: %v", err)
	}
}

func TestShardVerifyModeFailsMissingShard(t *testing.T) {
	dir := t.TempDir()
	N := 3
	// Only create 2 of 3 report files
	parts := shard.Partition([]string{"pkg1", "pkg2", "pkg3"}, shard.Weight, N-1)
	allParts := make([][]string, N)
	copy(allParts, parts)
	allParts[N-1] = []string{storage}
	for i := 1; i < N; i++ {
		reportPath := filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i))
		if err := shard.WriteReport(reportPath, shard.Spec{Index: i, Total: N}, allParts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: N}, Ok: true, VerifyDir: dir}
	err := run("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage, nil
		}
		return "", nil
	}, spec)
	if err == nil || !strings.Contains(err.Error(), "expected 3 shards, found 2") {
		t.Fatalf("verify mode should fail for missing shard: %v", err)
	}
}

// AF_SHARD_REPORT is a directory; the report file is <dir>/shard-1.txt and it
// must be written before any test command runs.
func TestShardReportWrittenBeforeTest(t *testing.T) {
	reportDir := t.TempDir()
	spec := shard.ShardSpec{Spec: shard.Spec{Index: 1, Total: 2}, Ok: true, ReportDir: reportDir}
	var reportWritten bool
	err := run("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\n" + storage, nil
		}
		// Check if report exists before test runs
		reportPath := filepath.Join(reportDir, "shard-1.txt")
		if _, err := os.Stat(reportPath); err == nil {
			reportWritten = true
		}
		return "", nil
	}, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !reportWritten {
		t.Fatal("report file should be written before test command runs")
	}
}

func TestVerifyInventoryCompleteReportsPass(t *testing.T) {
	dir := t.TempDir()
	N := 3
	parts := shard.Partition([]string{"pkg1", "pkg2", "pkg3"}, shard.Weight, N-1)
	allParts := make([][]string, N)
	copy(allParts, parts)
	allParts[N-1] = []string{storage}
	for i := 1; i <= N; i++ {
		if err := shard.WriteReport(filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i)), shard.Spec{Index: i, Total: N}, allParts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	err := verifyInventory("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage + "\n", nil
		}
		return "", nil
	}, dir)
	if err != nil {
		t.Fatalf("verify inventory should pass: %v", err)
	}
}

func TestVerifyInventoryMissingShardFails(t *testing.T) {
	dir := t.TempDir()
	N := 3
	parts := shard.Partition([]string{"pkg1", "pkg2", "pkg3"}, shard.Weight, N-1)
	allParts := make([][]string, N)
	copy(allParts, parts)
	allParts[N-1] = []string{storage}
	for i := 1; i < N; i++ {
		if err := shard.WriteReport(filepath.Join(dir, fmt.Sprintf("shard-%d.txt", i)), shard.Spec{Index: i, Total: N}, allParts[i-1]); err != nil {
			t.Fatal(err)
		}
	}
	err := verifyInventory("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage + "\n", nil
		}
		return "", nil
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "expected 3 shards, found 2") {
		t.Fatalf("verify inventory should fail for missing shard: %v", err)
	}
}

func TestVerifyInventoryPackageInNoReportFails(t *testing.T) {
	dir := t.TempDir()
	if err := shard.WriteReport(filepath.Join(dir, "shard-1.txt"), shard.Spec{Index: 1, Total: 2}, []string{"pkg1"}); err != nil {
		t.Fatal(err)
	}
	if err := shard.WriteReport(filepath.Join(dir, "shard-2.txt"), shard.Spec{Index: 2, Total: 2}, []string{"pkg2", storage}); err != nil {
		t.Fatal(err)
	}
	err := verifyInventory("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage + "\n", nil
		}
		return "", nil
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("verify inventory should fail for package in no report: %v", err)
	}
}

func TestVerifyInventoryPackageInTwoReportsFails(t *testing.T) {
	dir := t.TempDir()
	if err := shard.WriteReport(filepath.Join(dir, "shard-1.txt"), shard.Spec{Index: 1, Total: 2}, []string{"pkg1", storage}); err != nil {
		t.Fatal(err)
	}
	if err := shard.WriteReport(filepath.Join(dir, "shard-2.txt"), shard.Spec{Index: 2, Total: 2}, []string{"pkg1", "pkg2", "pkg3"}); err != nil {
		t.Fatal(err)
	}
	err := verifyInventory("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage + "\n", nil
		}
		return "", nil
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("verify inventory should fail for package in two reports: %v", err)
	}
}

func TestVerifyInventoryUnknownPackageFails(t *testing.T) {
	dir := t.TempDir()
	if err := shard.WriteReport(filepath.Join(dir, "shard-1.txt"), shard.Spec{Index: 1, Total: 2}, []string{"pkg1", "pkg2", "pkg3", "not-in-inventory"}); err != nil {
		t.Fatal(err)
	}
	if err := shard.WriteReport(filepath.Join(dir, "shard-2.txt"), shard.Spec{Index: 2, Total: 2}, []string{storage}); err != nil {
		t.Fatal(err)
	}
	err := verifyInventory("repo", func(dir string, args ...string) (string, error) {
		if args[0] == "list" && args[1] == "./..." {
			return "pkg1\npkg2\npkg3\n" + storage + "\n", nil
		}
		return "", nil
	}, dir)
	if err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("verify inventory should fail for unknown package: %v", err)
	}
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
