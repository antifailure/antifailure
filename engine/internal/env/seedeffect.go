package env

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/mod/modfile"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether the change also changed the test data.
//
// Both sides run on the database that the seed of the change filled. A seed can use
// any code of the change, and nobody can tell from its text what it does. So it is
// asked by its effect: the seed of the version before the change runs twice, each time
// into a database of its own, and what it makes is compared with the database this run
// uses. Whatever stands in the way of a clear answer is a reason not to compare.

const (
	seedSuffix = " (test data)"
	// seedCompareTime is the longest the three databases may be read.
	seedCompareTime = 2 * time.Minute
)

type seedAnswer struct {
	sync.Mutex
	asked bool
	why   string
}

// oneArchive is the one shape of a seed that is known to read a single file: pg_restore
// with these options and an archive. Anything else is tried.
var oneArchive = regexp.MustCompile(`^pg_restore(?: (?:--no-owner|-O|--no-privileges|--no-acl|-x|--clean|-c|--if-exists|--exit-on-error|-e|--single-transaction|-1|-F ?c|--format=custom))*` +
	`(?: -d | --dbname[= ])"?\$(?:DATABASE_URL|\{DATABASE_URL\})"? ([\w./-]+)$`)

// readsOnlyItsArchive is whether the seed restores one archive that the change leaves
// alone. An archive holds no commands for this machine. No seed at all is the same.
func readsOnlyItsArchive(root, seed string, changed []string) bool {
	seed = strings.TrimSpace(seed)
	m := oneArchive.FindStringSubmatch(seed)
	if seed == "" || m == nil {
		return seed == ""
	}
	name := slashed(m[1])
	real, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsLocal(name) || strings.HasPrefix(name, "-") {
		return false
	}
	// A link leads to a file that nobody asked about, and a folder can hold links.
	at, err := filepath.EvalSymlinks(filepath.Join(real, name))
	if err != nil || at != filepath.Join(real, name) || slices.Contains(changed, name) {
		return false
	}
	info, err := os.Stat(at)
	return err == nil && info.Mode().IsRegular()
}

// seedEffect is why both sides cannot be shown to have the test data of the version
// before the change, or nothing when they have.
func (o *Orchestrator) seedEffect(ctx context.Context, from string, changed []string) string {
	o.seeds.Lock()
	defer o.seeds.Unlock()
	if o.seeds.asked {
		return o.seeds.why
	}
	why := ""
	if db := o.opts.Manifest.Database; db != nil && !readsOnlyItsArchive(o.opts.Root, db.Seed, changed) {
		why = o.tryOld(ctx, db.Seed, "test data", "the test data is not the same: the seed", from, changed, o.compareSeeds)
	}
	if why == "" && o.personaCommand() != "" {
		here, stop := context.WithTimeout(ctx, seedCompareTime)
		defer stop()
		why = o.tryOld(here, o.personaCommand(), "test users", "the test users are not the same: the persona command", from, changed, o.comparePersonas)
	}
	if ctx.Err() == nil {
		o.seeds.asked, o.seeds.why = true, why
	}
	return why
}

// tryOld runs a command as it was before the change and says what compare found.
func (o *Orchestrator) tryOld(ctx context.Context, command, data, changes, from string, changed []string, compare func(context.Context, string) (insights.SameData, error)) string {
	unknown := "it is not known whether the change also changed the " + data + ": "
	for _, p := range changed {
		if decidesPackages(p) && !onlyDatabaseTools(command) {
			return unknown + "it touches " + p + ", and the old command would run with the packages of this change"
		}
	}
	if why := o.ownProgram(ctx, from, command); why != "" {
		return unknown + why
	}
	o.progress("running the command of the version before this change twice, to see whether the " + data + " would be the same")
	got, err := compare(ctx, from)
	// A busy machine can hold up one of them, and its rows are then older than the others.
	// The next time that is over. A command that the change made slow is slow every time.
	for again := 0; again < 2 && err == nil && got.HeldUp; again++ {
		o.progress("the command as it is now took unusually long, and only times differ (" + few(got.How) + "). Running all three again")
		got, err = compare(ctx, from)
	}
	switch {
	case ctx.Err() != nil:
		return unknown + "the time ran out"
	case err != nil:
		o.progress(data + ": " + o.shareLog(err.Error()))
		return unknown + ShortCause(err)
	case got.Unread != "":
		return unknown + got.Unread
	case len(got.Differs) > 0:
		why := changes + " as it is now fills " + few(got.Differs) + " differently than before the change"
		o.progress(why)
		if len(got.How) > 0 {
			o.progress("not the same: " + few(got.How))
		}
		return why
	}
	line := "the same " + data + " as before the change"
	if len(got.LeftOut) > 0 {
		line += ". New in every run, so only their kind was compared: " + few(got.LeftOut)
	}
	o.progress(line)
	return ""
}

// few names the first ones of a list.
func few(names []string) string {
	const most = 8
	if len(names) > most {
		return strings.Join(names[:most], ", ") + fmt.Sprintf(" and %d more", len(names)-most)
	}
	return strings.Join(names, ", ")
}

// decidesPackages is whether a file decides what is installed, or what code a package
// makes for itself, as Prisma does. The old seed borrows what is installed here.
func decidesPackages(p string) bool {
	name, ext := slashpath.Base(p), slashpath.Ext(p)
	return slices.Contains(strings.Fields("package.json package-lock.json npm-shrinkwrap.json pnpm-lock.yaml pnpm-workspace.yaml .yarnrc.yml .npmrc bun.lockb "+
		"Pipfile pyproject.toml setup.py setup.cfg environment.yml environment.yaml Gemfile composer.json"), name) ||
		slices.Contains([]string{".prisma", ".lock", ".gemspec"}, ext) || strings.HasPrefix(name, "pylock.") && ext == ".toml" ||
		(strings.Contains(p, "requirements") || strings.Contains(p, "constraints")) && (ext == ".txt" || ext == ".in") ||
		slices.ContainsFunc(strings.Split(p, "/"), func(dir string) bool { return dir == "patches" || dir == ".yarn" })
}

// onlyDatabaseTools is whether a seed is one call of psql or pg_restore, which needs no
// installed packages and so gets none.
func onlyDatabaseTools(seed string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(seed), " ")
	return (first == "psql" || first == "pg_restore") && !strings.ContainsAny(seed, ";|&`\n") && !strings.Contains(seed, "$(")
}

// gitGrep is what git grep prints, which is nothing when it finds nothing.
func (o *Orchestrator) gitGrep(ctx context.Context, args ...string) (string, error) {
	var none *exec.ExitError
	out, err := o.askGit(ctx, append([]string{"grep"}, args...)...)
	if errors.As(err, &none) && none.ExitCode() == 1 {
		return "", nil
	}
	return out, err
}

// copiedPackage is how a package file or a lock file says that a package comes from a
// folder. Some package managers copy it, and then nothing shows whose code it holds. Yarn
// 1 also copies one that is only a path, and names it so in its lock file. npm links it.
const copiedPackage = `(["'@[:space:]]|^)file:|^"?(@[^/@"]+/)?[^@"/]+@(\.{1,2}|~)?/|injected"?:[[:space:]]*true|inject-?workspace-?packages"?[[:space:]]*[=:][[:space:]]*"?true`

// ownProgram says which program of the command was built from a Go module of this
// checkout, before the change or now, or that nobody can tell. Installed elsewhere, one
// program would stand for both versions.
func (o *Orchestrator) ownProgram(ctx context.Context, from, command string) string {
	var modules []string
	for _, tree := range [][]string{nil, {from}} {
		found, err := o.gitGrep(ctx, append(append([]string{"-hE", `^[[:space:]]*module[[:space:]"]`}, tree...), "--", ":(top,glob)**/go.mod")...)
		if err != nil {
			return "git could not list the Go modules"
		}
		for _, line := range strings.Split(found, "\n") {
			modules = append(modules, modfile.ModulePath([]byte(line)))
		}
	}
	for _, name := range wordsOf(command) {
		at, err := exec.LookPath(os.ExpandEnv(name))
		if err != nil {
			continue
		}
		if built, err := buildinfo.ReadFile(at); err == nil &&
			(built.Path == "command-line-arguments" || built.Main.Path != "" && slices.Contains(modules, built.Main.Path)) {
			return name + " is a program built from this project, and nobody knows from which version"
		}
	}
	return ""
}

// linkFile is where Python says that a package was installed from a folder.
var linkFile = regexp.MustCompile(`\.(pth|egg-link)$|^__editable__|^direct_url\.json$`)

// besideEachOther is whether this machine can fill three databases at once.
var besideEachOther = runtime.NumCPU() >= 4

// compareSeeds fills two databases with the old seed and one with the seed as it is now,
// and compares them. It does not read the copy that this run uses: that one can have been
// made by another checkout, with another masking key, and both sides run on it anyway.
// Nothing it makes is kept.
func (o *Orchestrator) compareSeeds(ctx context.Context, from string) (got insights.SameData, rerr error) {
	// Its own lock, because this run may hold that of the environment.
	s, err := o.openLocking(ctx, "af ci", o.envID+"-test-data")
	if err != nil {
		return got, err
	}
	defer s.close()

	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	// The databases are gone when this returns, before the session is closed.
	defer func() { cancel(); running.Wait() }()
	var talk sync.Mutex
	limit := o.oldSeedLimit(ctx)
	filled := [3]chan seededURL{}
	names := [3]string{"old seed 1", "old seed 2", "new seed"}
	start := func(i int) {
		at := from
		if i == 2 {
			at = ""
		}
		filled[i] = make(chan seededURL, 1)
		running.Add(1)
		go func() {
			defer running.Done()
			err := o.runSeedAlone(ctx, s, at, limit, filled[i], func(line string) {
				talk.Lock()
				defer talk.Unlock()
				o.progress(names[i] + ": " + line)
			})
			select {
			case filled[i] <- seededURL{err: err}:
			default:
			}
		}()
	}
	for i := range filled {
		if i < 2 || besideEachOther {
			start(i)
		}
	}
	var sides [3]insights.SeededCopy
	for i := range filled {
		if filled[i] == nil {
			start(i)
		}
		f := <-filled[i]
		if f.err != nil {
			return got, fmt.Errorf("%s: %w", names[i], f.err)
		}
		conn, err := pgx.Connect(ctx, f.url.Reveal())
		if err != nil {
			return got, whyNot("the database of the " + names[i] + " could not be opened")
		}
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		sides[i] = insights.SeededCopy{Conn: conn, Seeded: f.at, Took: f.took}
	}
	reading, stop := context.WithTimeout(ctx, seedCompareTime)
	defer stop()
	return insights.CompareSeeds(reading, [2]insights.SeededCopy{sides[0], sides[1]}, sides[2]), nil
}

// oldSeedLimit is how long each of the seeds may run: three times what the seed of this change
// took, when this run knows it, but not less than half a minute, since they run at once.
// Never more than five minutes or a third of the time that is left.
func (o *Orchestrator) oldSeedLimit(ctx context.Context) time.Duration {
	limit := 5 * time.Minute
	if o.seedTook > 0 {
		limit = min(limit, max(3*o.seedTook, 30*time.Second))
	}
	if end, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(end)/3)
	}
	return max(limit, time.Second)
}

// goldenOfRun is the database copy that this run uses.
func (o *Orchestrator) goldenOfRun(ctx context.Context) (string, error) {
	if o.opts.PinGolden != "" {
		return o.opts.PinGolden, nil
	}
	is, err := o.RunningCopy(ctx)
	if err != nil || is.Golden == "" {
		return "", whyNot("the copy of the database this ran on could not be told")
	}
	return is.Golden, nil
}

// scratchCopy is a database of its own with the data of golden, until remove is called.
func (o *Orchestrator) scratchCopy(ctx context.Context, s *session, golden, id string) (conn *pgx.Conn, url secrets.Value, remove func(), err error) {
	branch, err := o.scratchBranch(ctx, s, golden, id, nil)
	if err != nil {
		return nil, url, nil, err
	}
	remove = func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if conn != nil {
			_ = conn.Close(c)
		}
		if err := o.dropCopy(c, s, branch); err != nil {
			o.progress("a copy of the test data was not removed: " + o.shareLog(err.Error()))
		}
	}
	if err = o.clearMailOnBranch(ctx, s, branch); err == nil {
		// The old command and that of the change run on this copy.
		_, err = o.emptySessions(ctx, s, branch, nil)
	}
	if err == nil {
		url, err = s.dbProv.ConnString(ctx, branch, provider.ConnDirect)
	}
	if err == nil {
		o.opts.Redactor.Register(url.Reveal())
		if conn, err = pgx.Connect(ctx, url.Reveal()); err != nil {
			err = whyNot("a copy of the test data could not be opened")
		}
	}
	if err != nil {
		remove()
		return nil, url, nil, err
	}
	return conn, url, remove, nil
}

// personaCommand is the command that makes the accounts of the personas, if one does.
func (o *Orchestrator) personaCommand() string {
	m := o.opts.Manifest
	if m.Auth == nil || m.Auth.Adapter != schema.AuthSeed || !slices.ContainsFunc(m.Personas, func(p schema.Persona) bool { return p.Login != schema.LoginNone }) {
		return ""
	}
	return m.Auth.Seed
}

// comparePersonas makes the accounts on three copies of the data of this run: twice with
// the command as it was at from, and once as it is now. An old account that may do less
// would make an old page fail where only the change broke it.
func (o *Orchestrator) comparePersonas(ctx context.Context, from string) (got insights.SameData, rerr error) {
	if !o.opts.Manifest.HasPostgres() || o.opts.Manifest.Database == nil {
		return got, whyNot("there is no database to compare them in")
	}
	golden, err := o.goldenOfRun(ctx)
	if err != nil {
		return got, err
	}
	id := o.envID + "-test-data"
	s, err := o.openLocking(ctx, "af ci", id)
	if err != nil {
		return got, err
	}
	defer s.close()
	var sides [3]insights.SeededCopy
	var with [3]*personas.SeedAdapter
	for i := range sides {
		conn, url, remove, err := o.scratchCopy(ctx, s, golden, fmt.Sprintf("%s-%d", id, i))
		if err != nil {
			return got, err
		}
		defer remove()
		tree, bin := "", ""
		if i < 2 {
			var clean func()
			if tree, bin, clean, err = o.oldTree(ctx, from, o.personaCommand()); err != nil {
				return got, err
			}
			defer clean()
		}
		sides[i].Conn, with[i] = conn, o.personaSeed(url.ServiceDatabaseURL(), tree, bin)
	}
	var made sync.WaitGroup
	var errs [3]error
	for i := range sides {
		made.Add(1)
		go func() {
			defer made.Done()
			// The number of the next transaction, which moves when something is written.
			next := func() (n int64, err error) {
				err = sides[i].Conn.QueryRow(ctx, "SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint").Scan(&n)
				return n, err
			}
			before, err := next()
			began := o.opts.Clock.Now()
			if err == nil {
				_, err = personas.Provision(ctx, with[i], personas.NewDeriver(o.envID, o.personaPolicy()), o.opts.Manifest.Personas)
			}
			sides[i].Seeded, sides[i].Took = o.opts.Clock.Now(), o.opts.Clock.Since(began)
			if err != nil {
				o.progress("test users: " + o.shareLog(err.Error()))
				errs[i] = whyNot("the command that makes them failed on a new copy of the test data. The log of this run has the details")
			} else if after, err := next(); err != nil || after == before {
				errs[i] = whyNot("the command that makes them wrote nothing to the database")
			} else if before <= math.MaxUint32 {
				sides[i].After = uint32(before)
			}
		}()
	}
	made.Wait()
	if err := errors.Join(errs[0], errs[1], errs[2]); err != nil {
		return got, err
	}
	return insights.CompareSeeds(ctx, [2]insights.SeededCopy{sides[0], sides[1]}, sides[2]), nil
}

// personaSeed runs the persona command, in the old tree when there is one.
func (o *Orchestrator) personaSeed(url secrets.Value, tree, bin string) *personas.SeedAdapter {
	opts := personas.SeedOptions{Command: o.opts.Manifest.Auth.Seed, Dir: o.opts.Root, DatabaseURL: url}
	if tree != "" {
		opts.Dir, opts.Environ = tree, o.oldEnviron(tree, bin, os.Environ())
	}
	return personas.NewSeedAdapter(opts)
}

// seededURL is a database that a seed has filled, and how long that took.
type seededURL struct {
	url  secrets.Value
	at   time.Time
	took time.Duration
	err  error
}

// errSeedRead ends a copy that was only made to be read, so that it is never published.
var errSeedRead = errors.New("the test data was read")

// runSeedAlone fills a database with the seed as it was at from, or as it is now, and
// keeps it until ctx ends. An old one has files of its own, because two seeds that run at
// once could write there. The one of now runs as it does for any copy of the data.
func (o *Orchestrator) runSeedAlone(ctx context.Context, s *session, from string, limit time.Duration, filled chan<- seededURL, say func(string)) error {
	seed := o.opts.Manifest.Database.Seed
	tree, bin := o.opts.SeedRoot, o.seedPath
	if from != "" {
		var clean func()
		var err error
		if tree, bin, clean, err = o.oldTree(ctx, from, seed); err != nil {
			return err
		}
		defer clean()
	}
	opts := o.baselineOptions("", "", seedSuffix)
	opts.SeedRoot, opts.Progress = tree, say
	was, err := New(opts)
	if err != nil {
		return err
	}
	was.seedPath, was.seedLimit = bin, limit
	key, err := was.MaskingKey(ctx, s)
	if err != nil {
		return err
	}
	rules, hash, err := was.rules()
	if err != nil {
		return err
	}
	prov, err := was.provenanceOf()
	if err != nil {
		return err
	}
	spec := was.seedGoldenSpec(s, seed, key, rules, hash, prov.digest())
	spec.Verify = func(ctx context.Context, url secrets.Value) (string, error) {
		filled <- seededURL{url: url, at: was.seededAt, took: was.seedTook}
		<-ctx.Done()
		return "", errSeedRead
	}
	if _, err = was.makeGolden(ctx, s, spec); err == nil {
		err = errSeedRead
	}
	return err
}

// oldTree is the checkout as it was at from, with what an old command needs beside it,
// and a folder of programs that keep it away from containers.
func (o *Orchestrator) oldTree(ctx context.Context, from, command string) (tree, bin string, clean func(), err error) {
	tree, cleanTree, err := o.baselineTree(ctx, from)
	if err != nil {
		return "", "", nil, err
	}
	bin, err = os.MkdirTemp("", "af-seed-")
	remove := func() { cleanTree(); _ = os.RemoveAll(bin) }
	if err != nil {
		err = whyNot("there is no room for the old command")
	} else if standIns(bin) != nil {
		err = whyNot("the old command could not be kept away from containers")
	} else if !onlyDatabaseTools(command) {
		err = o.copyDependencies(ctx, command, tree)
	}
	if err == nil {
		if why := o.leadsBack(ctx, from, tree, command); why != "" {
			err = whyNot(why)
		}
	}
	if err != nil {
		remove()
		return "", "", nil, err
	}
	return tree, bin, remove, nil
}

func (o *Orchestrator) seedEnviron(vars []string) []string {
	if o.opts.SeedRoot == "" {
		return vars
	}
	return o.oldEnviron(o.opts.SeedRoot, o.seedPath, vars)
}

// oldEnviron points what names this checkout at the tree of an old command. The rest of
// the repository is not in that tree, so it is pointed at nothing.
func (o *Orchestrator) oldEnviron(tree, bin string, vars []string) []string {
	tops := topsOf(o.opts.Root)
	out := slices.Clone(vars)
	for i, v := range out {
		name, value, _ := strings.Cut(v, "=")
		for _, root := range spellings(o.opts.Root) {
			value = strings.ReplaceAll(value, root, tree)
		}
		for _, root := range tops {
			value = strings.ReplaceAll(value, root, filepath.Join(tree, "not-in-this-copy"))
		}
		if bin != "" && name == "PATH" {
			value = bin + string(os.PathListSeparator) + value
		}
		out[i] = name + "=" + value
	}
	if bin != "" {
		// For what asks the daemon itself, without one of the programs of standIns.
		out = append(out, "DOCKER_HOST="+noDaemon, "CONTAINER_HOST="+noDaemon, "KUBECONFIG="+os.DevNull)
	}
	return out
}

const noDaemon = "unix:///nothing/listens/here"

// standIns puts programs into bin that stand before the ones which run code somewhere
// else, where it can be that of the change. A seed that calls one, through whatever
// script or tool, fails, and then nothing is compared. Only a plain postgres image,
// which many seeds take psql from, is let through.
func standIns(bin string) error {
	if runtime.GOOS == "windows" {
		return errors.New("a script cannot stand before a program there")
	}
	const script = `#!/bin/sh
n=0 value=
for w in "$@"; do
  n=$((n+1))
  if [ $n = 1 ]; then [ "$w" = run ] && continue; break; fi
  if [ -n "$value" ]; then value=; continue; fi
  case $w in
    --rm|-i|-t|-it|-ti|--interactive|--tty|--network=*|--net=*|--env=*|--volume=*|--user=*|--add-host=*) ;;
    -e|--env|-v|--volume|--network|--net|-u|--user|-w|--workdir|--add-host) value=1 ;;
    postgres|postgres:*|postgis/postgis:*|pgvector/pgvector:*|supabase/postgres:*) REAL ;;
    *) break ;;
  esac
done
echo "the seed runs something in a container or another service, which could hold this change" >&2
exit 1
`
	for _, name := range []string{"docker", "podman", "nerdctl", "docker-compose", "podman-compose", "kubectl", "helm", "systemctl", "service"} {
		real := ":"
		if at, err := exec.LookPath(name); err == nil && (name == "docker" || name == "podman") {
			back := "unset DOCKER_HOST CONTAINER_HOST; "
			for _, v := range []string{"DOCKER_HOST", "CONTAINER_HOST"} {
				if host := os.Getenv(v); host != "" {
					back += "export " + v + "=" + shellQuote(host) + "; "
				}
			}
			real = back + "exec " + shellQuote(at) + ` "$@"`
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte(strings.Replace(script, "REAL", real, 1)), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// spellings are the ways to write a folder: as it was given, without links, and on
// Windows both of them with slashes too.
func spellings(root string) []string {
	if root == "" {
		return nil
	}
	out := []string{filepath.Clean(root)}
	if real, err := filepath.EvalSymlinks(root); err == nil && real != out[0] {
		out = append(out, real)
	}
	for _, s := range slices.Clone(out) {
		if slash := filepath.ToSlash(s); slash != s {
			out = append(out, slash)
		}
	}
	return out
}

// topsOf are the ways to write the top folder of the repository that root is in. Git
// writes it in its own way, which on Windows is not how the variables of a run write it,
// so the way that root itself is written counts as well.
func topsOf(root string) []string {
	top, prefix := repoLayout(root)
	if top == "" {
		return nil
	}
	out, up := spellings(top), filepath.Clean(root)
	if prefix != "" {
		for range strings.Split(prefix, "/") {
			up = filepath.Dir(up)
		}
	}
	// Above a link to root is another folder.
	a, errA := os.Stat(top)
	b, errB := os.Stat(up)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return out
	}
	for _, s := range spellings(up) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// leadsBack says what would lead the old seed out of its tree and into this checkout,
// or nothing: its own files, a link among them, or an installed package.
func (o *Orchestrator) leadsBack(ctx context.Context, from, tree, command string) string {
	const installed = "an installed package points into this checkout, so the old seed would run code of this change"
	roots := spellings(o.opts.Root)
	roots = append(roots, topsOf(o.opts.Root)...)
	names := func(text string) bool {
		return slices.ContainsFunc(roots, func(r string) bool { return strings.Contains(text, r) })
	}
	if names(command) {
		return "the seed command names the folder of this checkout"
	}
	if !onlyDatabaseTools(command) {
		args := []string{"-liE", copiedPackage, from, "--"}
		for _, name := range strings.Fields("package.json package-lock.json npm-shrinkwrap.json yarn.lock pnpm-lock.yaml pnpm-workspace.yaml .npmrc bun.lock") {
			args = append(args, ":(top,glob)**/"+name)
		}
		if found, err := o.gitGrep(ctx, args...); err != nil {
			return "git could not search the version before this change"
		} else if found != "" {
			return "a package comes from a folder of this project, and a copy of it can hold code of this change"
		}
	}
	search := []string{"-lF"}
	for _, r := range roots {
		search = append(search, "-e", r)
	}
	if found, err := o.gitGrep(ctx, append(search, from)...); err != nil {
		return "git could not search the version before this change"
	} else if found != "" {
		return "a file of the version before this change names the folder of this checkout"
	}
	// linked is whether a file says that a package lies in this checkout.
	linked := func(at string) bool {
		if real, err := filepath.EvalSymlinks(at); err == nil && names(real) {
			return true
		} else if to, err := os.Readlink(at); err == nil {
			return names(to)
		}
		body, err := os.ReadFile(at)
		return linkFile.MatchString(filepath.Base(at)) && (err != nil || names(string(body)))
	}
	var out string
	err := filepath.WalkDir(tree, func(at string, d fs.DirEntry, err error) error {
		if err == nil && (d.Type()&fs.ModeSymlink != 0 || linkFile.MatchString(d.Name())) && linked(at) {
			out = installed
			return fs.SkipAll
		}
		return err
	})
	if err != nil {
		return "what the old seed needs could not be read"
	}
	// Python also has packages outside of any checkout.
	for _, python := range []string{"python3", "python"} {
		cmd := exec.CommandContext(ctx, python, "-c", `import sys; print("\n".join(sys.path))`)
		cmd.Dir = tree
		paths, err := cmd.Output()
		if err != nil {
			continue // a seed cannot use it either
		}
		for _, dir := range strings.Split(strings.TrimSpace(string(paths)), "\n") {
			for _, files := range []string{"*.pth", "*.egg-link", "__editable__*", "*.dist-info/direct_url.json"} {
				at, _ := filepath.Glob(filepath.Join(dir, files))
				if dir != "" && slices.ContainsFunc(at, linked) {
					return installed
				}
			}
		}
	}
	return out
}
