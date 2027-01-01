// Package cloudchange says what a change to the cloud setup files would do to the
// real thing: Terraform, Kubernetes YAML and kustomize.
//
// It reads the files as they were before the change and as they are now, and
// compares the two. Nothing is run, no cloud is asked and no login is needed. So
// it knows what the files say and not what is deployed. What it cannot read it
// names, and it never says that such a part is fine.
package cloudchange

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/iac"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const prefix = "security.cloud_setup."

// The rules. Each is a key under policy.security.
const (
	DataLoss   report.PolicyKey = prefix + "data_loss"
	Protection report.PolicyKey = prefix + "protection_off"
	Open       report.PolicyKey = prefix + "open_to_everybody"
	Secret     report.PolicyKey = prefix + "plain_secret"
	StopsApp   report.PolicyKey = prefix + "stops_app"
	Smaller    report.PolicyKey = prefix + "smaller"
	Intended   report.PolicyKey = prefix + "intended"
	NotChecked report.PolicyKey = prefix + "not_checked"
)

// Defaults are the levels a project that says nothing gets.
var Defaults = map[report.PolicyKey]report.Level{
	DataLoss: report.LevelFail, Protection: report.LevelFail, Open: report.LevelFail,
	Secret: report.LevelFail, StopsApp: report.LevelFail,
	Smaller: report.LevelWarn, Intended: report.LevelWarn, NotChecked: report.LevelWarn,
}

// Options is the change to look at.
type Options struct {
	// Dir is any folder of the repository. Head is empty for the commit checked out.
	Dir, Head string
	// Base finds the commit the change is measured from.
	Base func(context.Context) (string, error)
	// OnDisk compares the files as they are on disk, committed or not.
	OnDisk bool
	// Manifest says on which port and path the application answers. It may be nil.
	Manifest *schema.Manifest
	Policy   report.Policy
	// Note takes a sentence for the report that is no finding.
	Note func(string)
}

const (
	maxFile     = 4 << 20
	maxReads    = 200
	maxFindings = 20
)

// What one run may do before it says that it did not look at the rest. They are
// variables so that the tests can reach them.
var (
	maxSpent          = 40_000_000 // of the unit iac counts in, which is some seconds
	maxPairs          = 100_000_000
	maxSearches       = 300
	maxTotal    int64 = 256 << 20
)

// setupFile matches what may be a cloud setup file. Terraform state is never read:
// it holds every password in plain text.
var (
	setupFile = regexp.MustCompile(`(?i)\.(tf|tfvars|ya?ml)$`)
	setupJSON = regexp.MustCompile(`(?i)\.tf(vars)?\.json$`)
	ignored   = regexp.MustCompile(`(^|/)(\.github|\.terraform|node_modules|vendor|testdata|fixtures?|examples?)/`)
	notRead   = regexp.MustCompile(`(?i)\.bicep$|(^|/)(cloudformation[^/]*|pulumi[^/]*|(docker-)?compose[^/]*)\.ya?ml$`)
)

// Check compares the setup files. It says nothing when the change has none.
func Check(ctx context.Context, o Options) ([]report.Finding, error) {
	git := func(in io.Reader, args ...string) ([]byte, error) {
		cmd, err := projectgit.Command(ctx, o.Dir, args...)
		if err != nil {
			return nil, err
		}
		cmd.Env, cmd.Stdin = append(cmd.Env, "GIT_NO_REPLACE_OBJECTS=1"), in
		return cmd.Output()
	}
	top, err := git(nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, errors.New("this is not a git checkout")
	}
	o.Dir = strings.TrimRight(string(top), "\r\n")
	head := o.Head
	if head == "" {
		head = "HEAD"
	}
	missing := func(why string) error {
		if out, _ := git(nil, "rev-parse", "--is-shallow-repository"); strings.TrimSpace(string(out)) == "true" {
			return errors.New("this checkout has only the newest commits, so there is nothing to compare with. Set fetch-depth: 0 for actions/checkout in the workflow")
		}
		return errors.New(why)
	}
	ref, err := o.Base(ctx)
	if err != nil {
		return nil, missing("the version before the change could not be found")
	}
	shared, err := git(nil, "merge-base", ref, head)
	if err != nil {
		return nil, missing("git could not find where the change starts")
	}
	base := strings.TrimSpace(string(shared))

	diff := []string{"diff", "--name-only", "--no-renames", "-z", base}
	if !o.OnDisk {
		diff = append(diff, head)
	}
	names, err := git(nil, append(diff, "--")...)
	if err != nil {
		return nil, errors.New("git could not list the changed files")
	}
	if o.OnDisk {
		fresh, _ := git(nil, "ls-files", "--others", "--exclude-standard", "-z")
		names = append(names, fresh...)
	}
	c := &comparison{Options: o, touched: map[string]bool{}, read: map[string]bool{}, lost: map[string]bool{}, found: map[string]*problem{}}
	var unread []string
	terraform := false
	charts, _ := git(nil, "ls-tree", "-r", "--name-only", "-z", "--full-tree", base)
	formation := c.formation(git, base, head)
	for _, f := range strings.Split(string(names), "\x00") {
		switch {
		case f == "" || ignored.MatchString(f) || path.Base(f) == "Chart.yaml":
		case setupJSON.MatchString(f):
			c.cannot(f, "", "", "This change touches "+f+", and Terraform files written in JSON are not read")
		case inChart(string(charts), f):
			unread = append(unread, f)
		case notRead.MatchString(f) || formation[f]:
			unread = append(unread, f)
			if setupFile.MatchString(f) {
				c.touched[f] = true // there can be Kubernetes in it all the same
			}
		case setupFile.MatchString(f):
			c.touched[f] = true
			terraform = terraform || !yamlFile(f)
		}
	}
	if len(unread) > 0 {
		o.Note("Cloud setup files that could not be read: " + firstOf(unread) +
			". Helm charts, Bicep, CloudFormation, Pulumi and compose files are not compared, so nobody looked at what they would do.")
	}
	if len(c.touched) == 0 {
		return c.findings(), nil
	}

	tmp, err := os.MkdirTemp("", "af-cloud-setup-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	old, now := filepath.Join(tmp, "old"), filepath.Join(tmp, "new")
	err = c.snapshot(git, base, old)
	switch {
	case err != nil:
	case o.OnDisk:
		err = c.onDisk(git, o.Dir, now)
	default:
		err = c.snapshot(git, head, now)
	}
	if errors.Is(err, errTooLarge) {
		c.cannot("", "", "", "The setup files are too large for one run")
		return c.findings(), nil
	}
	if err != nil {
		return nil, err
	}
	c.searchCode(git, head)
	if terraform {
		if err := c.stacks(ctx, old, now); err != nil {
			return nil, err
		}
	}
	before, err := iac.Read(ctx, filepath.Join(old, "yaml"), iac.WithDetail(""))
	if err != nil {
		return nil, err
	}
	after, err := iac.Read(ctx, filepath.Join(now, "yaml"), iac.WithDetail(""))
	if err != nil {
		return nil, err
	}
	c.compare(before, after, "", "")
	// Whatever the reason, a changed file that nothing read is named. Other YAML is
	// none of our business.
	for f := range c.touched {
		if !yamlFile(f) && !c.read[f] {
			c.off = otherPlace.MatchString(f)
			c.cannot(f, "", "", "Nothing could be read from "+f)
		}
	}
	c.marks(old, now)
	return c.findings(), nil
}

// formation finds the CloudFormation templates, which can have any name.
func (c *comparison) formation(git gitFunc, base, head string) map[string]bool {
	out := map[string]bool{}
	if c.OnDisk {
		head = "--untracked"
	}
	for _, at := range []string{base, head} {
		find := func(key string, names ...string) {
			found, _ := git(nil, append([]string{"grep", "-l", "-z", "-I", "-E", "-e", key, at, "--"}, names...)...)
			for _, f := range strings.Split(string(found), "\x00") {
				out[strings.TrimPrefix(f, at+":")] = true
			}
		}
		find(`^[{]?["']?(AWSTemplateFormatVersion["']?[[:space:]]*:|Transform["']?[[:space:]]*:[[:space:]]*(["']?AWS::|$))`, "*.yaml", "*.yml", "*.template")
		find(`"AWSTemplateFormatVersion"[[:space:]]*:`, "*.json", "*.template")
	}
	return out
}

var chartFile = regexp.MustCompile(`^(.*/|)(templates/.*|values[^/]*)$`)

// inChart reports whether a file is a template of a Helm chart or its values, which
// say nothing until Helm fills them in. The chart must be older than the change.
func inChart(files, file string) bool {
	m := chartFile.FindStringSubmatch(file)
	return yamlFile(file) && m != nil && strings.Contains("\x00"+files, "\x00"+m[1]+"Chart.yaml\x00")
}

func yamlFile(f string) bool { return strings.HasSuffix(f, "ml") }

func side(f string) string {
	if yamlFile(f) {
		return "yaml"
	}
	return "tf"
}

type gitFunc func(in io.Reader, args ...string) ([]byte, error)

// snapshot writes the setup files of a commit into a folder. Only regular files:
// a link could lead out of it.
func (c *comparison) snapshot(git gitFunc, commit, dir string) error {
	if err := folders(dir); err != nil {
		return err
	}
	listed, err := git(nil, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return errors.New("git could not list the files of a commit")
	}
	type blob struct{ path, id string }
	var blobs []blob
	for _, line := range strings.Split(string(listed), "\x00") {
		about, p, _ := strings.Cut(line, "\t")
		f := strings.Fields(about)
		if len(f) != 3 || !setupFile.MatchString(p) || ignored.MatchString(p) {
			continue
		}
		if strings.HasPrefix(f[0], "100") {
			blobs = append(blobs, blob{p, f[2]})
		} else {
			c.skipped(p)
		}
	}
	// The sizes come first, so that nothing large is ever held in memory.
	ask := func(how string) (*bufio.Reader, error) {
		var ids strings.Builder
		for _, b := range blobs {
			ids.WriteString(b.id + "\n")
		}
		raw, err := git(strings.NewReader(ids.String()), "cat-file", how)
		if err != nil {
			return nil, errors.New("git could not read the files of a commit")
		}
		return bufio.NewReader(bytes.NewReader(raw)), nil
	}
	head := func(r *bufio.Reader) (size int64, err error) {
		var id, kind string
		if _, err := fmt.Fscanf(r, "%s %s %d\n", &id, &kind, &size); err != nil {
			return 0, errors.New("git answered in a form nobody expected")
		}
		return size, nil
	}
	r, err := ask("--batch-check")
	if err != nil {
		return err
	}
	var small []blob
	for _, b := range blobs {
		size, err := head(r)
		if err != nil {
			return err
		}
		if size > maxFile {
			c.skipped(b.path)
			continue
		}
		if err := c.weigh(size); err != nil {
			return err
		}
		small = append(small, b)
	}
	blobs = small
	if r, err = ask("--batch"); err != nil {
		return err
	}
	for _, b := range blobs {
		size, err := head(r)
		if err != nil {
			return err
		}
		body := make([]byte, size+1)
		if _, err := io.ReadFull(r, body); err != nil {
			return err
		}
		if err := write(dir, b.path, body[:size]); err != nil {
			return err
		}
	}
	return nil
}

var errTooLarge = errors.New("the setup files are too large for one run")

// weigh counts what the files of both versions weigh together.
func (c *comparison) weigh(size int64) error {
	if c.bytes += size; c.bytes > maxTotal {
		return errTooLarge
	}
	return nil
}

func (c *comparison) onDisk(git gitFunc, top, dir string) error {
	if err := folders(dir); err != nil {
		return err
	}
	listed, err := git(nil, "ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z")
	if err != nil {
		return errors.New("git could not list the files")
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, p := range strings.Split(string(listed), "\x00") {
		if !setupFile.MatchString(p) || ignored.MatchString(p) {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(p))
		if errors.Is(err, os.ErrNotExist) {
			continue // deleted
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
			c.skipped(p)
			continue
		}
		if err := c.weigh(info.Size()); err != nil {
			return err
		}
		body, err := root.ReadFile(filepath.FromSlash(p))
		if err != nil {
			return err
		}
		if err := write(dir, p, body); err != nil {
			return err
		}
	}
	return nil
}

// skipped names a changed file that is a link, or too large, and so is not read.
func (c *comparison) skipped(f string) {
	c.lost[f] = true
	if c.touched[f] {
		c.cannot(f, "", "", "This change touches "+f+", which is a link or too large to read")
	}
}

func folders(dir string) error {
	return errors.Join(os.MkdirAll(filepath.Join(dir, "tf"), 0o700), os.MkdirAll(filepath.Join(dir, "yaml"), 0o700))
}

func write(dir, p string, body []byte) error {
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		return nil
	}
	full := filepath.Join(dir, side(p), filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return os.WriteFile(full, body, 0o600)
}

// stacks compares every Terraform folder that is applied on its own, with the
// values Terraform finds by itself, or once with each variable file kept for it.
func (c *comparison) stacks(ctx context.Context, old, now string) error {
	before, oldFiles, err := roots(old)
	if err != nil {
		return err
	}
	after, files, err := roots(now)
	if err != nil {
		return err
	}
	c.stacksNow = after
	type pair struct{ stack, from string }
	was := renamed(before, after, filepath.Join(old, "tf"), filepath.Join(now, "tf"))
	var pairs []pair
	for _, stack := range after {
		from := stack
		if was[stack] != "" {
			from = was[stack]
		}
		pairs = append(pairs, pair{stack, from})
	}
	for _, stack := range before {
		if !slices.Contains(after, stack) && !slices.Contains(slices.Collect(maps.Values(was)), stack) {
			pairs = append(pairs, pair{stack, stack})
		}
	}
	// What the change is in comes first, in case one run cannot read all.
	inside := func(p pair) int {
		for f := range c.touched {
			if dir := path.Dir(f); !yamlFile(f) && (dir == p.stack || dir == p.from) {
				return 0
			}
		}
		return 1
	}
	slices.SortStableFunc(pairs, func(a, b pair) int { return inside(a) - inside(b) })
	reads := 0
	for _, p := range pairs {
		earlier := named(oldFiles, before, p.from)
		variants := named(files, after, p.stack)
		if !slices.Contains(after, p.stack) {
			variants = earlier
		}
		var gone []string // the values this change takes away
		for _, f := range oldFiles {
			if !slices.Contains(files, f) && (slices.Contains(earlier, f) || path.Dir(f) == p.from && byItself(f)) {
				gone = append(gone, f)
			}
		}
		// The ones Terraform finds by itself are read without being named.
		added, kept := []string{}, false
		for _, f := range files {
			if path.Dir(f) == p.stack && byItself(f) {
				there := slices.Contains(oldFiles, path.Join(p.from, path.Base(f)))
				if kept = kept || there; !there {
					added = append(added, f)
				}
			}
		}
		first := map[string]string{} // the file each one was before this change
		bare := false                // production has new values, and nobody knows the old ones
		for _, v := range slices.Concat(variants, added) {
			if slices.Contains(earlier, v) {
				first[v] = v
				continue
			}
			same := slices.DeleteFunc(slices.Clone(gone), func(f string) bool {
				return path.Base(f) != path.Base(v) && !sameFile(filepath.Join(old, "tf", f), filepath.Join(now, "tf", v))
			})
			key := v
			if slices.Contains(added, v) {
				key = ""
			}
			switch {
			case len(same) > 0:
				first[key] = slices.MaxFunc(same, func(a, b string) int { return sameEnd(a, v) - sameEnd(b, v) })
				if key == "" {
					variants = append(variants, "")
				}
				continue
			case len(gone) > 0:
				c.off = otherPlace.MatchString(v)
				c.cannot(v, "", "", fmt.Sprintf("%s is new and %s is gone, and nothing says which values were there before", v, firstOf(gone)))
				for _, f := range gone {
					c.read[f] = true // it is named already
				}
			}
			bare = bare || !kept && !otherPlace.MatchString(v)
		}
		// New files, or files for other places, only: production gets its values from
		// elsewhere.
		if !slices.ContainsFunc(variants, func(f string) bool { return first[f] != "" && !otherPlace.MatchString(f) }) {
			variants, first[""] = append(variants, ""), ""
		}
		for _, v := range variants {
			if reads++; reads > maxReads || c.spent > maxSpent {
				c.cannot(p.stack, "", "", "There are more folders and variable files than one run reads")
				return nil
			}
			a, err := c.readStack(ctx, old, p.from, first[v])
			if err != nil {
				return err
			}
			b, err := c.readStack(ctx, now, p.stack, v)
			if err != nil {
				return err
			}
			// The first values file for a place says nothing about what was there.
			c.fresh, c.bare = v != "" && first[v] == "", bare && v == "" && first[v] == ""
			c.compare(a, b, p.stack, v)
			c.fresh, c.bare = false, false
		}
	}
	return c.leftovers(ctx, old, now)
}

// byItself reports whether Terraform reads this values file without being told to.
func byItself(f string) bool {
	return path.Base(f) == "terraform.tfvars" || strings.HasSuffix(f, ".auto.tfvars")
}

func (c *comparison) readStack(ctx context.Context, dir, stack string, varFiles ...string) (*iac.Reading, error) {
	r, err := iac.Read(ctx, filepath.Join(dir, "tf"), iac.WithDetail(stack, varFiles...))
	if err == nil {
		c.spent += r.Work + int(c.bytes/64)
	}
	return r, err
}

// renamed finds the folder each new folder was before this change. The pair whose
// paths end the same goes first, and no folder is used twice: two folders that move
// together often hold the same files. One file in common, such as the versions of the
// providers, does not make a folder with another name the same one.
func renamed(before, after []string, old, now string) map[string]string {
	type match struct {
		from, to  string
		end, same int
	}
	var all []match
	for _, from := range before {
		for _, to := range after {
			if slices.Contains(after, from) || slices.Contains(before, to) {
				continue
			}
			same, of := sameFiles(filepath.Join(old, from), filepath.Join(now, to))
			if same > 0 && (path.Base(from) == path.Base(to) || 2*same > of) {
				all = append(all, match{from, to, sameEnd(from, to), same})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b match) int { return (b.end-a.end)*1000 + b.same - a.same })
	was, used := map[string]string{}, map[string]bool{}
	for _, m := range all {
		if was[m.to] == "" && !used[m.from] {
			was[m.to], used[m.from] = m.from, true
		}
	}
	return was
}

// sameEnd counts the names two paths share, from the last one on.
func sameEnd(a, b string) (n int) {
	x, y := strings.Split(a, "/"), strings.Split(b, "/")
	for n < len(x) && n < len(y) && x[len(x)-1-n] == y[len(y)-1-n] {
		n++
	}
	return n
}

// leftovers are the changed files that belong to no folder that is applied: a
// module nobody here calls is compared by itself, and a variable file nobody can
// place is named.
func (c *comparison) leftovers(ctx context.Context, old, now string) error {
	for _, f := range slices.Sorted(maps.Keys(c.touched)) {
		_, err := os.Stat(filepath.Join(now, "tf", filepath.FromSlash(f)))
		switch _, seen := c.read[f]; {
		case yamlFile(f) || seen && (c.read[f] || !strings.HasSuffix(f, ".tfvars")):
		case strings.HasSuffix(f, ".tfvars"):
			c.off = otherPlace.MatchString(f)
			c.cannot(f, "", "", "This change touches "+f+", and nothing says which folder it is for")
		case err == nil:
			if c.spent > maxSpent {
				c.cannot(f, "", "", "There are more folders and variable files than one run reads")
				continue
			}
			dir := path.Dir(f)
			c.stacksNow = append(c.stacksNow, dir)
			a, err := c.readStack(ctx, old, dir)
			if err != nil {
				return err
			}
			b, err := c.readStack(ctx, now, dir)
			if err != nil {
				return err
			}
			c.compare(a, b, dir, "")
		}
	}
	return nil
}

// sameFiles counts the Terraform files of a folder that another one has too, by name
// and by words, and all it has.
func sameFiles(a, b string) (same, of int) {
	files, _ := filepath.Glob(filepath.Join(a, "*.tf"))
	for _, f := range files {
		if sameFile(f, filepath.Join(b, filepath.Base(f))) {
			same++
		}
	}
	return same, len(files)
}

func sameFile(a, b string) bool {
	x, err := os.ReadFile(a)
	y, err2 := os.ReadFile(b)
	return err == nil && err2 == nil && len(bytes.TrimSpace(x)) > 0 && bytes.Equal(x, y)
}

func roots(dir string) (stacks, varFiles []string, err error) {
	dir = filepath.Join(dir, "tf")
	repo, err := detect.NewRepo(os.DirFS(dir), dir)
	if err != nil {
		return nil, nil, err
	}
	stacks = detect.TerraformRoots(repo)
	for i, s := range stacks {
		stacks[i] = path.Clean(s) // the top folder has no name there
	}
	return stacks, repo.WithExtension(".tfvars"), nil
}

// named are the variable files somebody has to name for this stack: those whose
// nearest stack above them it is, or all of them when it is the only one.
func named(files, stacks []string, stack string) (out []string) {
	for _, f := range files {
		owner := ""
		for d := path.Dir(f); owner == ""; d = path.Dir(d) {
			if slices.Contains(stacks, d) {
				owner = d
			} else if d == "." {
				break
			}
		}
		if owner == path.Dir(f) && byItself(f) {
			continue // Terraform finds this one by itself
		}
		if owner == stack || owner == "" && len(stacks) == 1 {
			out = append(out, f)
		}
	}
	return out
}

// code is what the application's own files say, found with git grep.
type code struct {
	mentions func(word string) []string
	files    []string
	ports    map[string]bool
}

func (c *comparison) searchCode(git gitFunc, head string) {
	grep := func(args ...string) []string {
		all := append([]string{"grep", "-I", "-h"}, args...)
		if c.OnDisk {
			all = append(all, "--untracked")
		} else {
			all = append(all, head)
		}
		// Tests, prose and the setup files say nothing about what the application needs.
		out, _ := git(nil, append(all, "--", ".", ":!*.tf", ":!*.tfvars", ":!*.yaml", ":!*.yml", ":!*.md", ":!*.mdx",
			":!*.env*", ":!*_test.*", ":!*.test.*", ":!*.spec.*", ":!*test/*", ":!*tests/*")...)
		return strings.Split(strings.TrimSpace(string(out)), "\n")
	}
	list := []string{"ls-tree", "-r", "-z", "--name-only", "--full-tree", head}
	if c.OnDisk {
		list = []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate"}
	}
	files, _ := git(nil, list...)
	searches := 0
	c.code = code{files: strings.Split(string(files), "\x00"), ports: map[string]bool{}, mentions: func(word string) []string {
		if searches++; searches > maxSearches {
			c.cannot("", "", "", "This change touches more variables and paths than one run looks up in the code")
			return nil
		}
		lines := grep("-F", "-w", "-e", word)
		if lines[0] == "" {
			return nil
		}
		return lines
	}}
	for _, line := range grep("-i", "-E", "-e", `^[[:space:]]*EXPOSE[[:space:]]`) {
		for _, p := range strings.Fields(line) {
			c.code.ports[strings.TrimSuffix(p, "/tcp")] = true
		}
	}
	if c.Manifest != nil {
		for _, s := range c.Manifest.Services {
			c.code.ports[fmt.Sprint(s.Port)] = true
		}
	}
}

// mark is how a change says that one of these is meant. It names the kind of
// finding and the resource, so it excuses that and nothing else.
var mark = regexp.MustCompile(`antifailure: intended (\w+) (\S+)`)

func (p *problem) mark() string { return strings.TrimPrefix(string(p.rule), prefix) + " " + p.address }

// marks reads the ones this change adds. An older one was about an older change, and
// one in another folder is about another place.
func (c *comparison) marks(old, now string) {
	read := func(dir string) map[string]int {
		n := map[string]int{}
		for f := range c.touched {
			body, _ := os.ReadFile(filepath.Join(dir, side(f), filepath.FromSlash(f)))
			for _, m := range mark.FindAllStringSubmatch(string(body), -1) {
				n[m[1]+" "+m[2]]++
				n[path.Dir(f)+" "+m[1]+" "+m[2]]++
			}
		}
		return n
	}
	before, after := read(old), read(now)
	for _, p := range c.found {
		if p.rule == NotChecked || after[p.mark()] <= before[p.mark()] {
			continue
		}
		p.places = slices.DeleteFunc(p.places, func(dir string) bool {
			return after[dir+" "+p.mark()] > before[dir+" "+p.mark()]
		})
		p.intended = len(p.places) == 0
	}
}

// findings are the problems at the levels the project set.
func (c *comparison) findings() []report.Finding {
	var out []report.Finding
	for _, p := range c.found {
		rule := p.rule
		if p.intended {
			rule = Intended
		}
		level, set := c.Policy.Security[rule]
		if !set {
			level = Defaults[rule]
		}
		if level == report.LevelIgnore {
			continue
		}
		if level == report.LevelFail && (p.warn || p.off) {
			level = report.LevelWarn
		}
		f := report.Finding{FromPage: true, Rule: string(rule), Level: level, Title: p.title, Detail: p.detail,
			Fix: p.fix, Where: p.where, Count: 1, NotChecked: rule == NotChecked}
		if p.off {
			f.Detail += " By its name this is not production, so it is only a warning."
		}
		if p.intended {
			f.Detail += " A comment in this change says that it is intended."
		} else if level == report.LevelFail && rule != NotChecked {
			place := p.places[0]
			if place == "." {
				place = "the main folder"
			}
			line := "antifailure: intended " + p.mark()
			if mark.FindString(line) == line && strings.IndexFunc(line, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
				f.Fix += fmt.Sprintf(" If this is intended, add this line to a setup file in %s in the same change.", place)
				f.FixLine = "# " + line
			} else {
				f.Fix += " See https://antifailure.dev/docs/concepts/cloud-setup#when-it-is-meant-to-happen"
			}
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if fails := a.Level == report.LevelFail; fails != (b.Level == report.LevelFail) {
			return fails
		}
		if a.NotChecked != b.NotChecked {
			return a.NotChecked // the report shows these above the fold
		}
		return a.Where+a.Rule+a.Detail < b.Where+b.Rule+b.Detail
	})
	if len(out) > maxFindings {
		// The failures come first, so what is left out can only hide more of them.
		o := len(out) - maxFindings
		out = out[:maxFindings]
		c.Note(fmt.Sprintf("%d more findings about the cloud setup files are not shown.", o))
	}
	return out
}

func firstOf(all []string) string {
	sort.Strings(all)
	if len(all) > 5 {
		return strings.Join(all[:5], ", ") + fmt.Sprintf(" and %d more", len(all)-5)
	}
	return strings.Join(all, ", ")
}
