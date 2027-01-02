package env

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Which name an app copy has.
//
// A cluster or a CI job can remove a copy from another checkout than the one that made
// it, so there the name is made from the project and the branch alone. On a local Docker
// the folder is part of it, and two checkouts run one branch side by side.
//
// One checkout can therefore have left a copy under more than one name: the shared one of
// an older af, and that of the folder it was in before somebody moved it. Each holds a
// masked database. So a name is used while a copy stands under it, af down asks for every
// one of them, and a daemon that does not answer is never read as "there is none".

// How long a name may take. The first bounds the ping, which tells a daemon that is gone
// from one that is slow. The second bounds the lists of one that answered.
var (
	namePing  = 3 * time.Second
	nameLists = 30 * time.Second
)

// scopesFile holds the scope of every folder this checkout was in, one on a line. It is
// in the state folder, so it goes along when the checkout is moved.
const scopesFile = "checkout-scopes"

var scopeLine = regexp.MustCompile(`^[0-9a-f]{16}$`)

// naming is what New found out about the name.
type naming struct {
	// given is the name it chose.
	given string
	// unsure is why Docker could not say which copies there are.
	unsure error
}

// claim says who made what stands under one name.
type claim struct {
	mine, unclaimed, foreign bool
	// databases names the containers and volumes that hold its database, when they are
	// not another checkout's.
	databases []string
}

func (c claim) stands() bool { return c.mine || c.unclaimed || c.foreign }

// reachable is a copy with a part that this checkout made or that nobody can be found for.
func (c claim) reachable() bool { return c.mine || c.unclaimed }

// EnvironmentID identifies the copy used by lifecycle commands and af start.
func (opts Options) EnvironmentID() string {
	id, _ := opts.nameCopy(context.Background())
	return id
}

// placed says whether the copy is on this machine's Docker, and whether its name is the
// one that every checkout of the project uses.
func (opts Options) placed() (onDocker, shared bool) {
	if r := opts.Manifest.Runtime; r != nil {
		kind := r.Provider
		if len(r.Targets) > 0 {
			if opts.Clock == nil {
				opts.Clock = clock.New()
			}
			target, err := (&Orchestrator{opts: opts}).plannedTarget()
			if err != nil {
				return false, true
			}
			if target.Provider != "" {
				kind = target.Provider
			}
		}
		if kind != "" && kind != schema.RuntimeLocal {
			return false, true
		}
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return true, inCIJob(getenv)
}

// inCIJob reports whether a CI system runs this. Its jobs each have a checkout of their
// own, and one removes what another started. GitHub's other variables do not count,
// because people set GITHUB_REPOSITORY on a workstation.
func inCIJob(getenv func(string) string) bool {
	job := codehost.Read(getenv)
	return InCI(getenv) || job.Known() && job.System != codehost.GitHubActions
}

// nameCopy chooses the name. The error says that Docker did not tell which copies there
// are. The name is then only the one a new copy would get, and nobody may start, remove
// or report a copy by it.
func (opts Options) nameCopy(ctx context.Context) (string, error) {
	legacy := EnvID(opts.Manifest.Name, opts.Branch)
	if opts.envID != "" {
		return opts.envID, nil
	}
	if _, shared := opts.placed(); shared || opts.Root == "" {
		return legacy, nil
	}
	local := LocalEnvID(opts.Root, opts.Manifest.Name, opts.Branch)
	found, err := opts.claims(ctx)
	if err != nil || found[local].stands() {
		return local, err
	}
	// A copy that nobody can be found for keeps its name as well. af up and af down then
	// refuse it with AF-RUN-058, and af down --take-over removes it.
	names := opts.earlierNames(ctx)
	for _, usable := range []func(claim) bool{
		func(c claim) bool { return c.mine && !c.unclaimed && !c.foreign },
		func(c claim) bool { return c.reachable() && !c.foreign },
	} {
		if i := slices.IndexFunc(names, func(id string) bool { return usable(found[id]) }); i >= 0 {
			return names[i], nil
		}
	}
	return local, nil
}

// earlierNames are the other names this checkout may have given a copy of this branch.
func (opts Options) earlierNames(ctx context.Context) []string {
	project, branch := opts.Manifest.Name, opts.Branch
	names := []string{EnvID(project, branch)}
	for _, scope := range opts.earlierScopes(ctx) {
		names = append(names, scopedEnvID(scope, project, branch))
	}
	return names
}

// earlierScopes are those of the folders this checkout was in before. They only say where
// to look: a copied folder has them too, so the labels decide whose a copy is.
func (opts Options) earlierScopes(ctx context.Context) []string {
	stateDir := filepath.Join(opts.Root, StateDir)
	now := dockerutil.ProjectScope(opts.Root)
	scopes := slices.DeleteFunc(readScopes(filepath.Join(stateDir, scopesFile)), func(s string) bool { return s == now })
	// What came with the repository was written by somebody else.
	if len(scopes) == 0 || state.CheckOwn(ctx, stateDir) != nil {
		return nil
	}
	return scopes
}

func readScopes(path string) []string {
	f, err := os.Open(path) //nolint:gosec // af's own file, and only lines of the right form are used
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var scopes []string
	for lines := bufio.NewScanner(f); lines.Scan(); {
		if line := lines.Text(); scopeLine.MatchString(line) && !slices.Contains(scopes, line) {
			scopes = append(scopes, line)
		}
	}
	return scopes
}

// recordScope writes down which folder this is, before anything gets a name with it. It
// only appends, so two starts at once lose nothing.
func (o *Orchestrator) recordScope() error {
	if _, shared := o.opts.placed(); shared {
		return nil
	}
	path, scope := filepath.Join(o.opts.Root, StateDir, scopesFile), dockerutil.ProjectScope(o.opts.Root)
	if slices.Contains(readScopes(path), scope) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // af's own file
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	_, err = f.WriteString(scope + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		return aferrors.Wrap(err, aferrors.AFRUN040, "detail", err.Error())
	}
	return nil
}

// claims asks Docker for every copy on it, by name. It asks without the right to take
// over: that is for the removal, which checks each resource again.
func (opts Options) claims(ctx context.Context) (map[string]claim, error) {
	noAnswer := func(err error) error { return aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host()) }
	cli, err := dockerutil.Client()
	if err != nil {
		return nil, err
	}
	defer func() { _ = cli.Close() }()
	if err := dockerutil.Alive(ctx, cli, namePing); err != nil {
		return nil, noAnswer(err)
	}
	ctx, cancel := context.WithTimeout(ctx, nameLists)
	defer cancel()
	containers, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: dockerutil.Filter()})
	if err != nil {
		return nil, noAnswer(err)
	}
	networks, err := cli.NetworkList(ctx, client.NetworkListOptions{Filters: dockerutil.Filter()})
	if err != nil {
		return nil, noAnswer(err)
	}
	volumes, err := cli.VolumeList(ctx, client.VolumeListOptions{Filters: dockerutil.Filter()})
	if err != nil {
		return nil, noAnswer(err)
	}
	found, owner := map[string]claim{}, (&Orchestrator{opts: opts}).Owner()
	add := func(labels map[string]string, name string) {
		id := labels[dockerutil.LabelEnv]
		if id == "" {
			return
		}
		c := found[id]
		err := owner.Check(context.Background(), labels, id)
		switch {
		case err == nil:
			c.mine = true
		case codeOf(err) == aferrors.AFRUN057:
			c.foreign = true
		default:
			c.unclaimed = true
		}
		kind := labels[dockerutil.LabelKind]
		if codeOf(err) != aferrors.AFRUN057 && (kind == dockerutil.KindBranch || kind == dockerutil.KindStorage) {
			c.databases = append(c.databases, name)
		}
		found[id] = c
	}
	for _, c := range containers.Items {
		add(c.Labels, dockerutil.FirstName(c.Names))
	}
	for _, n := range networks.Items {
		add(n.Labels, n.Name)
	}
	for _, v := range volumes.Items {
		add(v.Labels, v.Name)
	}
	return found, nil
}

// settleName asks again when Docker did not answer New. It runs before the lock, which
// has the name in it.
func (o *Orchestrator) settleName(ctx context.Context) {
	if o.naming.unsure == nil || o.envID != o.naming.given {
		return
	}
	id, err := o.opts.nameCopy(ctx)
	if err == nil && id != o.envID {
		o.progress("this app copy is " + id)
	}
	o.envID, o.naming = id, naming{given: id, unsure: err}
}

// unnamed is why the name of this copy may be the wrong one, or nil.
func (o *Orchestrator) unnamed() error {
	if o.envID != o.naming.given {
		return nil
	}
	return o.naming.unsure
}

// downEarlier goes on with the copies of this branch under this checkout's other names.
// af down is for the branch, so it may not end well while one of them stands.
func (o *Orchestrator) downEarlier(ctx context.Context, td *Teardown) {
	local := LocalEnvID(o.opts.Root, o.opts.Manifest.Name, o.opts.Branch)
	names := append(o.opts.earlierNames(ctx), local)
	onDocker, _ := o.opts.placed()
	// An environment with a name of its own, such as that of a rehearsal, is no copy of
	// the branch. One that got no answer already says that it is not finished.
	if !onDocker || td.unsure || !slices.Contains(names, o.envID) {
		return
	}
	noAnswer := func(err error) {
		if !slices.ContainsFunc(td.Pending, func(p provider.PendingResource) bool { return p.Kind == "runtime" }) {
			td.Pending = append(td.Pending, provider.PendingResource{Kind: "runtime", ID: o.envID,
				Reason: runtimePendingReason(err, "local", o.finishCommand())})
		}
	}
	found, err := o.opts.claims(ctx)
	if err != nil {
		noAnswer(err)
		return
	}
	seen, again := []string{o.envID}, false
	for _, id := range names {
		if slices.Contains(seen, id) {
			continue
		}
		seen = append(seen, id)
		opts := o.opts
		opts.envID = id
		// A database at a hosted provider is only in the log. Not when another checkout
		// has the name, because a copied folder has the log of the one it came from.
		if c := found[id]; !c.reachable() {
			if c.foreign {
				continue
			}
			records, err := (&Orchestrator{opts: opts, envID: id}).journaled(ctx)
			if err != nil && codeOf(err) != aferrors.AFRUN056 {
				td.Pending = append(td.Pending, provider.PendingResource{Kind: "environment", ID: id, Reason: reasonOf(err)})
			}
			if len(records) == 0 {
				continue
			}
		}
		other, err := New(opts)
		var more *Teardown
		if err == nil {
			other.sinks = o.sinks
			more, err = other.down(ctx)
		}
		if err != nil {
			td.Pending = append(td.Pending, provider.PendingResource{Kind: "environment", ID: id, Reason: reasonOf(err)})
			continue
		}
		again = true
		td.Removed += more.Removed
		td.Pending = append(td.Pending, more.Pending...)
		if td.held == nil {
			td.held = more.held
		}
	}
	if again {
		if found, err = o.opts.claims(ctx); err != nil {
			noAnswer(err)
			return
		}
	}
	// A provider removes a database by its name or by its reference. What has the label
	// and neither of them would stand here with nobody the wiser.
	for _, id := range seen {
		left := found[id].databases
		if len(left) == 0 || slices.ContainsFunc(td.Pending, func(p provider.PendingResource) bool { return strings.Contains(p.ID, id) }) {
			continue
		}
		td.Pending = append(td.Pending, provider.PendingResource{Kind: "database", ID: id,
			Reason: "Docker still has " + strings.Join(left, ", ") + ". Run '" + o.finishCommand() +
				"' again. If it stays, remove it with Docker."})
	}
}
