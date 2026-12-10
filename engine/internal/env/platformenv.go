package env

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// This file is the one place an environment is told about its branch's own
// platform services, and confined to them.
//
// THE FAILURE IT EXISTS FOR. A database provider whose branch is a whole
// project, with an API address and API keys of its own, used to hand the
// engine a connection string and nothing else. Every other variable the
// application read came from the secret chain, which holds production's. So an
// environment's DATABASE_URL pointed at its own branch while its sign in, its
// uploads and its REST calls went to the production project, the egress policy
// af init had written allowed it, and every surface reported an isolated
// environment.
//
// Three paths assemble what a service is given: af up, the previous release a
// rolling deploy check starts, and the container a migration rehearsal runs
// the service's own migration tool in. The first version of this fix covered
// the first and left the other two reading production's keys, which is why
// all three go through the functions below and none of them writes a
// variable, a build argument or a host scope of its own.

// platformEnvFor asks the database provider what an application needs to
// reach this branch's own platform services.
//
// Nil with no error means the provider makes no such claim, which is every
// provider whose branch is only a database, and then nothing downstream
// changes anything. An error is returned as it is and has to fail whatever
// was being brought up: continuing would start the application on the secret
// chain's values, which are production's, and that is the defect rather than
// a degraded mode.
func platformEnvFor(
	ctx context.Context, db provider.Database, branch provider.Branch,
) (*provider.ServiceEnv, error) {
	source, ok := db.(provider.ServiceEnvProvider)
	if !ok {
		return nil, nil
	}
	env, err := source.ServiceEnv(ctx, branch)
	if err != nil {
		return nil, err
	}
	return &env, nil
}

// applyPlatformEnv gives one service the branch's own values and takes away
// the names the branch cannot supply.
//
// It OVERRIDES, and that is the whole point of it. Every other place the
// engine adds a variable keeps a value the service already has, because the
// service declaring it is somebody choosing. Here the value the service
// already has is the secret chain's, and the secret chain's is production's:
// keeping it is the failure. A name the branch has no value for is deleted
// for the same reason, since what it would be left holding is a production
// key, and an application that finds a variable missing says so where one
// holding the wrong project's key writes to it.
//
// It runs after everything else that fills a service's variables, so nothing
// later can put a production value back.
func applyPlatformEnv(env map[string]secrets.Value, pe *provider.ServiceEnv) map[string]secrets.Value {
	if pe == nil {
		return env
	}
	if env == nil {
		env = map[string]secrets.Value{}
	}
	for name, value := range pe.Vars {
		env[name] = value
	}
	for _, name := range pe.Unset {
		delete(env, name)
	}
	// The names of a connection string are removed here and filled in by
	// confineToBranch, which is the only caller holding the address a
	// contained service reaches the branch at. A caller with no such address
	// leaves them removed, which is the safe half of the same rule: the value
	// they held was production's connection string.
	for _, name := range pe.PooledURL {
		delete(env, name)
	}
	for _, name := range pe.DirectURL {
		delete(env, name)
	}
	return env
}

// confineToBranch applies a branch's platform environment to a whole
// specification: every service's variables, and the host scopes the sidecar
// enforces. register is told each value so that it is redacted wherever it is
// printed; a service role key is a credential.
//
// The lines it returns are for the operator, and name no value. They say that
// the override happened, and which declared variables a service lost, because
// a service that starts without a key it declared needs the reason to be
// somewhere other than its own stack trace.
func confineToBranch(spec *provider.EnvSpec, pe *provider.ServiceEnv, register func(string) bool) []string {
	if pe == nil {
		return nil
	}
	var notes []string
	for i := range spec.Services {
		svc := &spec.Services[i]
		var lost []string
		for _, name := range pe.Unset {
			if _, declared := svc.Env[name]; declared {
				lost = append(lost, name)
			}
		}
		svc.Env = applyPlatformEnv(svc.Env, pe)
		// The connection string under its other names: the same addresses the
		// runtime gives the service under the name the manifest chose, so an
		// application reading POSTGRES_URL reaches the branch the one reading
		// DATABASE_URL does.
		direct := spec.MigrationDatabaseURL
		if direct.IsZero() {
			direct = spec.DatabaseURL
		}
		if !spec.DatabaseURL.IsZero() {
			for _, name := range pe.PooledURL {
				svc.Env[name] = spec.DatabaseURL
			}
		}
		if !direct.IsZero() {
			for _, name := range pe.DirectURL {
				svc.Env[name] = direct
			}
		}
		if len(lost) > 0 {
			sort.Strings(lost)
			notes = append(notes, fmt.Sprintf(
				"%s: removed %s, because this environment's own project has no such key and the "+
					"value it would otherwise hold is production's",
				svc.Name, strings.Join(lost, ", ")))
		}
	}
	for _, value := range pe.Vars {
		register(value.Reveal())
	}
	if pe.Scope != nil {
		// Replaced, never appended to. The specification is built fresh for
		// each start, and a scope carried over from another branch would name
		// that branch's project as this environment's own.
		spec.HostScopes = []provider.HostScope{*pe.Scope}
		own := "its own project"
		if len(pe.Scope.Hosts) > 0 {
			own = pe.Scope.Hosts[0]
		}
		notes = append([]string{fmt.Sprintf(
			"the services were given this environment's own %s address and keys in place of "+
				"anything the secret chain held, and may reach %s and no other %s project",
			pe.Scope.Platform, own, pe.Scope.Platform)}, notes...)
	}
	return notes
}

// dotenvFiles are the files a JavaScript framework reads variables from while
// it builds, in a service's own directory.
var dotenvFiles = []string{".env", ".env.production", ".env.local", ".env.production.local"}

// buildFiles is the part of a build context this file reads.
type buildFiles interface {
	Read(path string) ([]byte, bool)
}

// dotenvOnDisk reads a dotenv file from disk under a root directory.
// It only answers for paths whose last segment is one of dotenvFiles, and
// refuses anything else. This exists because a generated build's context never
// holds a dotenv file (its values are the developer's, usually production's),
// but the NAMES in those files are still what the framework would have read
// while building. We read them from disk, keep only the names, and pass each
// as a build argument with this environment's own value. A symbolic link
// named like a dotenv file is not followed, so a link pointing outside the
// root cannot be used to read arbitrary files.
type dotenvOnDisk struct {
	root string
}

func (d dotenvOnDisk) Read(p string) ([]byte, bool) {
	base := filepath.Base(p)
	allowed := false
	for _, name := range dotenvFiles {
		if base == name {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, false
	}

	joined := filepath.Join(d.root, filepath.FromSlash(p))
	cleaned := filepath.Clean(joined)

	// Refuse any path that escapes the root.
	rel, err := filepath.Rel(d.root, cleaned)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, false
	}

	info, err := os.Lstat(cleaned)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}

	f, err := os.Open(cleaned)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	// Bounded, because only the names are wanted and a dotenv file of a
	// megabyte is not one.
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, false
	}
	return data, true
}

// buildEnvFiles is where the names a service reads at build time are looked for.
// A generated build's context never holds a dotenv file, because its values are
// the developer's, usually production's, and a generated Dockerfile copies the
// whole context into the image. The NAMES in it are still what the framework
// would have read while building, so they are read from disk. Only the names are
// used (publicBuildEnv keeps the key of each line and discards the value), and
// each is given this environment's own value as a build argument. A Dockerfile
// the repository wrote keeps the rule that only what is in the context can
// decide the build.
func buildEnvFiles(generated *build.Buildpack, inContext buildFiles, contextRoot string) buildFiles {
	if generated != nil {
		return dotenvOnDisk{root: contextRoot}
	}
	return inContext
}

// publicBuildEnv is the public platform variables a service's image has to be
// built with, sorted.
//
// A framework compiles a variable a browser may see into the bundle while the
// image is built. Setting it on the container afterwards changes what the
// server reads and nothing about what the browser was sent, so a page built
// without the branch's address carries whatever the build found instead, and
// the browser talks to that project directly, where no sidecar sees it.
//
// A service gets a name only when something says it reads it at build time:
// it declares the name in the manifest, or a dotenv file in its directory
// sets it, which is the file the framework would otherwise take production's
// value from. That keeps a service that reads none of them, a worker beside
// the web application, on one image shared by every environment. A service
// that does read them gets an image per environment, and that is correct
// rather than a cost to avoid: the bundle differs, so the image does.
func publicBuildEnv(pe *provider.ServiceEnv, svc schema.Service, files buildFiles, dir string) []string {
	if pe == nil || len(pe.Public) == 0 {
		return nil
	}
	reads := map[string]bool{}
	for _, e := range svc.Env {
		reads[e.Name] = true
	}
	for _, name := range dotenvFiles {
		raw, ok := files.Read(joinPath(dir, name))
		if !ok {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
			if key, _, found := strings.Cut(line, "="); found {
				reads[strings.TrimSpace(key)] = true
			}
		}
	}
	var out []string
	for _, name := range pe.Public {
		if _, supplied := pe.Vars[name]; supplied && reads[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

var dockerfileArg = regexp.MustCompile(`(?mi)^[ \t]*ARG[ \t]+([A-Za-z_][A-Za-z0-9_]*)`)

// declaredArgs are the build arguments a Dockerfile declares.
func declaredArgs(dockerfile []byte) map[string]bool {
	out := map[string]bool{}
	for _, m := range dockerfileArg.FindAllSubmatch(dockerfile, -1) {
		out[string(m[1])] = true
	}
	return out
}

// platformBuild adds the branch's public variables to one service's build and
// returns the names a Dockerfile of the repository's own would have needed to
// declare and did not.
//
// Called once the build knows which Dockerfile it runs. A generated Node
// build has the names declared in it here, in the stage that runs the build
// script. A Dockerfile the repository wrote receives the ones it declares,
// since a build argument a Dockerfile does not declare is discarded by the
// builder, and the rest are returned so the caller can say so out loud: a
// bundle built there keeps whatever address the build found.
//
// The branch's value replaces a build argument of the same name from the
// manifest, for the reason applyPlatformEnv replaces a variable.
func platformBuild(
	req *build.Request, pe *provider.ServiceEnv, svc schema.Service,
	files buildFiles, dir string, generated *build.Buildpack,
) (missing []string) {
	// A copy, always. The manifest's map is shared by every build of this
	// service, and writing a branch's value into it would hand one
	// environment's address to the next.
	args := make(map[string]string, len(req.Args))
	for name, value := range req.Args {
		args[name] = value
	}
	req.Args = args

	names := publicBuildEnv(pe, svc, files, dir)
	if len(names) == 0 {
		return nil
	}
	if generated != nil {
		dockerfile, ok := build.DeclareBuildEnv(generated, names)
		if !ok {
			// A generated build with no browser bundle in it: a Python or Go
			// service that happens to declare the name reads it when it
			// runs, where the container's own variable is the branch's.
			return nil
		}
		req.Dockerfile = dockerfile
		for _, name := range names {
			req.Args[name] = pe.Vars[name].Reveal()
		}
		return nil
	}
	raw, _ := files.Read(req.DockerfilePath)
	declared := declaredArgs(raw)
	for _, name := range names {
		if declared[name] {
			req.Args[name] = pe.Vars[name].Reveal()
			continue
		}
		missing = append(missing, name)
	}
	return missing
}
