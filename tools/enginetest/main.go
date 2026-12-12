// Command enginetest runs every engine package, with storage measurements
// isolated from the other packages that exercise the same Docker daemon.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/antifailure/antifailure/tools/internal/shard"
)

const storage = "github.com/antifailure/antifailure/engine/internal/db/docker"

type invoke func(dir string, args ...string) (string, error)

func run(root string, call invoke, spec shard.ShardSpec) error {
	// Verify mode: works on its own -- no shard spec required, no report
	// written, no tests run. Handles spec.VerifyDir for direct calls (e.g. tests).
	if spec.VerifyDir != "" {
		return verifyInventory(root, call, spec.VerifyDir)
	}

	dir := filepath.Join(root, "engine")
	listed, err := call(dir, "list", "./...")
	if err != nil {
		return fmt.Errorf("listing engine packages: %w", err)
	}
	var parallel []string
	seen := map[string]bool{}
	for _, pkg := range strings.Fields(listed) {
		if seen[pkg] {
			return fmt.Errorf("package listed twice: %s", pkg)
		}
		seen[pkg] = true
		if pkg != storage {
			parallel = append(parallel, pkg)
		}
	}
	if !seen[storage] || len(parallel) == 0 {
		return fmt.Errorf("the package inventory must contain the Docker database package and the remaining engine packages")
	}
	inventory := strings.Fields(listed)

	external, err := classify(root, call, inventory)
	if err != nil {
		return fmt.Errorf("classifying engine packages: %w", err)
	}

	// If no shard spec, run everything (unsharded mode). External packages run
	// first, then cached ones, then the Docker database package alone.
	if !spec.Ok {
		ext, cached := splitByClass(parallel, external)
		printClassLine(len(ext)+1, len(cached))
		if len(ext) > 0 {
			if _, err := call(dir, externalArgs(ext)...); err != nil {
				return fmt.Errorf("engine package batch: %w", err)
			}
		}
		if len(cached) > 0 {
			if _, err := call(dir, cachedArgs(cached)...); err != nil {
				return fmt.Errorf("cached engine package batch: %w", err)
			}
		}
		if _, err := call(dir, externalArgs([]string{storage})...); err != nil {
			return fmt.Errorf("isolated Docker database suite: %w", err)
		}
		fmt.Printf("enginetest: all %d packages passed; Docker database tests ran separately with unchanged thresholds\n", len(seen))
		return nil
	}

	// Sharded mode
	if spec.Spec.Total < 2 {
		return fmt.Errorf("shard total must be at least 2")
	}
	if spec.Spec.Index < 1 || spec.Spec.Index > spec.Spec.Total {
		return fmt.Errorf("shard index %d out of range 1..%d", spec.Spec.Index, spec.Spec.Total)
	}

	// Partition parallel packages into N-1 bins, storage is always shard N
	parts := shard.Partition(parallel, shard.Weight, spec.Spec.Total-1)

	// Build all bins including storage as the last bin
	allParts := make([][]string, spec.Spec.Total)
	copy(allParts, parts)
	allParts[spec.Spec.Total-1] = []string{storage}

	// Verify the partition covers everything exactly once
	universe := make([]string, 0, len(parallel)+1)
	universe = append(universe, parallel...)
	universe = append(universe, storage)
	if err := shard.Check(universe, allParts); err != nil {
		return fmt.Errorf("partition check failed: %w", err)
	}

	// Write report if requested
	if spec.ReportDir != "" {
		reportPath := filepath.Join(spec.ReportDir, fmt.Sprintf("shard-%d.txt", spec.Spec.Index))
		if err := shard.WriteReport(reportPath, spec.Spec, allParts[spec.Spec.Index-1]); err != nil {
			return fmt.Errorf("write report: %w", err)
		}
	}

	// Run the assigned shard
	myBin := allParts[spec.Spec.Index-1]
	if len(myBin) == 0 {
		return fmt.Errorf("shard %d/%d would run zero packages", spec.Spec.Index, spec.Spec.Total)
	}

	// The storage shard keeps its own invocation, which never uses the cache.
	isStorageShard := spec.Spec.Index == spec.Spec.Total
	fmt.Printf("enginetest: shard %d/%d runs %d of %d packages\n", spec.Spec.Index, spec.Spec.Total, len(myBin), len(universe))
	if isStorageShard {
		printClassLine(1, 0)
		if _, err := call(dir, externalArgs([]string{storage})...); err != nil {
			return fmt.Errorf("isolated Docker database suite: %w", err)
		}
		return nil
	}

	ext, cached := splitByClass(myBin, external)
	printClassLine(len(ext), len(cached))
	if len(ext) > 0 {
		if _, err := call(dir, externalArgs(ext)...); err != nil {
			return fmt.Errorf("engine package batch: %w", err)
		}
	}
	if len(cached) > 0 {
		if _, err := call(dir, cachedArgs(cached)...); err != nil {
			return fmt.Errorf("cached engine package batch: %w", err)
		}
	}
	return nil
}

// realCall runs the go command in dir. Only list output is captured; other
// commands stream to the terminal so test output stays visible.
func realCall(dir string, args ...string) (string, error) {
	command := exec.Command("go", args...)
	command.Dir = dir
	command.Stderr = os.Stderr
	if args[0] == "list" {
		out, err := command.Output()
		return string(out), err
	}
	command.Stdout = os.Stdout
	return "", command.Run()
}

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	call := invoke(realCall)

	// Verify mode: works on its own -- no shard spec required, no report
	// written, no tests run. Handled here before run is called.
	verifyDir := os.Getenv("AF_ENGINE_SHARD_VERIFY")
	if verifyDir != "" {
		if err := verifyInventory(root, call, verifyDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	// Parse shard spec from environment
	shardEnv := os.Getenv("AF_ENGINE_SHARD")
	spec, ok, err := shard.Parse(shardEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// Report directory. AF_SHARD_REPORT is a directory; the file written is
	// <dir>/shard-<index>.txt.
	reportDir := os.Getenv("AF_SHARD_REPORT")

	shardSpec := shard.ShardSpec{
		Spec:      spec,
		Ok:        ok,
		ReportDir: reportDir,
		VerifyDir: verifyDir,
	}

	if err := run(root, call, shardSpec); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// verifyInventory lists the engine packages and verifies that the reports in
// dir cover them exactly once. It takes the invoke function so it can be
// tested with a fake. It does not require AF_ENGINE_SHARD, does not write a
// report, and does not run any tests. The shard count N is read from the
// reports themselves.
func verifyInventory(root string, call invoke, dir string) error {
	engineDir := filepath.Join(root, "engine")
	listed, err := call(engineDir, "list", "./...")
	if err != nil {
		return fmt.Errorf("listing engine packages: %w", err)
	}
	var inventory []string
	seen := map[string]bool{}
	for _, pkg := range strings.Fields(listed) {
		if seen[pkg] {
			return fmt.Errorf("package listed twice: %s", pkg)
		}
		seen[pkg] = true
		inventory = append(inventory, pkg)
	}
	if !seen[storage] {
		return fmt.Errorf("the package inventory must contain the Docker database package and the remaining engine packages")
	}
	n, err := shard.VerifyReports(dir, inventory)
	if err != nil {
		return err
	}
	fmt.Printf("enginetest: %d shards cover all %d packages\n", n, len(inventory))
	return nil
}
