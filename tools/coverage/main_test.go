package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const mod = "github.com/antifailure/antifailure/engine"

func writeProfile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cover.out")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAProfileSumsStatementsRatherThanCountingLines(t *testing.T) {
	// Three statements covered, one not: 75 percent, not the 50 percent that
	// counting blocks would give.
	p := writeProfile(t, `mode: set
`+mod+`/internal/policy/a.go:1.1,3.2 3 1
`+mod+`/internal/policy/a.go:5.1,6.2 1 0
`)
	got, err := readProfile(p, mod)
	if err != nil {
		t.Fatal(err)
	}
	c := got["internal/policy"]
	if c.covered != 3 || c.total != 4 {
		t.Fatalf("covered/total = %d/%d, want 3/4", c.covered, c.total)
	}
	if c.percent() != 75 {
		t.Fatalf("percent = %v, want 75", c.percent())
	}
}

// -coverpkg makes every test binary report every package, so the same block
// arrives many times. Adding the repeats would inflate the denominator and let
// a package pass on arithmetic rather than on tests.
func TestARepeatedBlockIsCountedOnceAndCoveredIfAnyBinaryReachedIt(t *testing.T) {
	p := writeProfile(t, `mode: set
`+mod+`/internal/policy/a.go:1.1,3.2 3 0
`+mod+`/internal/policy/a.go:1.1,3.2 3 1
`+mod+`/internal/policy/a.go:5.1,6.2 2 0
`+mod+`/internal/policy/a.go:5.1,6.2 2 0
`)
	got, err := readProfile(p, mod)
	if err != nil {
		t.Fatal(err)
	}
	c := got["internal/policy"]
	if c.total != 5 {
		t.Fatalf("total = %d, want 5; the repeat was counted twice", c.total)
	}
	if c.covered != 3 {
		t.Fatalf("covered = %d, want 3; a block one binary reached is covered", c.covered)
	}
}

func TestAnythingOutsideTheModuleIsIgnored(t *testing.T) {
	p := writeProfile(t, `mode: set
`+mod+`/internal/policy/a.go:1.1,2.2 1 1
github.com/somebody/else/x.go:1.1,2.2 9 0
`)
	got, err := readProfile(p, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("packages = %v, want only the module's own", got)
	}
}

// The rule that stops a nested package quietly falling to the default tier.
func TestTheLongestMatchingPrefixSetsTheThreshold(t *testing.T) {
	cfg := config{
		Strict:  tier{Min: 100, Packages: []string{"internal/masking"}},
		High:    tier{Min: 90, Packages: []string{"internal"}},
		Default: tier{Min: 85},
	}
	for _, c := range []struct {
		pkg  string
		want float64
		tier string
	}{
		{"internal/masking", 100, "strict"},
		{"internal/masking/rules", 100, "strict"},
		{"internal/state", 90, "high"},
		{"pkg/provider", 85, "default"},
	} {
		got, name := thresholdFor(cfg, c.pkg)
		if got != c.want || name != c.tier {
			t.Errorf("%s = %v/%s, want %v/%s", c.pkg, got, name, c.want, c.tier)
		}
	}
}

func TestAPackageWithNoStatementsIsFullyCoveredRatherThanZero(t *testing.T) {
	var c counts
	if c.percent() != 100 {
		t.Fatalf("percent = %v, want 100; a package of declarations has nothing to cover",
			c.percent())
	}
}

// The thresholds file that ships has to parse, and has to actually enforce
// something. A default of zero would let every package pass while the gate
// reported success, which is the exact failure this gate exists to end.
func TestTheShippedThresholdsParseAndEnforceSomething(t *testing.T) {
	cfg, err := readConfig(filepath.Join("thresholds.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default.Min != 85 {
		t.Errorf("default = %v, want the plan's 85", cfg.Default.Min)
	}
	if cfg.High.Min != 90 {
		t.Errorf("high = %v, want the plan's 90", cfg.High.Min)
	}
	if cfg.Strict.Min != 100 {
		t.Errorf("strict = %v, want the plan's 100", cfg.Strict.Min)
	}
	// Every package C.5 names at 100 percent.
	for _, p := range []string{
		"internal/masking", "internal/subset", "internal/verify", "internal/policy",
		"internal/journal", "internal/redact", "internal/secrets", "internal/webhook",
	} {
		if got, tier := thresholdFor(cfg, p); got != 100 || tier != "strict" {
			t.Errorf("%s = %v/%s, want 100/strict", p, got, tier)
		}
	}
}

func TestAThresholdsFileWithNoDefaultIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.yaml")
	if err := os.WriteFile(p, []byte("strict:\n  min: 100\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfig(p); err == nil {
		t.Fatal("a file with no default was accepted, so every package would pass")
	}
}

// The case the gate could not see. report() builds its package list from the
// PROFILE, so a package the thresholds name and the profile does not carry was
// never iterated, never compared to its floor, and never printed even under
// -all. internal/masking is held at 100 percent because a missed line there is
// a masking failure; if its tests stopped building, it left the profile and
// this gate went on printing a count and exiting 0.
func TestAStrictPackageMissingFromTheProfileIsNamed(t *testing.T) {
	cfg, err := readConfig("thresholds.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// Everything the thresholds name, except the one that fell out.
	byPkg := map[string]counts{}
	for _, tierPkgs := range [][]string{cfg.Strict.Packages, cfg.High.Packages} {
		for _, p := range tierPkgs {
			if p == "internal/masking" {
				continue
			}
			byPkg[p] = counts{covered: 10, total: 10}
		}
	}
	missing := unmeasured(cfg, byPkg)
	if len(missing) != 1 {
		t.Fatalf("unmeasured = %v, want exactly the one package that is not in the profile", missing)
	}
	if !strings.Contains(missing[0], "internal/masking") {
		t.Errorf("the report does not name the missing package: %q", missing[0])
	}
	if !strings.Contains(missing[0], "strict") {
		t.Errorf("the report does not say which tier was left unmeasured: %q", missing[0])
	}
}

// The other direction, so the refusal cannot be satisfied by refusing
// everything. A profile that carries every named package must be accepted.
func TestAProfileCarryingEveryNamedPackageIsAccepted(t *testing.T) {
	cfg, err := readConfig("thresholds.yaml")
	if err != nil {
		t.Fatal(err)
	}
	byPkg := map[string]counts{}
	for _, tierPkgs := range [][]string{cfg.Strict.Packages, cfg.High.Packages} {
		for _, p := range tierPkgs {
			byPkg[p] = counts{covered: 10, total: 10}
		}
	}
	if missing := unmeasured(cfg, byPkg); len(missing) != 0 {
		t.Fatalf("a complete profile was reported as unmeasured: %v", missing)
	}
}

// A tier entry may name a tree rather than a package, which is thresholdFor's
// rule and has to be this one too. Naming only a subpackage must satisfy the
// entry, or the refusal would fire on a correct profile.
func TestASubpackageSatisfiesATreeEntry(t *testing.T) {
	cfg := config{
		Strict:  tier{Min: 100, Packages: []string{"internal/masking"}},
		Default: tier{Min: 85},
	}
	byPkg := map[string]counts{"internal/masking/dialect": {covered: 1, total: 1}}
	if missing := unmeasured(cfg, byPkg); len(missing) != 0 {
		t.Fatalf("a subpackage did not satisfy the tree it sits under: %v", missing)
	}
	if missing := unmeasured(cfg, map[string]counts{"internal/maskingother": {covered: 1, total: 1}}); len(missing) != 1 {
		t.Fatalf("a package that merely shares a prefix satisfied the entry: %v", missing)
	}
}

// The strict tier is held at every statement, and rounding to one decimal let
// a large package keep a few unrun: 99.95 percent rounds to 100.0. Two thousand
// statements was enough to keep one and four thousand to keep two, and
// internal/masking is past four thousand.
func TestOneUnrunStatementIsBelowAFloorOfOneHundred(t *testing.T) {
	for _, c := range []counts{
		{covered: 1999, total: 2000},
		{covered: 3998, total: 4000},
		{covered: 4999, total: 5000},
		{covered: 0, total: 1},
	} {
		if meets(c, 100) {
			t.Errorf("%d of %d statements met a floor of 100", c.covered, c.total)
		}
		if got := fmt.Sprintf("%.1f", shown(c)); got == "100.0" {
			t.Errorf("%d of %d statements is printed as %s, beside a verdict that it is below 100",
				c.covered, c.total, got)
		}
	}
	if full := (counts{covered: 5000, total: 5000}); !meets(full, 100) || shown(full) != 100 {
		t.Errorf("every statement run did not meet a floor of 100: shown as %.1f", shown(full))
	}
}

// The other tiers keep the rounding, and keep it for the reason it was
// written: a package the report prints as 85.0 must not fail a check for 85.
// They keep their printed figure too, which is the measured one.
func TestAFloorBelowOneHundredIsComparedAsPrinted(t *testing.T) {
	printedAsEightyFive := counts{covered: 8496, total: 10000}
	if !meets(printedAsEightyFive, 85) {
		t.Error("84.96 percent prints as 85.0 and failed a floor of 85")
	}
	if meets(counts{covered: 8494, total: 10000}, 85) {
		t.Error("84.94 percent prints as 84.9 and met a floor of 85")
	}
	if !meets(counts{covered: 8996, total: 10000}, 90) {
		t.Error("89.96 percent prints as 90.0 and failed a floor of 90")
	}
	for _, c := range []counts{{covered: 8496, total: 10000}, {covered: 13, total: 16}} {
		if shown(c) != c.percent() {
			t.Errorf("%d of %d statements is printed as %v, not as the %v it measured",
				c.covered, c.total, shown(c), c.percent())
		}
	}
}

// TestCoverageProcess is this tool, run as a child of runCoverage so a test
// reads what `just coverage` reads: what the tool printed and how it exited.
// In an ordinary run it does nothing.
func TestCoverageProcess(t *testing.T) {
	if os.Getenv("AF_COVERAGE_TEST_PROCESS") != "1" {
		return
	}
	os.Args = append([]string{"coverage"}, flag.Args()...)
	main()
	os.Exit(0)
}

func runCoverage(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCoverageProcess$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "AF_COVERAGE_TEST_PROCESS=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	}
	t.Fatalf("the coverage tool did not run: %v\n%s", err, out)
	return "", 0
}

// The meets and shown tests above hold the rule. This holds the gate to it: a
// strict package with one statement of two thousand unrun has to fail the run,
// be marked under -all, and be printed as something other than 100.0, while
// a default package the report prints as 85.0 still passes beside it.
func TestTheGateFailsAStrictPackageWithOneStatementUnrun(t *testing.T) {
	dir := t.TempDir()
	rules := filepath.Join(dir, "thresholds.yaml")
	if err := os.WriteFile(rules, []byte(
		"strict:\n  min: 100\n  packages: [internal/masking]\ndefault:\n  min: 85\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := writeProfile(t, `mode: set
`+mod+`/internal/masking/a.go:1.1,2.2 1999 1
`+mod+`/internal/masking/a.go:3.1,4.2 1 0
`+mod+`/internal/clock/a.go:1.1,2.2 8496 1
`+mod+`/internal/clock/a.go:3.1,4.2 1504 0
`)

	out, code := runCoverage(t, "-profile", profile, "-thresholds", rules, "-all")
	if code != 1 {
		t.Fatalf("exit %d, want 1: one statement unrun passed a floor of 100\n%s", code, out)
	}
	if strings.Contains(out, "100.0%") {
		t.Errorf("a package with a statement unrun was printed as 100.0:\n%s", out)
	}
	if !strings.Contains(out, "coverage: 1 below") {
		t.Errorf("the report does not count exactly one package below:\n%s", out)
	}
	var marked, listed bool
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "!" && fields[1] == "internal/masking" {
			marked = true
		}
		if fields[0] == "!" && fields[1] == "internal/clock" {
			t.Errorf("internal/clock prints as 85.0 and was marked below a floor of 85:\n%s", out)
		}
		if fields[0] == "internal/masking" && strings.HasSuffix(line, " 1 statements") {
			listed = true
		}
	}
	if !marked {
		t.Errorf("-all did not mark internal/masking below its floor:\n%s", out)
	}
	if !listed {
		t.Errorf("the shortfall list does not name internal/masking and its one statement:\n%s", out)
	}

	if err := os.WriteFile(profile, []byte("mode: set\n"+mod+"/internal/masking/a.go:1.1,2.2 2000 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := runCoverage(t, "-profile", profile, "-thresholds", rules); code != 0 ||
		!strings.Contains(out, "every package meets its threshold") {
		t.Errorf("every statement run did not pass a floor of 100: exit %d\n%s", code, out)
	}
}
