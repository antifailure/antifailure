// Command enginetest runs every engine package, with storage measurements
// isolated from the other packages that exercise the same Docker daemon.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/tools/internal/shard"
)

const storage = "github.com/antifailure/antifailure/engine/internal/db/docker"

// testLimit is when go test ends a package that hangs, and says which test was running.
// The job around it has to end later, or nobody learns that.
const testLimit = "-timeout=35m"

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

	// If no shard spec, run everything as before (unsharded mode)
	if !spec.Ok {
		args := append([]string{"test"}, parallel...)
		args = append(args, "-race", "-count=1", testLimit)
		if _, err := call(dir, args...); err != nil {
			return fmt.Errorf("engine package batch: %w", err)
		}
		if _, err := call(dir, "test", storage, "-race", "-count=1", testLimit); err != nil {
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

	allParts := split(parallel, spec.Spec.Total)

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

	// Check if this is the storage shard
	isStorageShard := spec.Spec.Index == spec.Spec.Total
	var args []string
	if isStorageShard {
		args = []string{"test", storage, "-race", "-count=1", testLimit}
	} else {
		args = append([]string{"test"}, myBin...)
		args = append(args, "-race", "-count=1", testLimit)
	}

	fmt.Printf("enginetest: shard %d/%d runs %d of %d packages\n", spec.Spec.Index, spec.Spec.Total, len(myBin), len(universe))

	if _, err := call(dir, args...); err != nil {
		if isStorageShard {
			return fmt.Errorf("isolated Docker database suite: %w", err)
		}
		return fmt.Errorf("engine package batch: %w", err)
	}
	return nil
}

var tookTime = regexp.MustCompile(`(?m)^(?:ok|FAIL)\s+(\S+)\s+([0-9.]+)s\b`)

// outgrown names the packages that take much longer than the time they are divided by.
// The parts are only as even as those times, and a part that grows too long is cut off.
func outgrown(out string, weight func(string) int) (lines []string) {
	for _, m := range tookTime.FindAllStringSubmatch(out, -1) {
		took, err := strconv.ParseFloat(m[2], 64)
		if was := weight(m[1]); err == nil && took > 300 && took > 1.5*float64(was) {
			lines = append(lines, fmt.Sprintf("%s took %.0f seconds and is planned with %d. Run tools/ci/engine-weights.sh and commit what it writes.", m[1], took, was))
		}
	}
	return lines
}

// split puts the packages into total-1 balanced parts. The last part is the Docker
// database package alone.
func split(parallel []string, total int) [][]string {
	parts := make([][]string, total)
	copy(parts, shard.Partition(parallel, shard.Weight, total-1))
	parts[total-1] = []string{storage}
	return parts
}

// find returns the index, from 1, of the part that runs pkg.
func find(root string, call invoke, total int, pkg string) (int, error) {
	if total < 2 {
		return 0, fmt.Errorf("AF_ENGINE_SHARD has to say how many parts there are")
	}
	listed, err := call(filepath.Join(root, "engine"), "list", "./...")
	if err != nil {
		return 0, fmt.Errorf("listing engine packages: %w", err)
	}
	var parallel []string
	for _, p := range strings.Fields(listed) {
		if p != storage {
			parallel = append(parallel, p)
		}
	}
	for i, part := range split(parallel, total) {
		if slices.Contains(part, pkg) {
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("no part runs %s", pkg)
}

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	call := func(dir string, args ...string) (string, error) {
		command := exec.Command("go", args...)
		command.Dir = dir
		command.Stderr = os.Stderr
		if args[0] == "list" {
			out, err := command.Output()
			return string(out), err
		}
		var said bytes.Buffer
		command.Stdout = io.MultiWriter(os.Stdout, &said)
		err := command.Run()
		for _, line := range outgrown(said.String(), shard.Weight) {
			fmt.Println("::warning title=The parts of the engine tests are uneven::" + line)
		}
		return "", err
	}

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

	// Find mode: says which part of AF_ENGINE_SHARD's total runs one package.
	if pkg := os.Getenv("AF_ENGINE_SHARD_FIND"); pkg != "" {
		part, err := find(root, call, spec.Total, pkg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(part)
		return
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
