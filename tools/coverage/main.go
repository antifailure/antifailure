// Command coverage enforces the per-package coverage thresholds in the build
// plan's C.5, which is gate G4.
//
// G4 was the one mandatory gate with nothing behind it. docs/plan/STATUS.md
// carried a coverage column quoting a percentage per package, and no command
// computed those numbers and no gate compared them to a threshold, so they were
// a claim rather than a measurement. Several were already below the floor the
// plan sets, which is what an unenforced number does over time.
//
// It reads a coverage profile rather than running the tests itself. Producing
// the profile needs the whole suite, a Docker daemon and a Postgres, and takes
// long enough that a tool which insisted on running it would be a tool nobody
// ran. The justfile recipe produces the profile and then calls this.
//
// Statement coverage, not branch coverage. See thresholds.yaml for why, and for
// what that costs.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type tier struct {
	Mode     string   `yaml:"mode"`
	Min      float64  `yaml:"min"`
	Packages []string `yaml:"packages"`
}

type config struct {
	Strict  tier `yaml:"strict"`
	High    tier `yaml:"high"`
	Default tier `yaml:"default"`
}

// counts is the covered and total statement count for one package.
type counts struct {
	covered, total int
}

func (c counts) percent() float64 {
	if c.total == 0 {
		return 100
	}
	return float64(c.covered) / float64(c.total) * 100
}

func main() {
	profile := flag.String("profile", "coverage.out", "coverage profile to read")
	rules := flag.String("thresholds", "", "thresholds file (default beside this tool)")
	module := flag.String("module", "github.com/antifailure/antifailure/engine", "module path to strip")
	all := flag.Bool("all", false, "list every package, not only the ones below their threshold")
	flag.Parse()

	if *rules == "" {
		*rules = filepath.Join("tools", "coverage", "thresholds.yaml")
	}

	cfg, err := readConfig(*rules)
	if err != nil {
		fail("the thresholds could not be read: %v", err)
	}
	byPkg, err := readProfile(*profile, *module)
	if err != nil {
		fail("the coverage profile could not be read: %v", err)
	}
	if len(byPkg) == 0 {
		fail("%s covers no packages, so there is nothing to check. "+
			"Produce it with `just coverage-profile` rather than by hand.", *profile)
	}
	if missing := unmeasured(cfg, byPkg); len(missing) > 0 {
		fail("the thresholds name %d %s that %s does not carry:\n  %s\n\n"+
			"A threshold on a package the profile never measured is not a package at 100 "+
			"percent, it is a package nobody looked at, and this tool used to report the "+
			"two identically. Either the tests stopped running, or the package moved, or "+
			"the entry is dead policy and belongs deleted. Rerun with "+
			"`just coverage-profile` before deciding which.",
			len(missing), plural(len(missing), "package", "packages"), *profile,
			strings.Join(missing, "\n  "))
	}

	report(cfg, byPkg, *all)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "coverage: "+format+"\n", args...)
	os.Exit(1)
}

func readConfig(path string) (config, error) {
	body, err := os.ReadFile(path) //nolint:gosec // a path this tool is given
	if err != nil {
		return config{}, err
	}
	var c config
	if err := yaml.Unmarshal(body, &c); err != nil {
		return config{}, err
	}
	if c.Default.Min <= 0 {
		return config{}, fmt.Errorf("the default tier has no minimum, so every package would pass")
	}
	return c, nil
}

// readProfile sums a Go coverage profile into per-package statement counts.
//
// The format is one line per block: `path/to/file.go:12.34,56.78 3 1`, where
// the middle number is how many statements the block holds and the last is how
// many times it ran. Summing statements rather than counting lines is what
// makes the number comparable to `go tool cover -func`.
//
// A block appearing more than once, which happens with -coverpkg when several
// test binaries cover the same file, is counted once and treated as covered if
// any binary reached it. Adding the repeats would inflate the total and hide a
// gap behind a bigger denominator.
func readProfile(path, module string) (map[string]counts, error) {
	f, err := os.Open(path) //nolint:gosec // a path this tool is given
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	type block struct{ pkg, id string }
	seen := map[block]bool{}
	stmts := map[block]int{}
	hit := map[block]bool{}

	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		colon := strings.LastIndex(line, ":")
		if colon < 0 {
			continue
		}
		file, rest := line[:colon], line[colon+1:]
		fields := strings.Fields(rest)
		if len(fields) != 3 {
			continue
		}
		n, err1 := strconv.Atoi(fields[1])
		count, err2 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil {
			continue
		}
		pkg := packageOf(file, module)
		if pkg == "" {
			continue
		}
		b := block{pkg: pkg, id: file + ":" + fields[0]}
		if !seen[b] {
			seen[b] = true
			stmts[b] = n
		}
		if count > 0 {
			hit[b] = true
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}

	out := map[string]counts{}
	for b, n := range stmts {
		c := out[b.pkg]
		c.total += n
		if hit[b] {
			c.covered += n
		}
		out[b.pkg] = c
	}
	return out, nil
}

// packageOf turns a profile's file path into a package path relative to the
// module, and returns "" for anything outside it.
func packageOf(file, module string) string {
	if !strings.HasPrefix(file, module+"/") {
		return ""
	}
	rel := strings.TrimPrefix(file, module+"/")
	dir := filepath.Dir(rel)
	if dir == "." {
		return ""
	}
	return dir
}

// thresholdFor returns the minimum for a package and the tier that set it.
//
// Longest prefix wins, so a rule naming internal/db also governs
// internal/db/docker unless something names that directly. Without it every
// nested package would silently fall to the default tier, which is how a
// package that is supposed to be held at 100 quietly ends up held at 85.
func thresholdFor(cfg config, pkg string) (float64, string) {
	best, name, bestLen := cfg.Default.Min, "default", -1
	for _, candidate := range []struct {
		name string
		rule tier
	}{{"strict", cfg.Strict}, {"high", cfg.High}} {
		for _, p := range candidate.rule.Packages {
			if pkg != p && !strings.HasPrefix(pkg, p+"/") {
				continue
			}
			if len(p) > bestLen {
				best, name, bestLen = candidate.rule.Min, candidate.name, len(p)
			}
		}
	}
	return best, name
}

// unmeasured returns every package the thresholds NAME and the profile does not
// carry, tier first so the report reads as a policy line.
//
// WHY THIS IS NOT A DETAIL. report() builds its list from the profile, so a
// package named in thresholds.yaml and absent from the coverage profile was
// never iterated, never compared to its floor and never printed, not even
// under -all. internal/masking sits in the strict tier at 100 percent because
// "a missed line is a masking, isolation, or redaction failure"; if its tests
// stopped building, it left the profile and this gate went on printing a
// package count and exiting 0. That is a check reporting a verdict about
// something it never examined, which is the one failure this repository keeps
// finding in its own instruments.
//
// The matching rule is thresholdFor's, deliberately: a tier entry may name a
// tree rather than a package, so an entry matches when a measured package is
// it or sits under it.
func unmeasured(cfg config, byPkg map[string]counts) []string {
	var out []string
	for _, named := range []struct {
		name string
		rule tier
	}{{"strict", cfg.Strict}, {"high", cfg.High}} {
		for _, want := range named.rule.Packages {
			matched := false
			for pkg := range byPkg {
				if pkg == want || strings.HasPrefix(pkg, want+"/") {
					matched = true
					break
				}
			}
			if !matched {
				out = append(out, named.name+"  "+want)
			}
		}
	}
	sort.Strings(out)
	return out
}

// plural is the difference between "1 packages" and a sentence somebody reads.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func report(cfg config, byPkg map[string]counts, all bool) {
	pkgs := make([]string, 0, len(byPkg))
	for p := range byPkg {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)

	type shortfall struct {
		pkg   string
		got   float64
		want  float64
		tier  string
		lines int
	}
	var below []shortfall
	checked := 0

	for _, p := range pkgs {
		c := byPkg[p]
		// A package with no statements at all is a directory of declarations.
		// There is nothing to cover and nothing to claim.
		if c.total == 0 {
			continue
		}
		checked++
		want, tier := thresholdFor(cfg, p)
		if !meets(c, want) {
			below = append(below, shortfall{p, shown(c), want, tier, c.total - c.covered})
		}
	}

	if all {
		fmt.Printf("  %-42s %8s %8s  %s\n", "package", "have", "want", "tier")
		for _, p := range pkgs {
			c := byPkg[p]
			if c.total == 0 {
				continue
			}
			want, tier := thresholdFor(cfg, p)
			mark := " "
			if !meets(c, want) {
				mark = "!"
			}
			fmt.Printf("%s %-42s %7.1f%% %7.0f%%  %s\n", mark, p, shown(c), want, tier)
		}
		fmt.Println()
	}

	fmt.Printf("coverage: %d packages measured against C.5\n", checked)
	if len(below) == 0 {
		fmt.Println("coverage: every package meets its threshold")
		return
	}

	sort.Slice(below, func(i, j int) bool {
		di := below[i].want - below[i].got
		dj := below[j].want - below[j].got
		return di > dj
	})

	fmt.Printf("coverage: %d below the threshold the plan sets\n\n", len(below))
	fmt.Printf("  %-42s %8s %8s  %-8s %s\n", "package", "have", "want", "tier", "uncovered")
	for _, b := range below {
		fmt.Printf("  %-42s %7.1f%% %7.0f%%  %-8s %d statements\n",
			b.pkg, b.got, b.want, b.tier, b.lines)
	}
	fmt.Println()
	fmt.Println("  Raising a threshold to make this pass is the one repair that is not allowed.")
	fmt.Println("  `go tool cover -html=coverage.out` shows which statements never ran.")
	os.Exit(1)
}

func round1(f float64) float64 {
	return float64(int(f*10+0.5)) / 10
}

// meets reports whether a package is at or above its floor.
//
// Below 100 the percentage is rounded to one decimal before it is compared, so
// a package the report prints as 85.0 does not fail a check for 85.
//
// A floor of 100 is met by a count instead: every statement ran, or the package
// is below. Rounded, 99.95 percent reads 100.0, so the strict tier, where a
// missed line is a masking, isolation or redaction failure, passed a package of
// two thousand statements with one of them unrun and a package of four
// thousand with two. internal/masking is past four thousand statements, which
// made it the strict package that could keep two unrun and still pass.
func meets(c counts, want float64) bool {
	if want >= 100 {
		return c.covered == c.total
	}
	return round1(c.percent()) >= want
}

// shown is the percentage the report prints for a package. It is the measured
// figure, except that a package with a statement left unrun is never shown
// above 99.9: %.1f rounds 99.95 up to 100.0, and a row reading have 100.0, want
// 100, below would be a report arguing with itself.
func shown(c counts) float64 {
	if c.covered < c.total {
		return math.Min(c.percent(), 99.9)
	}
	return c.percent()
}
